package publish

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"hearthworks/baremetal/imaging/internal/manifest"
)

const (
	// AT_FDCWD (-100) represented as uintptr for raw syscall invocation.
	atFDCWD         uintptr = ^uintptr(99)
	renameNoReplace uintptr = 1
)

var (
	ErrAlreadyExists        = errors.New("destination artifact already exists")
	ErrNoReplaceUnsupported = errors.New("atomic no-replace rename is not supported by kernel or destination filesystem")
)

// Renamer abstracts atomic no-replace directory publication for testability.
type Renamer interface {
	RenameNoReplace(oldPath, newPath string) error
}

// LinuxRenamer publishes artifacts using Linux renameat2(RENAME_NOREPLACE).
type LinuxRenamer struct{}

// NewLinuxRenamer returns a Renamer backed by renameat2(RENAME_NOREPLACE).
func NewLinuxRenamer() *LinuxRenamer {
	return &LinuxRenamer{}
}

// RenameNoReplace atomically renames oldPath to newPath only if newPath does
// not already exist. If the kernel or filesystem does not support
// RENAME_NOREPLACE, it returns ErrNoReplaceUnsupported rather than falling
// back to a racy rename.
func (r *LinuxRenamer) RenameNoReplace(oldPath, newPath string) error {
	return RenameNoReplace(oldPath, newPath)
}

// RenameNoReplace executes Linux renameat2(AT_FDCWD, oldPath, AT_FDCWD, newPath, RENAME_NOREPLACE).
func RenameNoReplace(oldPath, newPath string) error {
	oldPtr, err := syscall.BytePtrFromString(oldPath)
	if err != nil {
		return fmt.Errorf("invalid source path %q: %w", oldPath, err)
	}
	newPtr, err := syscall.BytePtrFromString(newPath)
	if err != nil {
		return fmt.Errorf("invalid destination path %q: %w", newPath, err)
	}

	_, _, errno := syscall.Syscall6(
		sysRenameat2,
		atFDCWD,
		uintptr(unsafe.Pointer(oldPtr)),
		atFDCWD,
		uintptr(unsafe.Pointer(newPtr)),
		renameNoReplace,
		0,
	)
	if errno == 0 {
		return nil
	}
	switch errno {
	case syscall.EEXIST, syscall.ENOTEMPTY:
		return fmt.Errorf("%w: %s", ErrAlreadyExists, newPath)
	case syscall.ENOSYS, syscall.EINVAL, syscall.EOPNOTSUPP:
		return fmt.Errorf("%w (%v): %s -> %s", ErrNoReplaceUnsupported, errno, oldPath, newPath)
	default:
		return fmt.Errorf("renameat2(RENAME_NOREPLACE) %s -> %s: %w", oldPath, newPath, errno)
	}
}

// SyncDir fsyncs a directory so metadata and rename updates are flushed.
func SyncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open directory %s for fsync: %w", dir, err)
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil {
		return fmt.Errorf("fsync directory %s: %w", dir, syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close directory %s after fsync: %w", dir, closeErr)
	}
	return nil
}

// WriteFileStrict creates a new file exclusively with perm, writes data,
// fsyncs it, and verifies close succeeds.
func WriteFileStrict(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	// Best-effort explicit chmod in case umask or inherited mode differed.
	_ = f.Chmod(perm)
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("fsync %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	return nil
}

// CopyFileStrict copies src into dst (created with 0600) with fsync and close checks.
func CopyFileStrict(src, dst string) (uint64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", src, err)
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, fmt.Errorf("create %s: %w", dst, err)
	}
	n, copyErr := io.Copy(out, in)
	if copyErr != nil {
		_ = out.Close()
		return 0, fmt.Errorf("copy %s -> %s: %w", src, dst, copyErr)
	}
	_ = out.Chmod(0o600)
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return 0, fmt.Errorf("fsync %s: %w", dst, err)
	}
	if err := out.Close(); err != nil {
		return 0, fmt.Errorf("close %s: %w", dst, err)
	}
	return uint64(n), nil
}

// CheckArtifactRoot verifies rootDir exists and is a real directory (not a symlink).
func CheckArtifactRoot(rootDir string) error {
	info, err := os.Lstat(rootDir)
	if err != nil {
		return fmt.Errorf("stat artifact directory %s: %w", rootDir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlinked artifact directory: %s", rootDir)
	}
	if !info.IsDir() {
		return fmt.Errorf("artifact path is not a directory: %s", rootDir)
	}
	return nil
}

// ConfinedRegularFile verifies that relPath stays strictly inside rootDir,
// has no symlink components along its path, and refers to a regular file.
func ConfinedRegularFile(rootDir, relPath string) (string, os.FileInfo, error) {
	if err := manifest.ValidateRelativeArtifactPath(relPath); err != nil {
		return "", nil, err
	}
	parts := strings.Split(relPath, "/")
	cur := rootDir
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return "", nil, fmt.Errorf("stat %s: %w", relPath, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", nil, fmt.Errorf("refusing symlinked path component in %s", relPath)
		}
		isLast := i == len(parts)-1
		if !isLast {
			if !info.IsDir() {
				return "", nil, fmt.Errorf("non-directory component %q in %s", part, relPath)
			}
		} else {
			if !info.Mode().IsRegular() {
				return "", nil, fmt.Errorf("expected regular file for %s (mode=%s)", relPath, info.Mode())
			}
			return cur, info, nil
		}
	}
	return "", nil, fmt.Errorf("invalid relative path %q", relPath)
}

// SHA256File computes the lowercase hex SHA-256 digest and byte size of a file.
func SHA256File(path string) (string, uint64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, fmt.Errorf("open %s for hashing: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, fmt.Errorf("hash %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), uint64(n), nil
}

// GenerateSHA256SUMS builds deterministic SHA256SUMS content for relPaths inside artifactDir.
func GenerateSHA256SUMS(artifactDir string, relPaths []string) ([]byte, error) {
	sorted := make([]string, len(relPaths))
	copy(sorted, relPaths)
	sort.Strings(sorted)

	var b strings.Builder
	seen := make(map[string]struct{}, len(sorted))
	for _, rel := range sorted {
		if _, dup := seen[rel]; dup {
			return nil, fmt.Errorf("duplicate file %q in checksum input list", rel)
		}
		seen[rel] = struct{}{}
		full, _, err := ConfinedRegularFile(artifactDir, rel)
		if err != nil {
			return nil, err
		}
		digest, _, err := SHA256File(full)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "%s  %s\n", digest, rel)
	}
	return []byte(b.String()), nil
}
