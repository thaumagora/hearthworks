package preflight

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hearthworks/baremetal/imaging/internal/executil"
	"hearthworks/baremetal/imaging/internal/manifest"
)

type fakeSystem struct {
	blocks    map[string]BlockDeviceStat
	writable  map[string]error
	fsStats   map[string]FSStats
	holders   map[string][]string
	holderErr map[string]error
	mdstat    []byte
	mdstatEx  bool
	mdstatErr error
	zfsLoaded bool
	osPretty  string
}

func newHealthyFakeSystem(outDir string) *fakeSystem {
	return &fakeSystem{
		blocks: map[string]BlockDeviceStat{
			"/dev/disk/by-id/nvme-EXAMPLE_0001":                          {ResolvedPath: "/dev/nvme0n1", Major: 259, Minor: 0, IsBlock: true},
			"/dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111": {ResolvedPath: "/dev/nvme0n1p1", Major: 259, Minor: 1, IsBlock: true},
			"/dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222": {ResolvedPath: "/dev/nvme0n1p2", Major: 259, Minor: 2, IsBlock: true},
			"/dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333": {ResolvedPath: "/dev/nvme0n1p3", Major: 259, Minor: 3, IsBlock: true},
			"/dev/disk/by-partuuid/44444444-4444-4444-8444-444444444444": {ResolvedPath: "/dev/sdb1", Major: 8, Minor: 17, IsBlock: true},
			"/dev/nvme0n1":    {ResolvedPath: "/dev/nvme0n1", Major: 259, Minor: 0, IsBlock: true},
			"/dev/nvme0n1p1":  {ResolvedPath: "/dev/nvme0n1p1", Major: 259, Minor: 1, IsBlock: true},
			"/dev/nvme0n1p2":  {ResolvedPath: "/dev/nvme0n1p2", Major: 259, Minor: 2, IsBlock: true},
			"/dev/nvme0n1p3":  {ResolvedPath: "/dev/nvme0n1p3", Major: 259, Minor: 3, IsBlock: true},
			"/dev/sdc1":       {ResolvedPath: "/dev/sdc1", Major: 8, Minor: 33, IsBlock: true},
			"/dev/alias-root": {ResolvedPath: "/dev/nvme0n1p2", Major: 259, Minor: 2, IsBlock: true},
		},
		writable: map[string]error{},
		fsStats: map[string]FSStats{
			outDir: {AvailableBytes: 200 * 1024 * 1024 * 1024, FSTypeMagic: 0xef53},
		},
		holders: map[string][]string{
			"nvme0n1":   {},
			"nvme0n1p1": {},
			"nvme0n1p2": {},
			"nvme0n1p3": {},
		},
		holderErr: map[string]error{},
		osPretty:  "SystemRescue 11.02",
	}
}

func (f *fakeSystem) ResolveBlockDevice(p string) (BlockDeviceStat, error) {
	st, ok := f.blocks[p]
	if !ok {
		return BlockDeviceStat{}, fmt.Errorf("not found: %s", p)
	}
	return st, nil
}
func (f *fakeSystem) ResolveCanonicalPath(p string) (string, error) {
	return filepath.Clean(p), nil
}
func (f *fakeSystem) StatDir(p string) (os.FileInfo, error) {
	return os.Stat(p)
}
func (f *fakeSystem) CheckWritable(p string) error {
	return f.writable[p]
}
func (f *fakeSystem) StatFS(p string) (FSStats, error) {
	if st, ok := f.fsStats[p]; ok {
		return st, nil
	}
	return FSStats{AvailableBytes: 200 * 1024 * 1024 * 1024, FSTypeMagic: 0xef53}, nil
}
func (f *fakeSystem) ReadBlockHolders(kname string) ([]string, error) {
	if err, ok := f.holderErr[kname]; ok {
		return nil, err
	}
	return f.holders[kname], nil
}
func (f *fakeSystem) ReadMDStat() ([]byte, bool, error) {
	return f.mdstat, f.mdstatEx, f.mdstatErr
}
func (f *fakeSystem) IsZFSModuleLoaded() bool {
	return f.zfsLoaded
}
func (f *fakeSystem) ReadOSReleasePrettyName() string {
	return f.osPretty
}

