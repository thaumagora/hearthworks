package verify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"hearthworks/baremetal/imaging/internal/executil"
	"hearthworks/baremetal/imaging/internal/manifest"
	"hearthworks/baremetal/imaging/internal/publish"
)

const (
	ChkimgModeStream   = "stream"
	ChkimgModeTempFile = "temp-file"
)

var checksumLineRe = regexp.MustCompile(`^([0-9a-f]{64})  (.+)$`)

// MandatoryArtifacts returns the required recovery artifact file set derived
// independently of any supplied manifest.json.
func MandatoryArtifacts() []string {
	return []string{
		manifest.ManifestFilename,
		manifest.RootImageFilename,
		manifest.EFIImageFilename,
		manifest.GPTBackupFilename,
		"metadata/lsblk-disk.json",
		"metadata/sfdisk-dump.txt",
		"metadata/sfdisk.json",
		"metadata/sgdisk-print.txt",
	}
}

// MandatoryMetadataFiles returns the required metadata files under metadata/.
func MandatoryMetadataFiles() []string {
	return []string{
		"metadata/lsblk-disk.json",
		"metadata/sfdisk-dump.txt",
		"metadata/sfdisk.json",
		"metadata/sgdisk-print.txt",
	}
}

// Options configures artifact verification.
type Options struct {
	ArtifactDir string
	ChkimgMode  string
	TmpDir      string
	Runner      executil.Runner
	Progress    io.Writer
}

// Result summarizes a passing artifact verification.
type Result struct {
	Manifest             *manifest.Manifest
	CheckedFiles         int
	EFIDecompressedBytes uint64
	ChkimgMode           string
}

type byteCounterWriter struct {
	n uint64
}

func (w *byteCounterWriter) Write(p []byte) (int, error) {
	w.n += uint64(len(p))
	return len(p), nil
}

