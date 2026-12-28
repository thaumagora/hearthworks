package preflight

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"hearthworks/baremetal/imaging/internal/executil"
	"hearthworks/baremetal/imaging/internal/manifest"
)

const (
	// ConservativeOverheadBytes reserves headroom for GPT backup, metadata,
	// external files, manifest, checksums, and Zstandard frame headers without
	// assuming any compression savings on image payloads.
	ConservativeOverheadBytes uint64 = 64 * 1024 * 1024

	// Linux statfs filesystem magic constants for disallowed ephemeral/live filesystems.
	tmpfsMagic     int64 = 0x01021994
	ramfsMagic     int64 = 0x858458f6
	overlayfsMagic int64 = 0x794c7630
	squashfsMagic  int64 = 0x73717368
)

var (
	stableDeviceRe = regexp.MustCompile(`^/dev/disk/by-(id|partuuid|partlabel|uuid|path|diskseq)/[^/]+$`)
	majMinRe       = regexp.MustCompile(`^([0-9]+):([0-9]+)$`)
)

var disallowedDestFSTypes = map[string]struct{}{
	"":           {},
	"tmpfs":      {},
	"ramfs":      {},
	"rootfs":     {},
	"overlay":    {},
	"overlayfs":  {},
	"squashfs":   {},
	"aufs":       {},
	"devtmpfs":   {},
	"proc":       {},
	"sysfs":      {},
	"cgroup":     {},
	"cgroup2":    {},
	"fuse.lxcfs": {},
}

// BlockDeviceStat captures resolved path and kernel major/minor identity.
type BlockDeviceStat struct {
	ResolvedPath string
	Major        uint32
	Minor        uint32
	IsBlock      bool
}

// FSStats captures available space and filesystem magic from statfs.
type FSStats struct {
	AvailableBytes uint64
	FSTypeMagic    int64
}

// System abstracts Linux kernel/sysfs/filesystem inspection for unit testing.
type System interface {
	ResolveBlockDevice(stablePath string) (BlockDeviceStat, error)
	ResolveCanonicalPath(path string) (string, error)
	StatDir(path string) (os.FileInfo, error)
	CheckWritable(path string) error
	StatFS(path string) (FSStats, error)
	ReadBlockHolders(kname string) ([]string, error)
	ReadMDStat() ([]byte, bool, error)
	IsZFSModuleLoaded() bool
	ReadOSReleasePrettyName() string
}

// LinuxSystem implements System using real Linux syscalls and /sys /proc files.
type LinuxSystem struct{}

func NewLinuxSystem() *LinuxSystem {
	return &LinuxSystem{}
}

func (s *LinuxSystem) ResolveBlockDevice(stablePath string) (BlockDeviceStat, error) {
	resolved, err := filepath.EvalSymlinks(stablePath)
	if err != nil {
		return BlockDeviceStat{}, fmt.Errorf("resolve symlink %s: %w", stablePath, err)
	}
	var st syscall.Stat_t
	if err := syscall.Stat(resolved, &st); err != nil {
		return BlockDeviceStat{}, fmt.Errorf("stat %s: %w", resolved, err)
	}
	isBlock := (st.Mode & syscall.S_IFMT) == syscall.S_IFBLK
	major, minor := decodeLinuxRdev(uint64(st.Rdev))
	return BlockDeviceStat{
		ResolvedPath: resolved,
		Major:        major,
		Minor:        minor,
		IsBlock:      isBlock,
	}, nil
}

func decodeLinuxRdev(rdev uint64) (uint32, uint32) {
	major := uint32(((rdev >> 8) & 0xfff) | ((rdev >> 32) &^ 0xfff))
	minor := uint32((rdev & 0xff) | ((rdev >> 12) &^ 0xff))
	return major, minor
}

func (s *LinuxSystem) ResolveCanonicalPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func (s *LinuxSystem) StatDir(path string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", path)
	}
	return info, nil
}

func (s *LinuxSystem) CheckWritable(path string) error {
	const wOK = 0x2
	if err := syscall.Access(path, wOK); err != nil {
		return fmt.Errorf("directory %s is not writable: %w", path, err)
	}
	return nil
}

func (s *LinuxSystem) StatFS(path string) (FSStats, error) {
	var sfs syscall.Statfs_t
	if err := syscall.Statfs(path, &sfs); err != nil {
		return FSStats{}, fmt.Errorf("statfs %s: %w", path, err)
	}
	if sfs.Bsize <= 0 {
		return FSStats{}, fmt.Errorf("statfs %s returned non-positive block size %d", path, sfs.Bsize)
	}
	return FSStats{
		AvailableBytes: sfs.Bavail * uint64(sfs.Bsize),
		FSTypeMagic:    int64(sfs.Type),
	}, nil
}

func normalizeKernelName(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "/dev/")
	return s
}

func normalizeLSBLKTree(n *lsblkNode) {
	n.KName = normalizeKernelName(n.KName)
	n.PKName = normalizeKernelName(n.PKName)
	for i := range n.Children {
		normalizeLSBLKTree(&n.Children[i])
	}
}

func (s *LinuxSystem) ReadBlockHolders(kname string) ([]string, error) {
	kname = normalizeKernelName(kname)
	if kname == "" || strings.Contains(kname, "/") || kname == "." || kname == ".." {
		return nil, fmt.Errorf("invalid block kernel name %q for sysfs holders lookup", kname)
	}
	holdersDir := filepath.Join("/sys/class/block", kname, "holders")
	entries, err := os.ReadDir(holdersDir)
	if err != nil {
		return nil, fmt.Errorf("read holders directory %s: %w", holdersDir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, nil
}

func (s *LinuxSystem) ReadMDStat() ([]byte, bool, error) {
	data, err := os.ReadFile("/proc/mdstat")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read /proc/mdstat: %w", err)
	}
	return data, true, nil
}

func (s *LinuxSystem) IsZFSModuleLoaded() bool {
	if _, err := os.Stat("/sys/module/zfs"); err == nil {
		return true
	}
	if _, err := os.Stat("/proc/spl/kstat/zfs"); err == nil {
		return true
	}
	return false
}

func (s *LinuxSystem) ReadOSReleasePrettyName() string {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "PRETTY_NAME=") {
			val := strings.TrimPrefix(line, "PRETTY_NAME=")
			return strings.Trim(strings.TrimSpace(val), `"`)
		}
	}
	return ""
}