type fakeRunner struct {
	missingCmd     map[string]bool
	lsblkDiskJSON  string
	lsblkInvJSON   string
	findmntAllJSON string
	findmntTarget  map[string]string
	blkidTypes     map[string]string
	blkidErr       error
	swaponOut      string
	swaponErr      error
	hasZpool       bool
	zpoolOut       string
	zpoolErr       error
}

func newHealthyFakeRunner(mountTarget string) *fakeRunner {
	return &fakeRunner{
		missingCmd: map[string]bool{},
		lsblkDiskJSON: `{
  "blockdevices": [{
    "name": "/dev/nvme0n1",
    "path": "/dev/nvme0n1",
    "kname": "nvme0n1",
    "maj:min": "259:0",
    "type": "disk",
    "size": 512110190592,
    "log-sec": 512,
    "phy-sec": 4096,
    "model": "EXAMPLE SSD",
    "serial": "EX0001",
    "wwn": "eui.0001",
    "pttype": "gpt",
    "ptuuid": "00000000-0000-4000-8000-000000000000",
    "children": [
      {
        "path": "/dev/nvme0n1p1", "kname": "nvme0n1p1", "pkname": "nvme0n1", "maj:min": "259:1",
        "type": "part", "size": 1073741824, "start": 2048, "log-sec": 512,
        "fstype": "vfat", "parttype": "` + manifest.EFIPartTypeGUID + `",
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
}`,
		lsblkInvJSON:   `{"blockdevices":[{"path":"/dev/sdc1","kname":"sdc1","maj:min":"8:33","type":"part","children":[{"path":"/dev/sdc","kname":"sdc","maj:min":"8:32","type":"disk"}]}]}`,
		findmntAllJSON: fmt.Sprintf(`{"filesystems":[{"target":%q,"source":"/dev/sdc1","maj:min":"8:33","fstype":"ext4","options":"rw,relatime"}]}`, mountTarget),
		findmntTarget: map[string]string{
			mountTarget: fmt.Sprintf(`{"filesystems":[{"target":%q,"source":"/dev/sdc1","maj:min":"8:33","fstype":"ext4","options":"rw,relatime"}]}`, mountTarget),
		},
		blkidTypes: map[string]string{
			"/dev/nvme0n1p2": "ext4\n",
			"/dev/nvme0n1p1": "vfat\n",
		},
	}
}

func (r *fakeRunner) LookPath(file string) (string, error) {
	if file == "zpool" {
		if r.hasZpool {
			return "/usr/sbin/zpool", nil
		}
		return "", errors.New("zpool not found")
	}
	if r.missingCmd[file] {
		return "", fmt.Errorf("missing %s", file)
	}
	return "/usr/bin/" + file, nil
}

