package capture

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearthworks/baremetal/imaging/internal/buildinfo"
	"hearthworks/baremetal/imaging/internal/executil"
	"hearthworks/baremetal/imaging/internal/manifest"
	"hearthworks/baremetal/imaging/internal/preflight"
	"hearthworks/baremetal/imaging/internal/publish"
)

const mockPartcloneMagic = "PARTCLONE_MOCK_MAGIC_V2\n"

type testCaptureSystem struct {
	blocks   map[string]preflight.BlockDeviceStat
	fsStats  map[string]preflight.FSStats
	holders  map[string][]string
	osPretty string
}

func newTestCaptureSystem(outDir string) *testCaptureSystem {
	return &testCaptureSystem{
		blocks: map[string]preflight.BlockDeviceStat{
			"/dev/disk/by-id/nvme-EXAMPLE_0001":                          {ResolvedPath: "/dev/nvme0n1", Major: 259, Minor: 0, IsBlock: true},
			"/dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111": {ResolvedPath: "/dev/nvme0n1p1", Major: 259, Minor: 1, IsBlock: true},
			"/dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222": {ResolvedPath: "/dev/nvme0n1p2", Major: 259, Minor: 2, IsBlock: true},
			"/dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333": {ResolvedPath: "/dev/nvme0n1p3", Major: 259, Minor: 3, IsBlock: true},
			"/dev/nvme0n1":   {ResolvedPath: "/dev/nvme0n1", Major: 259, Minor: 0, IsBlock: true},
			"/dev/nvme0n1p1": {ResolvedPath: "/dev/nvme0n1p1", Major: 259, Minor: 1, IsBlock: true},
			"/dev/nvme0n1p2": {ResolvedPath: "/dev/nvme0n1p2", Major: 259, Minor: 2, IsBlock: true},
			"/dev/nvme0n1p3": {ResolvedPath: "/dev/nvme0n1p3", Major: 259, Minor: 3, IsBlock: true},
			"/dev/sdc1":      {ResolvedPath: "/dev/sdc1", Major: 8, Minor: 33, IsBlock: true},
		},
		fsStats: map[string]preflight.FSStats{
			outDir: {AvailableBytes: 200 * 1024 * 1024 * 1024, FSTypeMagic: 0xef53},
		},
		holders: map[string][]string{
			"nvme0n1":   {},
			"nvme0n1p1": {},
			"nvme0n1p2": {},
			"nvme0n1p3": {},
		},
		osPretty: "SystemRescue 11.02",
	}
}

func (s *testCaptureSystem) ResolveBlockDevice(p string) (preflight.BlockDeviceStat, error) {
	st, ok := s.blocks[p]
	if !ok {
		return preflight.BlockDeviceStat{}, fmt.Errorf("not found: %s", p)
	}
	return st, nil
}
func (s *testCaptureSystem) ResolveCanonicalPath(p string) (string, error) {
	return filepath.Clean(p), nil
}
func (s *testCaptureSystem) StatDir(p string) (os.FileInfo, error) { return os.Stat(p) }
func (s *testCaptureSystem) CheckWritable(string) error            { return nil }
func (s *testCaptureSystem) StatFS(p string) (preflight.FSStats, error) {
	if st, ok := s.fsStats[p]; ok {
		return st, nil
	}
	return preflight.FSStats{AvailableBytes: 200 * 1024 * 1024 * 1024, FSTypeMagic: 0xef53}, nil
}
func (s *testCaptureSystem) ReadBlockHolders(k string) ([]string, error) { return s.holders[k], nil }
func (s *testCaptureSystem) ReadMDStat() ([]byte, bool, error)           { return nil, false, nil }
func (s *testCaptureSystem) IsZFSModuleLoaded() bool                     { return false }
func (s *testCaptureSystem) ReadOSReleasePrettyName() string             { return s.osPretty }

type testCaptureRunner struct {
	osRunner      *executil.OSRunner
	mountTarget   string
	efiSizeBytes  uint64
	failPartclone bool
	failChkimg    bool
	cancelOnRoot  func()
	partcloneArgs []string
	lsblkDiskJSON string
}