// Verify runs complete read-only integrity verification on an artifact directory.
// It never accesses source block devices and never writes to real block devices.
func Verify(ctx context.Context, opts Options) (*Result, error) {
	if opts.ArtifactDir == "" {
		return nil, errors.New("artifact directory is required")
	}
	mode := opts.ChkimgMode
	if mode == "" {
		mode = ChkimgModeStream
	}
	if mode != ChkimgModeStream && mode != ChkimgModeTempFile {
		return nil, fmt.Errorf("invalid chkimg mode %q (expected %q or %q)", mode, ChkimgModeStream, ChkimgModeTempFile)
	}
	runner := opts.Runner
	if runner == nil {
		runner = executil.NewOSRunner()
	}
	progress := opts.Progress
	if progress == nil {
		progress = io.Discard
	}

	if err := publish.CheckArtifactRoot(opts.ArtifactDir); err != nil {
		return nil, err
	}

	for _, cmd := range []string{"zstd", "partclone.chkimg"} {
		if _, err := runner.LookPath(cmd); err != nil {
			return nil, fmt.Errorf("required verification command not found: %s: %w", cmd, err)
		}
	}

	tmpParent := opts.TmpDir
	if tmpParent == "" {
		tmpParent = os.TempDir()
	}
	tmpInfo, err := os.Stat(tmpParent)
	if err != nil || !tmpInfo.IsDir() {
		return nil, fmt.Errorf("temporary directory is not an existing directory: %s", tmpParent)
	}

	workDir, err := os.MkdirTemp(tmpParent, "hearthworks-verify-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary verification directory under %s: %w", tmpParent, err)
	}
	_ = os.Chmod(workDir, 0o700)
	defer func() {
		_ = os.RemoveAll(workDir)
	}()

	_, _ = fmt.Fprintf(progress, "[verify] verifying artifact directory: %s\n", opts.ArtifactDir)

	// 1. Validate independently derived mandatory files + SHA256SUMS exist as confined non-empty regular files.
	for _, rel := range MandatoryArtifacts() {
		_, info, err := publish.ConfinedRegularFile(opts.ArtifactDir, rel)
		if err != nil {
			return nil, fmt.Errorf("mandatory artifact check failed for %s: %w", rel, err)
		}
		if info.Size() == 0 {
			return nil, fmt.Errorf("mandatory artifact file is empty: %s", rel)
		}
	}
	sumsFull, sumsInfo, err := publish.ConfinedRegularFile(opts.ArtifactDir, manifest.ChecksumsFilename)
	if err != nil {
		return nil, fmt.Errorf("SHA256SUMS check failed: %w", err)
	}
	if sumsInfo.Size() == 0 {
		return nil, errors.New("SHA256SUMS is empty")
	}

	// 2. Strictly parse and semantically validate manifest.json (rejects duplicate JSON keys and unknown fields).
	manifestFull, _, err := publish.ConfinedRegularFile(opts.ArtifactDir, manifest.ManifestFilename)
	if err != nil {
		return nil, err
	}
	manifestBytes, err := os.ReadFile(manifestFull)
	if err != nil {
		return nil, fmt.Errorf("read manifest.json: %w", err)
	}
	var m manifest.Manifest
	if err := manifest.DecodeStrict(manifestBytes, &m); err != nil {
		return nil, fmt.Errorf("manifest.json validation failed: %w", err)
	}
	if err := m.ValidateSemantic(); err != nil {
		return nil, fmt.Errorf("manifest.json semantic validation failed: %w", err)
	}

	// 3. Build exact expected artifact set: mandatory files + declared optional metadata/external files.
	expectedSet := make(map[string]struct{})
	for _, rel := range MandatoryArtifacts() {
		expectedSet[rel] = struct{}{}
	}
	declaredMetaSet := make(map[string]struct{}, len(m.Artifacts.MetadataFiles))
	for _, mf := range m.Artifacts.MetadataFiles {
		if _, _, err := publish.ConfinedRegularFile(opts.ArtifactDir, mf); err != nil {
			return nil, fmt.Errorf("declared metadata file %s invalid: %w", mf, err)
		}
		expectedSet[mf] = struct{}{}
		declaredMetaSet[mf] = struct{}{}
	}
	for _, reqMeta := range MandatoryMetadataFiles() {
		if _, ok := declaredMetaSet[reqMeta]; !ok {
			return nil, fmt.Errorf("manifest metadata_files is missing mandatory entry %q", reqMeta)
		}
	}
	if m.Artifacts.ExternalFiles.PackageManifest != "" {
		_, info, err := publish.ConfinedRegularFile(opts.ArtifactDir, m.Artifacts.ExternalFiles.PackageManifest)
		if err != nil {
			return nil, fmt.Errorf("declared external package_manifest invalid: %w", err)
		}
		if info.Size() == 0 {
			return nil, fmt.Errorf("declared external package_manifest is empty: %s", m.Artifacts.ExternalFiles.PackageManifest)
		}
		expectedSet[m.Artifacts.ExternalFiles.PackageManifest] = struct{}{}
	}
	if m.Artifacts.ExternalFiles.InventoryMetadata != "" {
		_, info, err := publish.ConfinedRegularFile(opts.ArtifactDir, m.Artifacts.ExternalFiles.InventoryMetadata)
		if err != nil {
			return nil, fmt.Errorf("declared external inventory_metadata invalid: %w", err)
		}
		if info.Size() == 0 {
			return nil, fmt.Errorf("declared external inventory_metadata is empty: %s", m.Artifacts.ExternalFiles.InventoryMetadata)
		}
		expectedSet[m.Artifacts.ExternalFiles.InventoryMetadata] = struct{}{}
	}

	// 4. Walk artifact directory on disk: reject symlinks, non-regular entries, and unexpected stray files.
	diskFiles, err := collectDiskFilesStrictly(opts.ArtifactDir)
	if err != nil {
		return nil, err
	}
	for _, rel := range diskFiles {
		if rel == manifest.ChecksumsFilename {
			continue
		}
		if _, ok := expectedSet[rel]; !ok {
			return nil, fmt.Errorf("unexpected file present in artifact directory: %s", rel)
		}
	}

	// 5. Verify exact compressed/file sizes recorded in manifest.json.
	if err := checkExactFileSize(opts.ArtifactDir, m.Artifacts.RootImage.Path, m.Artifacts.RootImage.CompressedSizeBytes, "root_image.compressed_size_bytes"); err != nil {
		return nil, err
	}
	if err := checkExactFileSize(opts.ArtifactDir, m.Artifacts.EFIImage.Path, m.Artifacts.EFIImage.CompressedSizeBytes, "efi_image.compressed_size_bytes"); err != nil {
		return nil, err
	}
	if err := checkExactFileSize(opts.ArtifactDir, m.Artifacts.GPTBackup.Path, m.Artifacts.GPTBackup.SizeBytes, "gpt_backup.size_bytes"); err != nil {
		return nil, err
	}

	// 6. Cross-check recorded device metadata JSON files against manifest.json.
	if err := crossCheckDeviceMetadata(opts.ArtifactDir, &m); err != nil {
		return nil, err
	}

	// 7. Parse SHA256SUMS strictly, require exact coverage (no missing, extra, duplicate, or self-hashed entries), and verify every hash.
	_, _ = fmt.Fprintf(progress, "[verify] checking SHA256SUMS exact coverage and digests\n")
	sumsData, err := os.ReadFile(sumsFull)
	if err != nil {
		return nil, fmt.Errorf("read SHA256SUMS: %w", err)
	}
	parsedSums, err := parseSHA256SUMS(sumsData)
	if err != nil {
		return nil, err
	}
	if err := verifyExactChecksumCoverage(opts.ArtifactDir, expectedSet, parsedSums); err != nil {
		return nil, err
	}

	// 8. Validate Zstandard streams for root and EFI images.
	rootFull, _, err := publish.ConfinedRegularFile(opts.ArtifactDir, m.Artifacts.RootImage.Path)
	if err != nil {
		return nil, err
	}
	efiFull, _, err := publish.ConfinedRegularFile(opts.ArtifactDir, m.Artifacts.EFIImage.Path)
	if err != nil {
		return nil, err
	}

	_, _ = fmt.Fprintf(progress, "[verify] validating Zstandard stream integrity\n")
	if _, err := runner.Run(ctx, "zstd", "-t", "--", rootFull); err != nil {
		return nil, fmt.Errorf("Zstandard integrity check failed for %s: %w", m.Artifacts.RootImage.Path, err)
	}
	if _, err := runner.Run(ctx, "zstd", "-t", "--", efiFull); err != nil {
		return nil, fmt.Errorf("Zstandard integrity check failed for %s: %w", m.Artifacts.EFIImage.Path, err)
	}

	// 9. Stream-decompress EFI image to verify exact decompressed byte count without writing to disk or block devices.
	_, _ = fmt.Fprintf(progress, "[verify] validating EFI decompressed length (%d bytes expected)\n", m.Artifacts.EFIImage.ExpectedUncompressedSizeBytes)
	counter := &byteCounterWriter{}
	if _, err := runner.RunToWriter(ctx, counter, "zstd", "-dc", "--", efiFull); err != nil {
		return nil, fmt.Errorf("EFI Zstandard decompression check failed: %w", err)
	}
	if counter.n != m.Artifacts.EFIImage.ExpectedUncompressedSizeBytes {
		return nil, fmt.Errorf("EFI decompressed byte count (%d) does not match manifest expected_uncompressed_size_bytes (%d)",
			counter.n, m.Artifacts.EFIImage.ExpectedUncompressedSizeBytes)
	}
	if counter.n != m.Source.EFIPartition.SizeBytes {
		return nil, fmt.Errorf("EFI decompressed byte count (%d) does not match recorded EFI partition size (%d)",
			counter.n, m.Source.EFIPartition.SizeBytes)
	}

	// 10. Validate Partclone ext4 image via partclone.chkimg (stream or temp-file mode).
	chkimgLog := filepath.Join(workDir, "partclone-chkimg.log")
	if mode == ChkimgModeStream {
		_, _ = fmt.Fprintf(progress, "[verify] validating Partclone image via stream input (partclone.chkimg -s -)\n")
		_, err := runner.RunPipeline(
			ctx,
			executil.CommandSpec{Name: "zstd", Args: []string{"-dc", "--", rootFull}},
			executil.CommandSpec{Name: "partclone.chkimg", Args: []string{"-s", "-", "-L", chkimgLog}},
		)
		if err != nil {
			return nil, fmt.Errorf("Partclone stream verification failed (if this Partclone build does not support -s -, retry with --chkimg-mode temp-file --tmp-dir DIR): %w", err)
		}
	} else {
		_, _ = fmt.Fprintf(progress, "[verify] validating Partclone image via temporary decompression under %s\n", workDir)
		tmpImg := filepath.Join(workDir, "root.ext4.partclone")
		f, err := os.OpenFile(tmpImg, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, fmt.Errorf("create temporary decompressed Partclone file: %w", err)
		}
		_, decErr := runner.RunToWriter(ctx, f, "zstd", "-dc", "--", rootFull)
		syncErr := f.Sync()
		closeErr := f.Close()
		if decErr != nil {
			_ = os.Remove(tmpImg)
			return nil, fmt.Errorf("decompress root image for temp-file verification: %w", decErr)
		}
		if syncErr != nil {
			_ = os.Remove(tmpImg)
			return nil, fmt.Errorf("fsync temporary decompressed Partclone file: %w", syncErr)
		}
		if closeErr != nil {
			_ = os.Remove(tmpImg)
			return nil, fmt.Errorf("close temporary decompressed Partclone file: %w", closeErr)
		}
		if _, err := runner.Run(ctx, "partclone.chkimg", "-s", tmpImg, "-L", chkimgLog); err != nil {
			_ = os.Remove(tmpImg)
			return nil, fmt.Errorf("Partclone temp-file verification failed: %w", err)
		}
		_ = os.Remove(tmpImg)
	}

	_, _ = fmt.Fprintf(progress, "[verify] artifact integrity verification passed (%s, captured %s, %d files verified).\n",
		m.Stage, m.CapturedAtUTC, len(expectedSet))
	_, _ = fmt.Fprintf(progress, "[verify] note: integrity verification confirms completeness, checksums, compressed streams, Partclone structure, and manifest consistency; it does NOT prove authenticity or a successful restoration/boot.\n")

	return &Result{
		Manifest:             &m,
		CheckedFiles:         len(expectedSet),
		EFIDecompressedBytes: counter.n,
		ChkimgMode:           mode,
	}, nil
}