func (r *fakeRunner) Run(_ context.Context, name string, args ...string) (executil.CmdResult, error) {
	joined := strings.Join(args, " ")
	switch name {
	case "lsblk":
		if strings.Contains(joined, "--inverse") {
			return executil.CmdResult{Stdout: []byte(r.lsblkInvJSON)}, nil
		}
		return executil.CmdResult{Stdout: []byte(r.lsblkDiskJSON)}, nil
	case "findmnt":
		if strings.Contains(joined, "--list") {
			return executil.CmdResult{Stdout: []byte(r.findmntAllJSON)}, nil
		}
		for i := 0; i < len(args); i++ {
			if args[i] == "--target" && i+1 < len(args) {
				if out, ok := r.findmntTarget[args[i+1]]; ok {
					return executil.CmdResult{Stdout: []byte(out)}, nil
				}
			}
		}
		return executil.CmdResult{ExitCode: 1}, errors.New("no mount")
	case "blkid":
		if r.blkidErr != nil {
			return executil.CmdResult{ExitCode: 2}, r.blkidErr
		}
		dev := args[len(args)-1]
		return executil.CmdResult{Stdout: []byte(r.blkidTypes[dev])}, nil
	case "swapon":
		if r.swaponErr != nil {
			return executil.CmdResult{ExitCode: 1}, r.swaponErr
		}
		return executil.CmdResult{Stdout: []byte(r.swaponOut)}, nil
	case "zpool":
		if r.zpoolErr != nil {
			return executil.CmdResult{Stdout: []byte(r.zpoolOut), ExitCode: 1}, r.zpoolErr
		}
		return executil.CmdResult{Stdout: []byte(r.zpoolOut)}, nil
	default:
		return executil.CmdResult{}, fmt.Errorf("unexpected command %s %v", name, args)
	}
}

func (r *fakeRunner) RunWithStdin(ctx context.Context, _ io.Reader, name string, args ...string) (executil.CmdResult, error) {
	return r.Run(ctx, name, args...)
}
func (r *fakeRunner) RunToWriter(_ context.Context, _ io.Writer, _ string, _ ...string) ([]byte, error) {
	return nil, errors.New("not implemented")
}
func (r *fakeRunner) RunPipelineToWriter(_ context.Context, _ io.Writer, _, _ executil.CommandSpec) error {
	return errors.New("not implemented")
}
func (r *fakeRunner) RunPipeline(_ context.Context, _, _ executil.CommandSpec) (executil.CmdResult, error) {
	return executil.CmdResult{}, errors.New("not implemented")
}

func baseConfig(outDir string, runner executil.Runner, sys System) Config {
	return Config{
		DiskPath:           "/dev/disk/by-id/nvme-EXAMPLE_0001",
		RootPartPath:       "/dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222",
		EFIPartPath:        "/dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111",
		PersistentPartPath: "/dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333",
		OutputDir:          outDir,
		ArtifactName:       "host01-stage0-20261227T120000Z",
		ChkimgMode:         "stream",
		Runner:             runner,
		System:             sys,
	}
}

func TestPreflightHappyPathAndOutputMountSubdir(t *testing.T) {
	mountRoot := t.TempDir()
	subDir := filepath.Join(mountRoot, "images")
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}

	sys := newHealthyFakeSystem(mountRoot)
	runner := newHealthyFakeRunner(mountRoot)
	runner.findmntTarget[subDir] = runner.findmntTarget[mountRoot]

	// Direct mountpoint works without --output-mount.
	res, err := Run(context.Background(), baseConfig(mountRoot, runner, sys))
	if err != nil {
		t.Fatalf("expected direct mountpoint preflight to pass, got %v", err)
	}
	if !res.Destination.BlockAncestryInspectable || res.Source.ProtectedPersistentPartition.Imaged {
		t.Fatalf("unexpected preflight result: %+v", res)
	}

	// Subdirectory without --output-mount must be rejected.
	if _, err := Run(context.Background(), baseConfig(subDir, runner, sys)); err == nil || !strings.Contains(err.Error(), "not an active mountpoint") {
		t.Fatalf("expected non-mountpoint subdir refusal, got %v", err)
	}

	// Subdirectory WITH matching --output-mount passes.
	cfg := baseConfig(subDir, runner, sys)
	cfg.OutputMount = mountRoot
	if _, err := Run(context.Background(), cfg); err != nil {
		t.Fatalf("expected subdir with --output-mount to pass, got %v", err)
	}
}