func newTestCaptureRunner(mountTarget string) *testCaptureRunner {
	efiSz := uint64(4096)
	return &testCaptureRunner{
		osRunner:     executil.NewOSRunner(),
		mountTarget:  mountTarget,
		efiSizeBytes: efiSz,
		lsblkDiskJSON: fmt.Sprintf(`{
  "blockdevices": [{
    "name": "/dev/nvme0n1", "path": "/dev/nvme0n1", "kname": "nvme0n1", "maj:min": "259:0",
    "type": "disk", "size": 512110190592, "log-sec": 512, "phy-sec": 4096,
    "model": "EXAMPLE SSD", "serial": "EX0001", "wwn": "eui.0001",
    "pttype": "gpt", "ptuuid": "00000000-0000-4000-8000-000000000000",
    "children": [
      {
        "path": "/dev/nvme0n1p1", "kname": "nvme0n1p1", "pkname": "nvme0n1", "maj:min": "259:1",
        "type": "part", "size": %d, "start": 2048, "log-sec": 512,
        "fstype": "vfat", "parttype": "%s",
        "partuuid": "11111111-1111-4111-8111-111111111111", "partlabel": "EFI"
      },
      {
        "path": "/dev/nvme0n1p2", "kname": "nvme0n1p2", "pkname": "nvme0n1", "maj:min": "259:2",
        "type": "part", "size": 68719476736, "start": 2099200, "log-sec": 512,
        "fstype": "ext4", "parttype": "0fc63daf-8483-4772-8e79-3d69d8477de4",
        "partuuid": "22222222-2222-4222-8222-222222222222", "partlabel": "root"
      },
      {
        "path": "/dev/nvme0n1p3", "kname": "nvme0n1p3", "pkname": "nvme0n1", "maj:min": "259:3",
        "type": "part", "size": 442316972032, "start": 136316928, "log-sec": 512,
        "fstype": "", "parttype": "6a898cc3-1dd2-11b2-99a6-080020736631",
        "partuuid": "33333333-3333-4333-8333-333333333333", "partlabel": "persistent"
      }
    ]
  }]
}`, efiSz, manifest.EFIPartTypeGUID),
	}
}

func (r *testCaptureRunner) LookPath(file string) (string, error) {
	if file == "zpool" {
		return "", errors.New("not installed")
	}
	if file == "zstd" {
		return r.osRunner.LookPath(file)
	}
	return "/usr/sbin/" + file, nil
}