// Config holds operator inputs for preflight validation.
type Config struct {
	DiskPath           string
	RootPartPath       string
	EFIPartPath        string
	PersistentPartPath string
	OutputDir          string
	OutputMount        string
	ArtifactName       string
	ChkimgMode         string
	VerifyTmpDir       string
	Runner             executil.Runner
	System             System
}

// CapacityEstimate summarizes conservative storage requirements without
// assuming compression savings.
type CapacityEstimate struct {
	DestinationAvailableBytes  uint64
	CaptureRequiredBytes       uint64
	VerifyTempRequiredBytes    uint64
	DestinationTotalRequired   uint64
	VerifyTmpDir               string
	VerifyTmpDirSameMount      bool
	VerifyTmpDirAvailableBytes uint64
}

// Result contains validated source, destination, and capacity facts.
type Result struct {
	Source         manifest.SourceInfo
	Destination    manifest.DestinationRecord
	OutputDirCanon string
	FinalDirPath   string
	Capacity       CapacityEstimate
	SourceIdent    SourceIdentities
}

// SourceIdentities tracks every device path, kname, and major:minor on the
// source physical disk (disk + all child partitions) for inactivity checks.
type SourceIdentities struct {
	Paths  map[string]struct{}
	KNames map[string]struct{}
	MajMin map[string]struct{}
}

// ValidateStableDevicePath ensures an operator-supplied device path uses a
// stable /dev/disk/by-* symlink rather than a transient kernel device name.
func ValidateStableDevicePath(label, path string) error {
	if !stableDeviceRe.MatchString(path) {
		return fmt.Errorf("%s must use a stable /dev/disk/by-* identifier (got %q)", label, path)
	}
	return nil
}