func TestPreflightNormalizesDevPrefixedKNameFromLSBLKPaths(t *testing.T) {
	outDir := t.TempDir()
	sys := newHealthyFakeSystem(outDir)
	runner := newHealthyFakeRunner(outDir)
	// Real util-linux `lsblk --paths` emits /dev/-prefixed kname and pkname, plus [null] mountpoints.
	runner.lsblkDiskJSON = `{
  "blockdevices": [{
    "name": "/dev/nvme0n1",
    "path": "/dev/nvme0n1",
    "kname": "/dev/nvme0n1",
    "pkname": null,
    "maj:min": "259:0",
    "type": "disk",
    "size": 512110190592,
    "log-sec": 512,
    "phy-sec": 4096,
    "pttype": "gpt",
    "mountpoints": [null],
    "children": [
      {
        "path": "/dev/nvme0n1p1", "kname": "/dev/nvme0n1p1", "pkname": "/dev/nvme0n1", "maj:min": "259:1",
        "type": "part", "size": 1073741824, "start": 2048, "log-sec": 512,
        "fstype": "vfat", "parttype": "` + manifest.EFIPartTypeGUID + `",
        "partuuid": "11111111-1111-4111-8111-111111111111", "mountpoints": [null]
      },
      {
        "path": "/dev/nvme0n1p2", "kname": "/dev/nvme0n1p2", "pkname": "/dev/nvme0n1", "maj:min": "259:2",
        "type": "part", "size": 68719476736, "start": 2099200, "log-sec": 512,
        "fstype": "ext4", "parttype": "0fc63daf-8483-4772-8e79-3d69d8477de4",
        "partuuid": "22222222-2222-4222-8222-222222222222", "mountpoints": [null]
      },
      {
        "path": "/dev/nvme0n1p3", "kname": "/dev/nvme0n1p3", "pkname": "/dev/nvme0n1", "maj:min": "259:3",
        "type": "part", "size": 442316972032, "start": 136316928, "log-sec": 512,
        "fstype": null, "parttype": "6a898cc3-1dd2-11b2-99a6-080020736631",
        "partuuid": "33333333-3333-4333-8333-333333333333", "mountpoints": [null]
      }
    ]
  }]
}`
	// Ensure ReadBlockHolders receives bare kernel names ("nvme0n1", not "/dev/nvme0n1").
	sys.holderErr["/dev/nvme0n1"] = errors.New("bug: /dev/ prefix was not stripped")
	sys.holderErr["/dev/nvme0n1p1"] = errors.New("bug: /dev/ prefix was not stripped")
	sys.holderErr["/dev/nvme0n1p2"] = errors.New("bug: /dev/ prefix was not stripped")
	sys.holderErr["/dev/nvme0n1p3"] = errors.New("bug: /dev/ prefix was not stripped")

	res, err := Run(context.Background(), baseConfig(outDir, runner, sys))
	if err != nil {
		t.Fatalf("expected preflight with /dev/-prefixed lsblk --paths kname to pass, got %v", err)
	}
	if res.Source.Disk.KName != "nvme0n1" || res.Source.RootPartition.KName != "nvme0n1p2" || res.Source.RootPartition.ParentKName != "nvme0n1" {
		t.Fatalf("expected normalized bare kname/pkname, got disk=%q root=%q parent=%q",
			res.Source.Disk.KName, res.Source.RootPartition.KName, res.Source.RootPartition.ParentKName)
	}
}