func (r *testCaptureRunner) Run(ctx context.Context, name string, args ...string) (executil.CmdResult, error) {
	if err := ctx.Err(); err != nil {
		return executil.CmdResult{ExitCode: -1}, err
	}
	joined := strings.Join(args, " ")
	if len(args) == 1 && args[0] == "--version" {
		return executil.CmdResult{Stdout: []byte(name + " mock 1.0\n")}, nil
	}
	switch name {
	case "zstd":
		return r.osRunner.Run(ctx, name, args...)
	case "uname":
		return executil.CmdResult{Stdout: []byte("6.12.0-sysrescue\n")}, nil
	case "lsblk":
		if strings.Contains(joined, "--inverse") {
			return executil.CmdResult{Stdout: []byte(`{"blockdevices":[{"path":"/dev/sdc1","kname":"sdc1","maj:min":"8:33","type":"part","children":[{"path":"/dev/sdc","kname":"sdc","maj:min":"8:32","type":"disk"}]}]}`)}, nil
		}
		return executil.CmdResult{Stdout: []byte(r.lsblkDiskJSON)}, nil
	case "findmnt":
		if strings.Contains(joined, "--list") {
			return executil.CmdResult{Stdout: []byte(fmt.Sprintf(`{"filesystems":[{"target":%q,"source":"/dev/sdc1","maj:min":"8:33","fstype":"ext4","options":"rw"}]}`, r.mountTarget))}, nil
		}
		return executil.CmdResult{Stdout: []byte(fmt.Sprintf(`{"filesystems":[{"target":%q,"source":"/dev/sdc1","maj:min":"8:33","fstype":"ext4","options":"rw"}]}`, r.mountTarget))}, nil
	case "blkid":
		if strings.Contains(joined, "-p") {
			dev := args[len(args)-1]
			if dev == "/dev/nvme0n1p2" {
				return executil.CmdResult{Stdout: []byte("ext4\n")}, nil
			}
			return executil.CmdResult{Stdout: []byte("vfat\n")}, nil
		}
		return executil.CmdResult{Stdout: []byte("/dev/nvme0n1p1: TYPE=\"vfat\"\n/dev/nvme0n1p2: TYPE=\"ext4\"\n")}, nil
	case "swapon":
		return executil.CmdResult{}, nil
	case "sfdisk":
		if strings.Contains(joined, "--json") {
			return executil.CmdResult{Stdout: []byte(`{"partitiontable":{"label":"gpt","device":"/dev/nvme0n1"}}`)}, nil
		}
		return executil.CmdResult{Stdout: []byte("label: gpt\ndevice: /dev/nvme0n1\n")}, nil
	case "sgdisk":
		for _, a := range args {
			if strings.HasPrefix(a, "--backup=") {
				dst := strings.TrimPrefix(a, "--backup=")
				if err := os.WriteFile(dst, []byte("MOCK_GPT_BACKUP_BINARY\n"), 0o600); err != nil {
					return executil.CmdResult{ExitCode: 1}, err
				}
				return executil.CmdResult{}, nil
			}
		}
		return executil.CmdResult{Stdout: []byte("Disk /dev/nvme0n1: 1000215216 sectors\n")}, nil
	case "partclone.chkimg":
		if r.failChkimg {
			return executil.CmdResult{ExitCode: 1}, errors.New("partclone.chkimg failed")
		}
		var src string
		for i := 0; i < len(args); i++ {
			if args[i] == "-s" && i+1 < len(args) {
				src = args[i+1]
			}
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return executil.CmdResult{ExitCode: 1}, err
		}
		if !strings.HasPrefix(string(data), mockPartcloneMagic) {
			return executil.CmdResult{ExitCode: 1}, errors.New("bad partclone magic")
		}
		return executil.CmdResult{}, nil
	default:
		return executil.CmdResult{}, fmt.Errorf("unexpected Run %s %v", name, args)
	}
}

func (r *testCaptureRunner) RunWithStdin(ctx context.Context, _ io.Reader, name string, args ...string) (executil.CmdResult, error) {
	return r.Run(ctx, name, args...)
}

func (r *testCaptureRunner) RunToWriter(ctx context.Context, stdout io.Writer, name string, args ...string) ([]byte, error) {
	return r.osRunner.RunToWriter(ctx, stdout, name, args...)
}

func (r *testCaptureRunner) RunPipelineToWriter(ctx context.Context, stdout io.Writer, first, second executil.CommandSpec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch first.Name {
	case "partclone.ext4":
		r.partcloneArgs = append([]string{}, first.Args...)
		if r.cancelOnRoot != nil {
			r.cancelOnRoot()
			return context.Canceled
		}
		if r.failPartclone {
			return errors.New("partclone.ext4 simulated dirty filesystem failure")
		}
		for i := 0; i < len(first.Args); i++ {
			if first.Args[i] == "-L" && i+1 < len(first.Args) {
				_ = os.WriteFile(first.Args[i+1], []byte("Partclone ok\n"), 0o600)
			}
		}
		cmd := exec.CommandContext(ctx, second.Name, second.Args...)
		cmd.Stdin = bytes.NewReader([]byte(mockPartcloneMagic + "ext4-blocks"))
		cmd.Stdout = stdout
		return cmd.Run()
	case "dd":
		cmd := exec.CommandContext(ctx, second.Name, second.Args...)
		cmd.Stdin = bytes.NewReader(bytes.Repeat([]byte("E"), int(r.efiSizeBytes)))
		cmd.Stdout = stdout
		return cmd.Run()
	case "zstd":
		var dec bytes.Buffer
		if _, err := r.osRunner.RunToWriter(ctx, &dec, first.Name, first.Args...); err != nil {
			return err
		}
		if r.failChkimg {
			return errors.New("partclone.chkimg simulated failure")
		}
		if !strings.HasPrefix(dec.String(), mockPartcloneMagic) {
			return errors.New("partclone.chkimg invalid header")
		}
		return nil
	default:
		return fmt.Errorf("unexpected pipeline %s | %s", first.Name, second.Name)
	}
}