func collectDiskFilesStrictly(rootDir string) ([]string, error) {
	var files []string
	var walk func(relPrefix string) error
	walk = func(relPrefix string) error {
		curDir := rootDir
		if relPrefix != "" {
			curDir = filepath.Join(rootDir, filepath.FromSlash(relPrefix))
		}
		entries, err := os.ReadDir(curDir)
		if err != nil {
			return fmt.Errorf("read directory %s: %w", curDir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			rel := name
			if relPrefix != "" {
				rel = relPrefix + "/" + name
			}
			full := filepath.Join(curDir, name)
			info, err := os.Lstat(full)
			if err != nil {
				return fmt.Errorf("stat %s: %w", rel, err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("refusing symlink inside artifact directory: %s", rel)
			}
			if info.IsDir() {
				if err := walk(rel); err != nil {
					return err
				}
				continue
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("refusing non-regular file inside artifact directory: %s (mode=%s)", rel, info.Mode())
			}
			files = append(files, rel)
		}
		return nil
	}
	if err := walk(""); err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

func checkExactFileSize(rootDir, rel string, expected uint64, label string) error {
	_, info, err := publish.ConfinedRegularFile(rootDir, rel)
	if err != nil {
		return err
	}
	if uint64(info.Size()) != expected {
		return fmt.Errorf("%s mismatch for %s: manifest=%d actual=%d", label, rel, expected, info.Size())
	}
	return nil
}

func parseSHA256SUMS(data []byte) (map[string]string, error) {
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.HasSuffix(content, "\n") {
		return nil, errors.New("SHA256SUMS must end with a newline")
	}
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	if len(lines) == 0 {
		return nil, errors.New("SHA256SUMS has no entries")
	}
	sums := make(map[string]string, len(lines))
	for i, line := range lines {
		match := checksumLineRe.FindStringSubmatch(line)
		if match == nil {
			return nil, fmt.Errorf("malformed SHA256SUMS entry on line %d", i+1)
		}
		digest := match[1]
		rel := match[2]
		if err := manifest.ValidateRelativeArtifactPath(rel); err != nil {
			return nil, fmt.Errorf("unsafe path in SHA256SUMS line %d: %w", i+1, err)
		}
		if rel == manifest.ChecksumsFilename {
			return nil, fmt.Errorf("SHA256SUMS must not list itself (line %d)", i+1)
		}
		if _, dup := sums[rel]; dup {
			return nil, fmt.Errorf("duplicate SHA256SUMS entry for %q (line %d)", rel, i+1)
		}
		sums[rel] = digest
	}
	return sums, nil
}

func verifyExactChecksumCoverage(rootDir string, expected map[string]struct{}, parsed map[string]string) error {
	for rel := range expected {
		if _, ok := parsed[rel]; !ok {
			return fmt.Errorf("SHA256SUMS is missing required entry for %s", rel)
		}
	}
	for rel := range parsed {
		if _, ok := expected[rel]; !ok {
			return fmt.Errorf("SHA256SUMS contains unexpected entry for %s", rel)
		}
	}

	sorted := make([]string, 0, len(expected))
	for rel := range expected {
		sorted = append(sorted, rel)
	}
	sort.Strings(sorted)

	for _, rel := range sorted {
		full, _, err := publish.ConfinedRegularFile(rootDir, rel)
		if err != nil {
			return err
		}
		actual, _, err := publish.SHA256File(full)
		if err != nil {
			return err
		}
		if actual != parsed[rel] {
			return fmt.Errorf("SHA-256 mismatch for %s: expected=%s actual=%s", rel, parsed[rel], actual)
		}
	}
	return nil
}

type lsblkMetadataDoc struct {
	BlockDevices []lsblkMetadataNode `json:"blockdevices"`
}

type lsblkMetadataNode struct {
	Path     string              `json:"path"`
	Name     string              `json:"name"`
	KName    string              `json:"kname"`
	Size     json.Number         `json:"size"`
	PTType   string              `json:"pttype"`
	PartUUID string              `json:"partuuid"`
	Children []lsblkMetadataNode `json:"children"`
}

type sfdiskMetadataDoc struct {
	PartitionTable struct {
		Label  string `json:"label"`
		Device string `json:"device"`
	} `json:"partitiontable"`
}

func crossCheckDeviceMetadata(rootDir string, m *manifest.Manifest) error {
	lsblkFull, _, err := publish.ConfinedRegularFile(rootDir, "metadata/lsblk-disk.json")
	if err != nil {
		return err
	}
	lsblkBytes, err := os.ReadFile(lsblkFull)
	if err != nil {
		return fmt.Errorf("read metadata/lsblk-disk.json: %w", err)
	}
	if err := manifest.CheckNoDuplicateJSONKeys(lsblkBytes); err != nil {
		return fmt.Errorf("metadata/lsblk-disk.json JSON validation failed: %w", err)
	}
	var lsblkDoc lsblkMetadataDoc
	dec := json.NewDecoder(strings.NewReader(string(lsblkBytes)))
	dec.UseNumber()
	if err := dec.Decode(&lsblkDoc); err != nil {
		return fmt.Errorf("decode metadata/lsblk-disk.json: %w", err)
	}
	if len(lsblkDoc.BlockDevices) != 1 {
		return fmt.Errorf("metadata/lsblk-disk.json must describe exactly 1 source disk, got %d", len(lsblkDoc.BlockDevices))
	}
	diskNode := lsblkDoc.BlockDevices[0]
	if diskNode.Size.String() != "" {
		sz, err := diskNode.Size.Int64()
		if err != nil || sz <= 0 || uint64(sz) != m.Source.Disk.SizeBytes {
			return fmt.Errorf("metadata/lsblk-disk.json disk size (%s) disagrees with manifest (%d)", diskNode.Size.String(), m.Source.Disk.SizeBytes)
		}
	}
	if diskNode.PTType != "" && diskNode.PTType != "gpt" {
		return fmt.Errorf("metadata/lsblk-disk.json pttype=%q disagrees with manifest gpt", diskNode.PTType)
	}
	if len(diskNode.Children) > 0 {
		partSizesByUUID := make(map[string]uint64, len(diskNode.Children))
		for _, ch := range diskNode.Children {
			if ch.PartUUID != "" && ch.Size.String() != "" {
				if sz, err := ch.Size.Int64(); err == nil && sz > 0 {
					partSizesByUUID[strings.ToLower(ch.PartUUID)] = uint64(sz)
				}
			}
		}
		if len(partSizesByUUID) > 0 {
			for _, p := range []manifest.PartitionRecord{
				m.Source.RootPartition,
				m.Source.EFIPartition,
				m.Source.ProtectedPersistentPartition.PartitionRecord,
			} {
				if metaSz, ok := partSizesByUUID[strings.ToLower(p.PartUUID)]; ok && metaSz != p.SizeBytes {
					return fmt.Errorf("metadata/lsblk-disk.json size (%d) for partuuid %s disagrees with manifest (%d)", metaSz, p.PartUUID, p.SizeBytes)
				}
			}
		}
	}

	sfdiskFull, _, err := publish.ConfinedRegularFile(rootDir, "metadata/sfdisk.json")
	if err != nil {
		return err
	}
	sfdiskBytes, err := os.ReadFile(sfdiskFull)
	if err != nil {
		return fmt.Errorf("read metadata/sfdisk.json: %w", err)
	}
	if err := manifest.CheckNoDuplicateJSONKeys(sfdiskBytes); err != nil {
		return fmt.Errorf("metadata/sfdisk.json JSON validation failed: %w", err)
	}
	var sfDoc sfdiskMetadataDoc
	if err := json.Unmarshal(sfdiskBytes, &sfDoc); err != nil {
		return fmt.Errorf("decode metadata/sfdisk.json: %w", err)
	}
	if sfDoc.PartitionTable.Label != "gpt" {
		return fmt.Errorf("metadata/sfdisk.json label=%q (expected gpt)", sfDoc.PartitionTable.Label)
	}

	return nil
}