func TestPreflightSourceInactivityAndRoleChecks(t *testing.T) {
	t.Run("rejects transient device name", func(t *testing.T) {
		outDir := t.TempDir()
		cfg := baseConfig(outDir, newHealthyFakeRunner(outDir), newHealthyFakeSystem(outDir))
		cfg.DiskPath = "/dev/nvme0n1"
		if _, err := Run(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "stable /dev/disk/by-*") {
			t.Fatalf("expected stable path error, got %v", err)
		}
	})

	t.Run("rejects active mount via device alias", func(t *testing.T) {
		outDir := t.TempDir()
		sys := newHealthyFakeSystem(outDir)
		runner := newHealthyFakeRunner(outDir)
		runner.findmntAllJSON = `{"filesystems":[{"target":"/mnt/x","source":"/dev/alias-root","maj:min":"0:0","fstype":"ext4","options":"rw"}]}`
		if _, err := Run(context.Background(), baseConfig(outDir, runner, sys)); err == nil || !strings.Contains(err.Error(), "actively mounted") {
			t.Fatalf("expected alias mount refusal, got %v", err)
		}
	})

	t.Run("rejects active sysfs holder and unreadable holders dir", func(t *testing.T) {
		outDir := t.TempDir()
		sys := newHealthyFakeSystem(outDir)
		sys.holders["nvme0n1p2"] = []string{"dm-0"}
		if _, err := Run(context.Background(), baseConfig(outDir, newHealthyFakeRunner(outDir), sys)); err == nil || !strings.Contains(err.Error(), "active kernel holders") {
			t.Fatalf("expected holder refusal, got %v", err)
		}

		sys2 := newHealthyFakeSystem(outDir)
		sys2.holderErr["nvme0n1p2"] = errors.New("permission denied")
		if _, err := Run(context.Background(), baseConfig(outDir, newHealthyFakeRunner(outDir), sys2)); err == nil || !strings.Contains(err.Error(), "indeterminate holder state") {
			t.Fatalf("expected indeterminate holder error, got %v", err)
		}
	})

	t.Run("rejects active MD RAID member", func(t *testing.T) {
		outDir := t.TempDir()
		sys := newHealthyFakeSystem(outDir)
		sys.mdstatEx = true
		sys.mdstat = []byte("Personalities : [raid1]\nmd0 : active raid1 nvme0n1p3[0] sdb1[1]\n")
		if _, err := Run(context.Background(), baseConfig(outDir, newHealthyFakeRunner(outDir), sys)); err == nil || !strings.Contains(err.Error(), "MD RAID") {
			t.Fatalf("expected MD RAID refusal, got %v", err)
		}
	})

	t.Run("rejects active ZFS pool and indeterminate ZFS module state", func(t *testing.T) {
		outDir := t.TempDir()
		sys := newHealthyFakeSystem(outDir)
		runner := newHealthyFakeRunner(outDir)
		runner.hasZpool = true
		runner.zpoolOut = "  pool: tank\n state: ONLINE\nconfig:\n\tNAME\n\t/dev/nvme0n1p3  ONLINE\n"
		if _, err := Run(context.Background(), baseConfig(outDir, runner, sys)); err == nil || !strings.Contains(err.Error(), "ZFS pool") {
			t.Fatalf("expected ZFS pool refusal, got %v", err)
		}

		sys2 := newHealthyFakeSystem(outDir)
		sys2.zfsLoaded = true
		runner2 := newHealthyFakeRunner(outDir)
		runner2.hasZpool = false
		if _, err := Run(context.Background(), baseConfig(outDir, runner2, sys2)); err == nil || !strings.Contains(err.Error(), "zpool utility is unavailable") {
			t.Fatalf("expected indeterminate ZFS refusal, got %v", err)
		}
	})

	t.Run("rejects blkid failure or mismatch", func(t *testing.T) {
		outDir := t.TempDir()
		runner := newHealthyFakeRunner(outDir)
		runner.blkidTypes["/dev/nvme0n1p2"] = "xfs\n"
		if _, err := Run(context.Background(), baseConfig(outDir, runner, newHealthyFakeSystem(outDir))); err == nil || !strings.Contains(err.Error(), "signature mismatch") {
			t.Fatalf("expected blkid mismatch error, got %v", err)
		}
	})
}