func (r *testCaptureRunner) RunPipeline(ctx context.Context, first, second executil.CommandSpec) (executil.CmdResult, error) {
	var out bytes.Buffer
	err := r.RunPipelineToWriter(ctx, &out, first, second)
	return executil.CmdResult{Stdout: out.Bytes()}, err
}

type failingRenamer struct {
	err error
}

func (f failingRenamer) RenameNoReplace(_, _ string) error {
	return f.err
}

func baseCaptureOptions(outDir string, runner executil.Runner, sys preflight.System) Options {
	sha256Rev := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	bi := buildinfo.Resolve(sha256Rev, "false", "release", "go1.26.1", "linux", "amd64", nil)
	return Options{
		DiskPath:           "/dev/disk/by-id/nvme-EXAMPLE_0001",
		RootPartPath:       "/dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222",
		EFIPartPath:        "/dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111",
		PersistentPartPath: "/dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333",
		OutputDir:          outDir,
		Stage:              "stage0",
		HostLabel:          "host01",
		InstallerID:        "debian-13.0.0-amd64-netinst.iso",
		DeploymentCommit:   "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
		ZstdLevel:          3,
		ChkimgMode:         "stream",
		Runner:             runner,
		System:             sys,
		BuildInfo:          &bi,
		Now:                func() time.Time { return time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC) },
	}
}

func TestCaptureDryRunWritesNothing(t *testing.T) {
	outDir := t.TempDir()
	var buf bytes.Buffer
	opts := baseCaptureOptions(outDir, newTestCaptureRunner(outDir), newTestCaptureSystem(outDir))
	opts.DryRun = true
	opts.Progress = &buf

	res, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if !res.DryRun || len(res.PlannedActions) == 0 {
		t.Fatalf("unexpected dry-run result: %+v", res)
	}
	if !strings.Contains(buf.String(), "[PROTECTED: NOT IMAGED]") {
		t.Fatalf("expected protected persistent partition notice in dry-run output: %s", buf.String())
	}
	entries, err := os.ReadDir(outDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("dry-run must not create files in output dir; found %d entries", len(entries))
	}
}

func TestCaptureFullSuccessWithExternalMetadataAndPermissions(t *testing.T) {
	outDir := t.TempDir()
	extDir := t.TempDir()
	pkgPath := filepath.Join(extDir, "packages.tsv")
	invPath := filepath.Join(extDir, "inventory.json")
	_ = os.WriteFile(pkgPath, []byte("package\tversion\nbash\t5.2\n"), 0o600)
	_ = os.WriteFile(invPath, []byte(`{"hostname":"host01"}`+"\n"), 0o600)

	runner := newTestCaptureRunner(outDir)
	opts := baseCaptureOptions(outDir, runner, newTestCaptureSystem(outDir))
	opts.PackageManifest = pkgPath
	opts.InventoryMetadata = invPath

	res, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("capture failed: %v", err)
	}
	if res.ArtifactName != "host01-stage0-20261227T120000Z" {
		t.Fatalf("unexpected artifact name: %q", res.ArtifactName)
	}

	// Verify 0700 directory and 0600 file permissions.
	dirInfo, err := os.Stat(res.FinalDir)
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 artifact dir, got %v err=%v", dirInfo.Mode().Perm(), err)
	}
	fileInfo, err := os.Stat(filepath.Join(res.FinalDir, manifest.ManifestFilename))
	if err != nil || fileInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 manifest.json, got %v err=%v", fileInfo.Mode().Perm(), err)
	}

	// Verify partclone.ext4 never used -F or -I and never touched persistent partition.
	joinedArgs := strings.Join(runner.partcloneArgs, " ")
	for _, forbidden := range []string{"-F", "--force", "-I", "--ignore_fschk", "/dev/nvme0n1p3"} {
		if strings.Contains(joinedArgs, forbidden) {
			t.Fatalf("partclone.ext4 received forbidden arg %q: %s", forbidden, joinedArgs)
		}
	}

	// Ensure no leftover staging directories remain.
	entries, _ := os.ReadDir(outDir)
	if len(entries) != 1 || entries[0].Name() != res.ArtifactName {
		t.Fatalf("unexpected entries in output dir: %v", entries)
	}
}