// Run executes the complete read-only preflight for dry-run and capture.
func Run(ctx context.Context, cfg Config) (*Result, error) {
	if cfg.Runner == nil {
		cfg.Runner = executil.NewOSRunner()
	}
	if cfg.System == nil {
		cfg.System = NewLinuxSystem()
	}

	if err := ValidateStableDevicePath("--disk", cfg.DiskPath); err != nil {
		return nil, err
	}
	if err := ValidateStableDevicePath("--root-part", cfg.RootPartPath); err != nil {
		return nil, err
	}
	if err := ValidateStableDevicePath("--efi-part", cfg.EFIPartPath); err != nil {
		return nil, err
	}
	if err := ValidateStableDevicePath("--persistent-part", cfg.PersistentPartPath); err != nil {
		return nil, err
	}
	if err := manifest.ValidateSafeName("artifact name", cfg.ArtifactName); err != nil {
		return nil, err
	}

	// Check required Linux utilities upfront.
	requiredCmds := []string{
		"blkid", "dd", "findmnt", "lsblk",
		"partclone.chkimg", "partclone.ext4",
		"sfdisk", "sgdisk", "swapon", "zstd",
	}
	for _, cmd := range requiredCmds {
		if _, err := cfg.Runner.LookPath(cmd); err != nil {
			return nil, fmt.Errorf("required command not found: %s: %w", cmd, err)
		}
	}

	// 1. Resolve all 4 source block devices and major:minor identities.
	diskStat, err := resolveBlockStrict(cfg.System, "--disk", cfg.DiskPath)
	if err != nil {
		return nil, err
	}
	rootStat, err := resolveBlockStrict(cfg.System, "--root-part", cfg.RootPartPath)
	if err != nil {
		return nil, err
	}
	efiStat, err := resolveBlockStrict(cfg.System, "--efi-part", cfg.EFIPartPath)
	if err != nil {
		return nil, err
	}
	persStat, err := resolveBlockStrict(cfg.System, "--persistent-part", cfg.PersistentPartPath)
	if err != nil {
		return nil, err
	}

	// Reject any alias collisions by both resolved path and major:minor.
	if err := checkDistinctDevices(
		namedStat{"--disk", diskStat},
		namedStat{"--root-part", rootStat},
		namedStat{"--efi-part", efiStat},
		namedStat{"--persistent-part", persStat},
	); err != nil {
		return nil, err
	}

	// 2. Inspect source disk tree via lsblk JSON.
	diskNode, err := inspectDiskLSBLK(ctx, cfg.Runner, diskStat.ResolvedPath)
	if err != nil {
		return nil, err
	}
	if err := verifyLSBLKNodeMatchesStat("--disk", diskNode, diskStat); err != nil {
		return nil, err
	}
	if diskNode.Type != "disk" {
		return nil, fmt.Errorf("--disk (%s) has lsblk type %q, expected \"disk\"", diskStat.ResolvedPath, diskNode.Type)
	}
	if diskNode.PTType != "gpt" {
		return nil, fmt.Errorf("--disk (%s) has partition table type %q, expected \"gpt\"", diskStat.ResolvedPath, diskNode.PTType)
	}
	if diskNode.Size == 0 || diskNode.LogSec == 0 || diskNode.PhySec == 0 {
		return nil, fmt.Errorf("--disk (%s) has incomplete geometry (size=%d, log-sec=%d, phy-sec=%d)",
			diskStat.ResolvedPath, diskNode.Size, diskNode.LogSec, diskNode.PhySec)
	}
	if diskNode.KName == "" {
		return nil, fmt.Errorf("--disk (%s) is missing kernel name (kname)", diskStat.ResolvedPath)
	}

	// Match the three operator-specified partitions strictly among direct children of diskNode.
	rootNode, err := findChildPartition("--root-part", diskNode, rootStat)
	if err != nil {
		return nil, err
	}
	efiNode, err := findChildPartition("--efi-part", diskNode, efiStat)
	if err != nil {
		return nil, err
	}
	persNode, err := findChildPartition("--persistent-part", diskNode, persStat)
	if err != nil {
		return nil, err
	}

	// Validate roles and filesystem signatures (cross-checked with read-only blkid -p).
	if err := validateRootPartition(ctx, cfg.Runner, rootNode, diskNode.KName); err != nil {
		return nil, err
	}
	if err := validateEFIPartition(ctx, cfg.Runner, efiNode, diskNode.KName); err != nil {
		return nil, err
	}
	if err := validatePersistentPartition(persNode, diskNode.KName); err != nil {
		return nil, err
	}

	if strings.EqualFold(rootNode.PartUUID, efiNode.PartUUID) ||
		strings.EqualFold(rootNode.PartUUID, persNode.PartUUID) ||
		strings.EqualFold(efiNode.PartUUID, persNode.PartUUID) {
		return nil, errors.New("source partitions do not have distinct PARTUUID values")
	}

	// Build complete source identity set (disk + every partition/descendant).
	ident := collectSourceIdentities(diskNode, diskStat)

	// 3. Verify entire source disk and all descendants are completely inactive.
	if err := checkSourceInactive(ctx, cfg.Runner, cfg.System, diskNode, ident); err != nil {
		return nil, err
	}

	sourceInfo := manifest.SourceInfo{
		Disk: manifest.DiskRecord{
			StablePath:              cfg.DiskPath,
			ResolvedPath:            diskStat.ResolvedPath,
			KName:                   diskNode.KName,
			Major:                   diskStat.Major,
			Minor:                   diskStat.Minor,
			SizeBytes:               uint64(diskNode.Size),
			LogicalSectorSizeBytes:  uint64(diskNode.LogSec),
			PhysicalSectorSizeBytes: uint64(diskNode.PhySec),
			Model:                   diskNode.Model,
			Serial:                  diskNode.Serial,
			WWN:                     diskNode.WWN,
			PTType:                  diskNode.PTType,
			PTUUID:                  diskNode.PTUUID,
		},
		RootPartition: partitionRecordFromNode(cfg.RootPartPath, rootStat, rootNode, diskNode.LogSec),
		EFIPartition:  partitionRecordFromNode(cfg.EFIPartPath, efiStat, efiNode, diskNode.LogSec),
		ProtectedPersistentPartition: manifest.ProtectedPartitionRecord{
			PartitionRecord: partitionRecordFromNode(cfg.PersistentPartPath, persStat, persNode, diskNode.LogSec),
			Imaged:          false,
		},
	}

	// 4. Validate destination directory, mountpoint, writability, independence, and capacity.
	destRecord, outCanon, destFS, err := validateDestination(ctx, cfg.Runner, cfg.System, cfg.OutputDir, cfg.OutputMount, ident)
	if err != nil {
		return nil, err
	}

	finalDir := filepath.Join(outCanon, cfg.ArtifactName)
	if _, err := os.Lstat(finalDir); err == nil {
		return nil, fmt.Errorf("destination artifact path already exists: %s", finalDir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("check destination artifact path %s: %w", finalDir, err)
	}

	// 5. Conservative space estimate (no compression savings assumed) + verify-tmp-dir validation.
	capEst, err := validateCapacity(ctx, cfg, sourceInfo, destRecord, outCanon, destFS, ident)
	if err != nil {
		return nil, err
	}

	return &Result{
		Source:         sourceInfo,
		Destination:    destRecord,
		OutputDirCanon: outCanon,
		FinalDirPath:   finalDir,
		Capacity:       capEst,
		SourceIdent:    ident,
	}, nil
}

// RecheckSourceBeforeRead repeats essential source identity and inactivity
// checks immediately before reading source partitions during capture.
func RecheckSourceBeforeRead(ctx context.Context, cfg Config, prev *Result) error {
	if cfg.Runner == nil {
		cfg.Runner = executil.NewOSRunner()
	}
	if cfg.System == nil {
		cfg.System = NewLinuxSystem()
	}
	diskStat, err := resolveBlockStrict(cfg.System, "--disk", cfg.DiskPath)
	if err != nil {
		return fmt.Errorf("pre-read recheck failed: %w", err)
	}
	if diskStat.ResolvedPath != prev.Source.Disk.ResolvedPath ||
		diskStat.Major != prev.Source.Disk.Major ||
		diskStat.Minor != prev.Source.Disk.Minor {
		return fmt.Errorf("pre-read recheck failed: --disk identity changed since preflight (%s %d:%d -> %s %d:%d)",
			prev.Source.Disk.ResolvedPath, prev.Source.Disk.Major, prev.Source.Disk.Minor,
			diskStat.ResolvedPath, diskStat.Major, diskStat.Minor)
	}
	diskNode, err := inspectDiskLSBLK(ctx, cfg.Runner, diskStat.ResolvedPath)
	if err != nil {
		return fmt.Errorf("pre-read recheck failed: %w", err)
	}
	if err := checkSourceInactive(ctx, cfg.Runner, cfg.System, diskNode, prev.SourceIdent); err != nil {
		return fmt.Errorf("pre-read recheck failed: %w", err)
	}
	return nil
}

type namedStat struct {
	label string
	stat  BlockDeviceStat
}

func resolveBlockStrict(sys System, label, stablePath string) (BlockDeviceStat, error) {
	st, err := sys.ResolveBlockDevice(stablePath)
	if err != nil {
		return BlockDeviceStat{}, fmt.Errorf("%s could not be resolved: %w", label, err)
	}
	if !st.IsBlock {
		return BlockDeviceStat{}, fmt.Errorf("%s (%s -> %s) is not a block device", label, stablePath, st.ResolvedPath)
	}
	return st, nil
}

func checkDistinctDevices(items ...namedStat) error {
	for i := 0; i < len(items); i++ {
		for j := i + 1; j < len(items); j++ {
			a, b := items[i], items[j]
			if a.stat.ResolvedPath == b.stat.ResolvedPath ||
				(a.stat.Major == b.stat.Major && a.stat.Minor == b.stat.Minor) {
				return fmt.Errorf("%s (%s, %d:%d) and %s (%s, %d:%d) resolve to the same block device",
					a.label, a.stat.ResolvedPath, a.stat.Major, a.stat.Minor,
					b.label, b.stat.ResolvedPath, b.stat.Major, b.stat.Minor)
			}
		}
	}
	return nil
}

// flexUint64 unmarshals JSON numbers or numeric strings (or null as 0) because
// util-linux lsblk --json varies across versions.
type flexUint64 uint64

func (f *flexUint64) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" || s == `""` {
		*f = 0
		return nil
	}
	s = strings.Trim(s, `"`)
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid uint64 value %q: %w", s, err)
	}
	*f = flexUint64(v)
	return nil
}