func TestPreflightDestinationSafetyAndCapacity(t *testing.T) {
	t.Run("rejects RAM-backed tmpfs and overlay destinations", func(t *testing.T) {
		outDir := t.TempDir()
		runner := newHealthyFakeRunner(outDir)
		runner.findmntTarget[outDir] = fmt.Sprintf(`{"filesystems":[{"target":%q,"source":"tmpfs","maj:min":"0:30","fstype":"tmpfs","options":"rw"}]}`, outDir)
		if _, err := Run(context.Background(), baseConfig(outDir, runner, newHealthyFakeSystem(outDir))); err == nil || !strings.Contains(err.Error(), "RAM-backed") {
			t.Fatalf("expected tmpfs refusal, got %v", err)
		}

		sys := newHealthyFakeSystem(outDir)
		sys.fsStats[outDir] = FSStats{AvailableBytes: 200 * 1024 * 1024 * 1024, FSTypeMagic: overlayfsMagic}
		if _, err := Run(context.Background(), baseConfig(outDir, newHealthyFakeRunner(outDir), sys)); err == nil || !strings.Contains(err.Error(), "overlayfs") {
			t.Fatalf("expected overlayfs magic refusal, got %v", err)
		}
	})

	t.Run("rejects block destination backed by source disk", func(t *testing.T) {
		outDir := t.TempDir()
		runner := newHealthyFakeRunner(outDir)
		runner.lsblkInvJSON = `{"blockdevices":[{"path":"/dev/mapper/vg-bak","kname":"dm-0","maj:min":"253:0","type":"lvm","children":[{"path":"/dev/nvme0n1p3","kname":"nvme0n1p3","maj:min":"259:3","type":"part","children":[{"path":"/dev/nvme0n1","kname":"nvme0n1","maj:min":"259:0","type":"disk"}]}]}]}`
		if _, err := Run(context.Background(), baseConfig(outDir, runner, newHealthyFakeSystem(outDir))); err == nil || !strings.Contains(err.Error(), "backed by source disk") {
			t.Fatalf("expected same-disk destination refusal, got %v", err)
		}
	})

	t.Run("allows network mount with BlockAncestryInspectable=false", func(t *testing.T) {
		outDir := t.TempDir()
		runner := newHealthyFakeRunner(outDir)
		runner.findmntTarget[outDir] = fmt.Sprintf(`{"filesystems":[{"target":%q,"source":"192.0.2.20:/exports/recovery","maj:min":"0:45","fstype":"nfs4","options":"rw"}]}`, outDir)
		res, err := Run(context.Background(), baseConfig(outDir, runner, newHealthyFakeSystem(outDir)))
		if err != nil {
			t.Fatalf("expected nfs4 mount to pass, got %v", err)
		}
		if res.Destination.BlockAncestryInspectable {
			t.Fatalf("expected BlockAncestryInspectable=false for nfs4")
		}
	})

	t.Run("rejects insufficient conservative capacity in stream and temp-file modes", func(t *testing.T) {
		outDir := t.TempDir()
		sys := newHealthyFakeSystem(outDir)
		// Root is ~64 GiB, EFI is 1 GiB; 20 GiB free must be rejected.
		sys.fsStats[outDir] = FSStats{AvailableBytes: 20 * 1024 * 1024 * 1024, FSTypeMagic: 0xef53}
		if _, err := Run(context.Background(), baseConfig(outDir, newHealthyFakeRunner(outDir), sys)); err == nil || !strings.Contains(err.Error(), "insufficient destination space") {
			t.Fatalf("expected insufficient capacity refusal, got %v", err)
		}

		// 80 GiB is enough for stream mode (~65.1 GiB), but NOT enough for temp-file mode (~129.1 GiB).
		sys.fsStats[outDir] = FSStats{AvailableBytes: 80 * 1024 * 1024 * 1024, FSTypeMagic: 0xef53}
		cfg := baseConfig(outDir, newHealthyFakeRunner(outDir), sys)
		cfg.ChkimgMode = "temp-file"
		if _, err := Run(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "insufficient destination space") {
			t.Fatalf("expected temp-file insufficient capacity refusal, got %v", err)
		}
	})
}