func TestCaptureFailureCancellationAndPublicationSafeguards(t *testing.T) {
	t.Run("partclone failure cleans up staging", func(t *testing.T) {
		outDir := t.TempDir()
		runner := newTestCaptureRunner(outDir)
		runner.failPartclone = true
		opts := baseCaptureOptions(outDir, runner, newTestCaptureSystem(outDir))
		if _, err := Run(context.Background(), opts); err == nil {
			t.Fatal("expected partclone failure")
		}
		entries, _ := os.ReadDir(outDir)
		if len(entries) != 0 {
			t.Fatalf("staging directory leaked on partclone failure: %v", entries)
		}
	})

	t.Run("cancellation cleans up staging", func(t *testing.T) {
		outDir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		runner := newTestCaptureRunner(outDir)
		runner.cancelOnRoot = cancel
		opts := baseCaptureOptions(outDir, runner, newTestCaptureSystem(outDir))
		if _, err := Run(ctx, opts); err == nil {
			t.Fatal("expected cancellation error")
		}
		entries, _ := os.ReadDir(outDir)
		if len(entries) != 0 {
			t.Fatalf("staging directory leaked on cancellation: %v", entries)
		}
	})

	t.Run("post-capture verification failure cleans up staging", func(t *testing.T) {
		outDir := t.TempDir()
		runner := newTestCaptureRunner(outDir)
		runner.failChkimg = true
		opts := baseCaptureOptions(outDir, runner, newTestCaptureSystem(outDir))
		if _, err := Run(context.Background(), opts); err == nil || !strings.Contains(err.Error(), "post-capture verification failed") {
			t.Fatalf("expected post-capture verification failure, got %v", err)
		}
		entries, _ := os.ReadDir(outDir)
		if len(entries) != 0 {
			t.Fatalf("staging directory leaked on verify failure: %v", entries)
		}
	})

	t.Run("publication collision preserves existing artifact and cleans up staging", func(t *testing.T) {
		outDir := t.TempDir()
		opts := baseCaptureOptions(outDir, newTestCaptureRunner(outDir), newTestCaptureSystem(outDir))
		opts.Renamer = failingRenamer{err: fmt.Errorf("%w: %s", publish.ErrAlreadyExists, filepath.Join(outDir, "host01-stage0-20261227T120000Z"))}
		if _, err := Run(context.Background(), opts); err == nil || !errors.Is(err, publish.ErrAlreadyExists) {
			t.Fatalf("expected ErrAlreadyExists, got %v", err)
		}
		entries, _ := os.ReadDir(outDir)
		if len(entries) != 0 {
			t.Fatalf("staging directory leaked on publication collision: %v", entries)
		}
	})

	t.Run("unsupported no-replace rename fails closed without fallback", func(t *testing.T) {
		outDir := t.TempDir()
		opts := baseCaptureOptions(outDir, newTestCaptureRunner(outDir), newTestCaptureSystem(outDir))
		opts.Renamer = failingRenamer{err: publish.ErrNoReplaceUnsupported}
		if _, err := Run(context.Background(), opts); err == nil || !errors.Is(err, publish.ErrNoReplaceUnsupported) {
			t.Fatalf("expected ErrNoReplaceUnsupported, got %v", err)
		}
		entries, _ := os.ReadDir(outDir)
		if len(entries) != 0 {
			t.Fatalf("staging directory leaked when no-replace unsupported: %v", entries)
		}
	})
}