type lsblkOutput struct {
	BlockDevices []lsblkNode `json:"blockdevices"`
}

type lsblkNode struct {
	Name        string      `json:"name"`
	Path        string      `json:"path"`
	KName       string      `json:"kname"`
	PKName      string      `json:"pkname"`
	MajMin      string      `json:"maj:min"`
	Type        string      `json:"type"`
	Size        flexUint64  `json:"size"`
	Start       flexUint64  `json:"start"`
	LogSec      flexUint64  `json:"log-sec"`
	PhySec      flexUint64  `json:"phy-sec"`
	Model       string      `json:"model"`
	Serial      string      `json:"serial"`
	WWN         string      `json:"wwn"`
	PTType      string      `json:"pttype"`
	PTUUID      string      `json:"ptuuid"`
	PartType    string      `json:"parttype"`
	PartUUID    string      `json:"partuuid"`
	PartLabel   string      `json:"partlabel"`
	FSType      string      `json:"fstype"`
	UUID        string      `json:"uuid"`
	Label       string      `json:"label"`
	Mountpoint  string      `json:"mountpoint"`
	Mountpoints []string    `json:"mountpoints"`
	Children    []lsblkNode `json:"children"`
}

func (n lsblkNode) effectivePath() string {
	if n.Path != "" {
		return n.Path
	}
	return n.Name
}

func parseMajMin(s string) (uint32, uint32, error) {
	m := majMinRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, 0, fmt.Errorf("invalid maj:min %q", s)
	}
	maj, err := strconv.ParseUint(m[1], 10, 32)
	if err != nil {
		return 0, 0, err
	}
	min, err := strconv.ParseUint(m[2], 10, 32)
	if err != nil {
		return 0, 0, err
	}
	return uint32(maj), uint32(min), nil
}

func inspectDiskLSBLK(ctx context.Context, runner executil.Runner, diskDev string) (lsblkNode, error) {
	res, err := runner.Run(ctx, "lsblk", "--json", "--bytes", "--paths", "--output-all", "--", diskDev)
	if err != nil {
		return lsblkNode{}, fmt.Errorf("lsblk inspection failed for %s: %w", diskDev, err)
	}
	if err := manifest.CheckNoDuplicateJSONKeys(res.Stdout); err != nil {
		return lsblkNode{}, fmt.Errorf("malformed lsblk JSON for %s: %w", diskDev, err)
	}
	var out lsblkOutput
	if err := json.Unmarshal(res.Stdout, &out); err != nil {
		return lsblkNode{}, fmt.Errorf("decode lsblk JSON for %s: %w", diskDev, err)
	}
	if len(out.BlockDevices) != 1 {
		return lsblkNode{}, fmt.Errorf("ambiguous lsblk output for %s: expected 1 root device, got %d", diskDev, len(out.BlockDevices))
	}
	normalizeLSBLKTree(&out.BlockDevices[0])
	return out.BlockDevices[0], nil
}

func verifyLSBLKNodeMatchesStat(label string, node lsblkNode, st BlockDeviceStat) error {
	if node.MajMin == "" {
		return fmt.Errorf("%s lsblk output is missing maj:min", label)
	}
	maj, min, err := parseMajMin(node.MajMin)
	if err != nil {
		return fmt.Errorf("%s lsblk has invalid maj:min: %w", label, err)
	}
	if maj != st.Major || min != st.Minor {
		return fmt.Errorf("%s major:minor mismatch between stat (%d:%d) and lsblk (%d:%d)", label, st.Major, st.Minor, maj, min)
	}
	return nil
}

func findChildPartition(label string, disk lsblkNode, st BlockDeviceStat) (lsblkNode, error) {
	wantMM := fmt.Sprintf("%d:%d", st.Major, st.Minor)
	var matches []lsblkNode
	for _, ch := range disk.Children {
		if ch.MajMin == wantMM || ch.effectivePath() == st.ResolvedPath {
			matches = append(matches, ch)
		}
	}
	if len(matches) == 0 {
		return lsblkNode{}, fmt.Errorf("%s (%s, %s) is not a partition belonging to --disk (%s)", label, st.ResolvedPath, wantMM, disk.effectivePath())
	}
	if len(matches) > 1 {
		return lsblkNode{}, fmt.Errorf("%s matched multiple children on --disk (%s)", label, disk.effectivePath())
	}
	ch := matches[0]
	if err := verifyLSBLKNodeMatchesStat(label, ch, st); err != nil {
		return lsblkNode{}, err
	}
	if ch.Type != "part" {
		return lsblkNode{}, fmt.Errorf("%s (%s) has type %q, expected \"part\"", label, st.ResolvedPath, ch.Type)
	}
	if ch.PKName != "" && ch.PKName != disk.KName {
		return lsblkNode{}, fmt.Errorf("%s parent kname %q does not match --disk kname %q", label, ch.PKName, disk.KName)
	}
	return ch, nil
}

func validateRootPartition(ctx context.Context, runner executil.Runner, node lsblkNode, diskKName string) error {
	if node.Size == 0 {
		return fmt.Errorf("--root-part (%s) has zero size", node.effectivePath())
	}
	if node.PartUUID == "" {
		return fmt.Errorf("--root-part (%s) is missing PARTUUID", node.effectivePath())
	}
	if node.FSType != "ext4" {
		return fmt.Errorf("--root-part (%s) has fstype %q, expected \"ext4\"", node.effectivePath(), node.FSType)
	}
	if node.PKName != "" && node.PKName != diskKName {
		return fmt.Errorf("--root-part (%s) parent %q != disk %q", node.effectivePath(), node.PKName, diskKName)
	}
	return crossCheckBlkidFSType(ctx, runner, "--root-part", node.effectivePath(), "ext4")
}

func validateEFIPartition(ctx context.Context, runner executil.Runner, node lsblkNode, diskKName string) error {
	if node.Size == 0 {
		return fmt.Errorf("--efi-part (%s) has zero size", node.effectivePath())
	}
	if node.PartUUID == "" {
		return fmt.Errorf("--efi-part (%s) is missing PARTUUID", node.effectivePath())
	}
	if node.FSType != "vfat" {
		return fmt.Errorf("--efi-part (%s) has fstype %q, expected \"vfat\"", node.effectivePath(), node.FSType)
	}
	if !strings.EqualFold(node.PartType, manifest.EFIPartTypeGUID) {
		return fmt.Errorf("--efi-part (%s) has PARTTYPE %q, expected EFI System Partition GUID %s",
			node.effectivePath(), node.PartType, manifest.EFIPartTypeGUID)
	}
	if node.PKName != "" && node.PKName != diskKName {
		return fmt.Errorf("--efi-part (%s) parent %q != disk %q", node.effectivePath(), node.PKName, diskKName)
	}
	return crossCheckBlkidFSType(ctx, runner, "--efi-part", node.effectivePath(), "vfat")
}

func validatePersistentPartition(node lsblkNode, diskKName string) error {
	if node.Size == 0 {
		return fmt.Errorf("--persistent-part (%s) has zero size", node.effectivePath())
	}
	if node.PartUUID == "" {
		return fmt.Errorf("--persistent-part (%s) is missing PARTUUID", node.effectivePath())
	}
	if node.PKName != "" && node.PKName != diskKName {
		return fmt.Errorf("--persistent-part (%s) parent %q != disk %q", node.effectivePath(), node.PKName, diskKName)
	}
	return nil
}

func crossCheckBlkidFSType(ctx context.Context, runner executil.Runner, label, devPath, expected string) error {
	res, err := runner.Run(ctx, "blkid", "-p", "-o", "value", "-s", "TYPE", "--", devPath)
	if err != nil {
		return fmt.Errorf("read-only blkid probe failed for %s (%s): %w", label, devPath, err)
	}
	got := strings.TrimSpace(string(res.Stdout))
	if got == "" {
		return fmt.Errorf("read-only blkid probe returned empty filesystem type for %s (%s); expected %q", label, devPath, expected)
	}
	if got != expected {
		return fmt.Errorf("%s (%s) filesystem signature mismatch: lsblk=%q blkid=%q", label, devPath, expected, got)
	}
	return nil
}

func partitionRecordFromNode(stablePath string, st BlockDeviceStat, node lsblkNode, diskLogSec flexUint64) manifest.PartitionRecord {
	secSize := uint64(node.LogSec)
	if secSize == 0 {
		secSize = uint64(diskLogSec)
	}
	pkname := node.PKName
	return manifest.PartitionRecord{
		StablePath:      stablePath,
		ResolvedPath:    st.ResolvedPath,
		KName:           node.KName,
		ParentKName:     pkname,
		Major:           st.Major,
		Minor:           st.Minor,
		SizeBytes:       uint64(node.Size),
		StartSector:     uint64(node.Start),
		SectorSizeBytes: secSize,
		FSType:          node.FSType,
		UUID:            node.UUID,
		Label:           node.Label,
		PartUUID:        node.PartUUID,
		PartLabel:       node.PartLabel,
		PartType:        strings.ToLower(node.PartType),
	}
}

func collectSourceIdentities(disk lsblkNode, diskStat BlockDeviceStat) SourceIdentities {
	ident := SourceIdentities{
		Paths:  map[string]struct{}{},
		KNames: map[string]struct{}{},
		MajMin: map[string]struct{}{},
	}
	ident.Paths[diskStat.ResolvedPath] = struct{}{}
	ident.MajMin[fmt.Sprintf("%d:%d", diskStat.Major, diskStat.Minor)] = struct{}{}

	var addNode func(n lsblkNode)
	addNode = func(n lsblkNode) {
		if p := n.effectivePath(); p != "" {
			ident.Paths[p] = struct{}{}
		}
		if n.KName != "" {
			ident.KNames[n.KName] = struct{}{}
		}
		if n.MajMin != "" {
			ident.MajMin[strings.TrimSpace(n.MajMin)] = struct{}{}
		}
		for _, ch := range n.Children {
			addNode(ch)
		}
	}
	addNode(disk)
	return ident
}

type findmntOutput struct {
	Filesystems []findmntEntry `json:"filesystems"`
}

type findmntEntry struct {
	Target  string `json:"target"`
	Source  string `json:"source"`
	FSType  string `json:"fstype"`
	Options string `json:"options"`
	MajMin  string `json:"maj:min"`
}

func checkSourceInactive(ctx context.Context, runner executil.Runner, sys System, disk lsblkNode, ident SourceIdentities) error {
	// 1. Check lsblk tree for any active mountpoints or nested DM/LUKS/LVM/RAID children.
	var checkTree func(n lsblkNode, depth int) error
	checkTree = func(n lsblkNode, depth int) error {
		if n.Mountpoint != "" {
			return fmt.Errorf("source device %s is mounted at %s", n.effectivePath(), n.Mountpoint)
		}
		for _, mp := range n.Mountpoints {
			if strings.TrimSpace(mp) != "" {
				return fmt.Errorf("source device %s is mounted/in-use at %s", n.effectivePath(), mp)
			}
		}
		if depth >= 1 && len(n.Children) > 0 {
			return fmt.Errorf("source partition %s has active child/holder layer %s (%s)",
				n.effectivePath(), n.Children[0].effectivePath(), n.Children[0].Type)
		}
		for _, ch := range n.Children {
			if err := checkTree(ch, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := checkTree(disk, 0); err != nil {
		return err
	}

	// 2. Check all system mounts via findmnt --json --list, matching by major:minor and resolved alias paths.
	mntRes, err := runner.Run(ctx, "findmnt", "--json", "--list", "--output", "TARGET,SOURCE,MAJ:MIN,FSTYPE,OPTIONS")
	if err != nil {
		return fmt.Errorf("findmnt active-mount inspection failed: %w", err)
	}
	if err := manifest.CheckNoDuplicateJSONKeys(mntRes.Stdout); err != nil {
		return fmt.Errorf("malformed findmnt JSON during mount check: %w", err)
	}
	var mntOut findmntOutput
	if err := json.Unmarshal(mntRes.Stdout, &mntOut); err != nil {
		return fmt.Errorf("decode findmnt JSON during mount check: %w", err)
	}
	for _, entry := range mntOut.Filesystems {
		if mm := strings.TrimSpace(entry.MajMin); mm != "" {
			if _, hit := ident.MajMin[mm]; hit {
				return fmt.Errorf("source device (maj:min %s) is actively mounted at %s (source=%s)", mm, entry.Target, entry.Source)
			}
		}
		srcDev := stripSubvolSuffix(entry.Source)
		if srcDev != "" {
			if _, hit := ident.Paths[srcDev]; hit {
				return fmt.Errorf("source device %s is actively mounted at %s", srcDev, entry.Target)
			}
			if strings.HasPrefix(srcDev, "/dev/") {
				if st, err := sys.ResolveBlockDevice(srcDev); err == nil && st.IsBlock {
					mm := fmt.Sprintf("%d:%d", st.Major, st.Minor)
					if _, hit := ident.MajMin[mm]; hit {
						return fmt.Errorf("source device alias %s -> %s (%s) is actively mounted at %s", srcDev, st.ResolvedPath, mm, entry.Target)
					}
					if _, hit := ident.Paths[st.ResolvedPath]; hit {
						return fmt.Errorf("source device alias %s -> %s is actively mounted at %s", srcDev, st.ResolvedPath, entry.Target)
					}
				}
			}
		}
	}

	// 3. Check active swap via swapon --show=NAME --noheadings.
	swapRes, err := runner.Run(ctx, "swapon", "--show=NAME", "--noheadings")
	if err != nil {
		return fmt.Errorf("swapon active-swap inspection failed: %w", err)
	}
	for _, line := range strings.Split(string(swapRes.Stdout), "\n") {
		swapEntry := strings.TrimSpace(line)
		if swapEntry == "" {
			continue
		}
		if _, hit := ident.Paths[swapEntry]; hit {
			return fmt.Errorf("source device %s is active swap", swapEntry)
		}
		if strings.HasPrefix(swapEntry, "/dev/") {
			if st, err := sys.ResolveBlockDevice(swapEntry); err == nil && st.IsBlock {
				mm := fmt.Sprintf("%d:%d", st.Major, st.Minor)
				if _, hit := ident.MajMin[mm]; hit {
					return fmt.Errorf("source device alias %s -> %s (%s) is active swap", swapEntry, st.ResolvedPath, mm)
				}
			}
		}
	}

	// 4. Check sysfs holders for source disk and every partition.
	for kname := range ident.KNames {
		holders, err := sys.ReadBlockHolders(kname)
		if err != nil {
			return fmt.Errorf("indeterminate holder state for source device %s: %w", kname, err)
		}
		if len(holders) > 0 {
			return fmt.Errorf("source device %s has active kernel holders: %s", kname, strings.Join(holders, ", "))
		}
	}

	// 5. Check /proc/mdstat for active software RAID arrays using any source device.
	mdData, mdExists, err := sys.ReadMDStat()
	if err != nil {
		return fmt.Errorf("indeterminate RAID state from /proc/mdstat: %w", err)
	}
	if mdExists {
		for _, line := range strings.Split(string(mdData), "\n") {
			trimmed := strings.TrimSpace(line)
			if !strings.HasPrefix(trimmed, "md") || !strings.Contains(trimmed, ":") {
				continue
			}
			fields := strings.Fields(trimmed)
			for _, f := range fields[2:] {
				member := f
				if idx := strings.IndexByte(member, '['); idx > 0 {
					member = member[:idx]
				}
				if _, hit := ident.KNames[member]; hit {
					return fmt.Errorf("source device %s is a member of active MD RAID array (%s)", member, fields[0])
				}
			}
		}
	}

	// 6. Check active ZFS storage pools.
	if _, err := runner.LookPath("zpool"); err == nil {
		zpRes, zpErr := runner.Run(ctx, "zpool", "status", "-P")
		combined := string(zpRes.Stdout) + "\n" + string(zpRes.Stderr)
		if zpErr != nil {
			if !strings.Contains(strings.ToLower(combined), "no pools available") {
				return fmt.Errorf("indeterminate ZFS pool state (zpool status -P failed): %w", zpErr)
			}
		} else if !strings.Contains(strings.ToLower(combined), "no pools available") {
			if err := checkZPoolOutputForSource(sys, string(zpRes.Stdout), ident); err != nil {
				return err
			}
		}
	} else if sys.IsZFSModuleLoaded() {
		return errors.New("ZFS kernel module is loaded but zpool utility is unavailable; cannot verify pool inactivity")
	}

	return nil
}

func checkZPoolOutputForSource(sys System, output string, ident SourceIdentities) error {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		token := fields[0]
		if strings.HasPrefix(token, "/dev/") {
			if _, hit := ident.Paths[token]; hit {
				return fmt.Errorf("source device %s is active in an imported ZFS pool", token)
			}
			if st, err := sys.ResolveBlockDevice(token); err == nil && st.IsBlock {
				mm := fmt.Sprintf("%d:%d", st.Major, st.Minor)
				if _, hit := ident.MajMin[mm]; hit {
					return fmt.Errorf("source device alias %s -> %s (%s) is active in an imported ZFS pool", token, st.ResolvedPath, mm)
				}
				if _, hit := ident.Paths[st.ResolvedPath]; hit {
					return fmt.Errorf("source device alias %s -> %s is active in an imported ZFS pool", token, st.ResolvedPath)
				}
			}
		} else {
			if _, hit := ident.KNames[token]; hit {
				return fmt.Errorf("source device %s is active in an imported ZFS pool", token)
			}
		}
	}
	return nil
}

func stripSubvolSuffix(src string) string {
	if idx := strings.IndexByte(src, '['); idx > 0 {
		return src[:idx]
	}
	return src
}

func validateDestination(ctx context.Context, runner executil.Runner, sys System, outputDir, expectedMount string, sourceIdent SourceIdentities) (manifest.DestinationRecord, string, FSStats, error) {
	if _, err := sys.StatDir(outputDir); err != nil {
		return manifest.DestinationRecord{}, "", FSStats{}, fmt.Errorf("--output-dir must be an existing directory: %w", err)
	}
	outCanon, err := sys.ResolveCanonicalPath(outputDir)
	if err != nil {
		return manifest.DestinationRecord{}, "", FSStats{}, fmt.Errorf("resolve --output-dir %s: %w", outputDir, err)
	}

	entry, err := inspectTargetMount(ctx, runner, outCanon)
	if err != nil {
		return manifest.DestinationRecord{}, "", FSStats{}, fmt.Errorf("inspect mount for --output-dir (%s): %w", outCanon, err)
	}
	mountCanon, err := sys.ResolveCanonicalPath(entry.Target)
	if err != nil {
		return manifest.DestinationRecord{}, "", FSStats{}, fmt.Errorf("resolve destination mountpoint %s: %w", entry.Target, err)
	}

	if expectedMount != "" {
		if _, err := sys.StatDir(expectedMount); err != nil {
			return manifest.DestinationRecord{}, "", FSStats{}, fmt.Errorf("--output-mount must be an existing directory: %w", err)
		}
		expCanon, err := sys.ResolveCanonicalPath(expectedMount)
		if err != nil {
			return manifest.DestinationRecord{}, "", FSStats{}, fmt.Errorf("resolve --output-mount %s: %w", expectedMount, err)
		}
		if mountCanon != expCanon {
			return manifest.DestinationRecord{}, "", FSStats{}, fmt.Errorf("--output-dir (%s) resides on mount %s, which does not match --output-mount %s",
				outCanon, mountCanon, expCanon)
		}
		if outCanon != expCanon && !strings.HasPrefix(outCanon, expCanon+"/") {
			return manifest.DestinationRecord{}, "", FSStats{}, fmt.Errorf("--output-dir (%s) is not inside --output-mount (%s)", outCanon, expCanon)
		}
	} else if outCanon != mountCanon {
		return manifest.DestinationRecord{}, "", FSStats{}, fmt.Errorf("--output-dir (%s) is not an active mountpoint (mounted filesystem root is %s); pass --output-mount %s explicitly if using a subdirectory on that mount",
			outCanon, mountCanon, mountCanon)
	}

	if err := validatePersistentMountProperties(sys, outCanon, entry); err != nil {
		return manifest.DestinationRecord{}, "", FSStats{}, err
	}

	fsStats, err := sys.StatFS(outCanon)
	if err != nil {
		return manifest.DestinationRecord{}, "", FSStats{}, err
	}
	if err := checkDisallowedFSMagic(outCanon, fsStats.FSTypeMagic); err != nil {
		return manifest.DestinationRecord{}, "", FSStats{}, err
	}

	inspectable, err := checkDestinationAncestry(ctx, runner, sys, outCanon, entry, sourceIdent)
	if err != nil {
		return manifest.DestinationRecord{}, "", FSStats{}, err
	}

	rec := manifest.DestinationRecord{
		MountTarget:              mountCanon,
		MountSource:              entry.Source,
		FSType:                   entry.FSType,
		BlockAncestryInspectable: inspectable,
	}
	return rec, outCanon, fsStats, nil
}

func inspectTargetMount(ctx context.Context, runner executil.Runner, dir string) (findmntEntry, error) {
	res, err := runner.Run(ctx, "findmnt", "--json", "--target", dir, "--output", "TARGET,SOURCE,FSTYPE,OPTIONS,MAJ:MIN")
	if err != nil {
		return findmntEntry{}, fmt.Errorf("findmnt --target %s failed: %w", dir, err)
	}
	if err := manifest.CheckNoDuplicateJSONKeys(res.Stdout); err != nil {
		return findmntEntry{}, fmt.Errorf("malformed findmnt JSON for %s: %w", dir, err)
	}
	var out findmntOutput
	if err := json.Unmarshal(res.Stdout, &out); err != nil {
		return findmntEntry{}, fmt.Errorf("decode findmnt JSON for %s: %w", dir, err)
	}
	if len(out.Filesystems) != 1 {
		return findmntEntry{}, fmt.Errorf("indeterminate mount info for %s: expected 1 entry, got %d", dir, len(out.Filesystems))
	}
	entry := out.Filesystems[0]
	if entry.Target == "" || entry.Source == "" || entry.FSType == "" {
		return findmntEntry{}, fmt.Errorf("incomplete mount info for %s (target=%q source=%q fstype=%q)", dir, entry.Target, entry.Source, entry.FSType)
	}
	return entry, nil
}

func validatePersistentMountProperties(sys System, dir string, entry findmntEntry) error {
	fsLower := strings.ToLower(strings.TrimSpace(entry.FSType))
	if _, bad := disallowedDestFSTypes[fsLower]; bad {
		return fmt.Errorf("refusing ephemeral, RAM-backed, or live overlay filesystem for %s (fstype=%q)", dir, entry.FSType)
	}
	for _, opt := range strings.Split(entry.Options, ",") {
		if strings.TrimSpace(opt) == "ro" {
			return fmt.Errorf("destination filesystem for %s is mounted read-only", dir)
		}
	}
	if err := sys.CheckWritable(dir); err != nil {
		return err
	}
	return nil
}

func checkDisallowedFSMagic(dir string, magic int64) error {
	switch magic {
	case tmpfsMagic:
		return fmt.Errorf("refusing RAM-backed tmpfs destination for %s", dir)
	case ramfsMagic:
		return fmt.Errorf("refusing RAM-backed ramfs destination for %s", dir)
	case overlayfsMagic:
		return fmt.Errorf("refusing live overlayfs destination for %s", dir)
	case squashfsMagic:
		return fmt.Errorf("refusing squashfs destination for %s", dir)
	default:
		return nil
	}
}

func checkDestinationAncestry(ctx context.Context, runner executil.Runner, sys System, dir string, entry findmntEntry, sourceIdent SourceIdentities) (bool, error) {
	destDev := stripSubvolSuffix(entry.Source)
	isBlockBacked := strings.HasPrefix(destDev, "/dev/")
	if !isBlockBacked && entry.MajMin != "" {
		if maj, _, err := parseMajMin(entry.MajMin); err == nil && maj != 0 {
			isBlockBacked = true
		}
	}
	if !isBlockBacked {
		return false, nil
	}

	resolvedDev := destDev
	if st, err := sys.ResolveBlockDevice(destDev); err == nil && st.IsBlock {
		resolvedDev = st.ResolvedPath
		mm := fmt.Sprintf("%d:%d", st.Major, st.Minor)
		if _, hit := sourceIdent.MajMin[mm]; hit {
			return true, fmt.Errorf("destination %s is backed by source disk device %s (%s)", dir, resolvedDev, mm)
		}
		if _, hit := sourceIdent.Paths[resolvedDev]; hit {
			return true, fmt.Errorf("destination %s is backed by source disk device %s", dir, resolvedDev)
		}
	}

	res, err := runner.Run(ctx, "lsblk", "--json", "--inverse", "--paths", "--output", "PATH,KNAME,MAJ:MIN,TYPE", "--", resolvedDev)
	if err != nil {
		return true, fmt.Errorf("failed tracing backing block-device ancestry for destination %s (%s): %w", dir, resolvedDev, err)
	}
	if err := manifest.CheckNoDuplicateJSONKeys(res.Stdout); err != nil {
		return true, fmt.Errorf("malformed lsblk --inverse JSON for %s: %w", resolvedDev, err)
	}
	var inv lsblkOutput
	if err := json.Unmarshal(res.Stdout, &inv); err != nil {
		return true, fmt.Errorf("decode lsblk --inverse JSON for %s: %w", resolvedDev, err)
	}
	if len(inv.BlockDevices) == 0 {
		return true, fmt.Errorf("empty lsblk --inverse ancestry for destination %s (%s)", dir, resolvedDev)
	}

	var walkAncestry func(n lsblkNode) error
	walkAncestry = func(n lsblkNode) error {
		if p := n.effectivePath(); p != "" {
			if _, hit := sourceIdent.Paths[p]; hit {
				return fmt.Errorf("destination %s is backed by source disk device %s", dir, p)
			}
		}
		if n.KName != "" {
			if _, hit := sourceIdent.KNames[n.KName]; hit {
				return fmt.Errorf("destination %s is backed by source disk device %s", dir, n.KName)
			}
		}
		if mm := strings.TrimSpace(n.MajMin); mm != "" {
			if _, hit := sourceIdent.MajMin[mm]; hit {
				return fmt.Errorf("destination %s is backed by source disk device (maj:min %s)", dir, mm)
			}
		}
		for _, ch := range n.Children {
			if err := walkAncestry(ch); err != nil {
				return err
			}
		}
		return nil
	}
	for i := range inv.BlockDevices {
		normalizeLSBLKTree(&inv.BlockDevices[i])
		if err := walkAncestry(inv.BlockDevices[i]); err != nil {
			return true, err
		}
	}
	return true, nil
}

func validateCapacity(ctx context.Context, cfg Config, src manifest.SourceInfo, dest manifest.DestinationRecord, outCanon string, destFS FSStats, sourceIdent SourceIdentities) (CapacityEstimate, error) {
	captureReq := src.RootPartition.SizeBytes + src.EFIPartition.SizeBytes + ConservativeOverheadBytes
	est := CapacityEstimate{
		DestinationAvailableBytes: destFS.AvailableBytes,
		CaptureRequiredBytes:      captureReq,
		DestinationTotalRequired:  captureReq,
	}

	if cfg.ChkimgMode == "temp-file" {
		verifyDir := cfg.VerifyTmpDir
		if verifyDir == "" {
			// Default temporary decompression to destination independent storage (not RAM-backed /tmp).
			verifyDir = outCanon
		}
		if _, err := cfg.System.StatDir(verifyDir); err != nil {
			return est, fmt.Errorf("--verify-tmp-dir must be an existing directory: %w", err)
		}
		verifyCanon, err := cfg.System.ResolveCanonicalPath(verifyDir)
		if err != nil {
			return est, fmt.Errorf("resolve verify temporary directory %s: %w", verifyDir, err)
		}
		verifyMount, err := inspectTargetMount(ctx, cfg.Runner, verifyCanon)
		if err != nil {
			return est, fmt.Errorf("inspect mount for verify temporary directory %s: %w", verifyCanon, err)
		}
		if err := validatePersistentMountProperties(cfg.System, verifyCanon, verifyMount); err != nil {
			return est, fmt.Errorf("verify temporary directory invalid: %w", err)
		}
		verifyFS, err := cfg.System.StatFS(verifyCanon)
		if err != nil {
			return est, err
		}
		if err := checkDisallowedFSMagic(verifyCanon, verifyFS.FSTypeMagic); err != nil {
			return est, fmt.Errorf("verify temporary directory invalid: %w", err)
		}
		if _, err := checkDestinationAncestry(ctx, cfg.Runner, cfg.System, verifyCanon, verifyMount, sourceIdent); err != nil {
			return est, fmt.Errorf("verify temporary directory invalid: %w", err)
		}

		verifyMountCanon, err := cfg.System.ResolveCanonicalPath(verifyMount.Target)
		if err != nil {
			return est, err
		}
		est.VerifyTmpDir = verifyCanon
		est.VerifyTempRequiredBytes = src.RootPartition.SizeBytes
		est.VerifyTmpDirAvailableBytes = verifyFS.AvailableBytes
		if verifyMountCanon == dest.MountTarget {
			est.VerifyTmpDirSameMount = true
			est.DestinationTotalRequired += est.VerifyTempRequiredBytes
		} else {
			needVerify := est.VerifyTempRequiredBytes + ConservativeOverheadBytes
			if verifyFS.AvailableBytes < needVerify {
				return est, fmt.Errorf("insufficient space on --verify-tmp-dir (%s): available=%d bytes, conservative required=%d bytes (uncompressed root + overhead)",
					verifyCanon, verifyFS.AvailableBytes, needVerify)
			}
		}
	}

	if est.DestinationAvailableBytes < est.DestinationTotalRequired {
		return est, fmt.Errorf("insufficient destination space on %s: available=%d bytes, conservative required=%d bytes (root=%d + efi=%d + verify_temp=%d + overhead=%d; no compression savings assumed)",
			outCanon,
			est.DestinationAvailableBytes,
			est.DestinationTotalRequired,
			src.RootPartition.SizeBytes,
			src.EFIPartition.SizeBytes,
			est.VerifyTempRequiredBytes,
			ConservativeOverheadBytes)
	}

	return est, nil
}
