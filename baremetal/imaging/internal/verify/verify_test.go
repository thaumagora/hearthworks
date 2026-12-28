package verify

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"hearthworks/baremetal/imaging/internal/buildinfo"
	"hearthworks/baremetal/imaging/internal/executil"
	"hearthworks/baremetal/imaging/internal/manifest"
	"hearthworks/baremetal/imaging/internal/publish"
)

const mockPartcloneMagic = "PARTCLONE_MOCK_MAGIC_V2\n"

// stubVerifyRunner runs real zstd while stubbing partclone.chkimg so tests verify
// real Zstandard streams, real SHA-256 hashes, and exact Partclone error propagation.
type stubVerifyRunner struct {
	osRunner       *executil.OSRunner
	failChkimg     bool
	missingCmd     string
	chkimgSawStdin bool
	chkimgSawFile  bool
}

func newStubVerifyRunner() *stubVerifyRunner {
	return &stubVerifyRunner{osRunner: executil.NewOSRunner()}
}

func (r *stubVerifyRunner) LookPath(file string) (string, error) {
	if file == r.missingCmd {
		return "", fmt.Errorf("not found: %s", file)
	}
	if file == "partclone.chkimg" {
		return "/usr/sbin/partclone.chkimg", nil
	}
	return r.osRunner.LookPath(file)
}

func (r *stubVerifyRunner) Run(ctx context.Context, name string, args ...string) (executil.CmdResult, error) {
	if name == "partclone.chkimg" {
		return r.runChkimg(args, nil)
	}
	return r.osRunner.Run(ctx, name, args...)
}

func (r *stubVerifyRunner) RunWithStdin(ctx context.Context, stdin io.Reader, name string, args ...string) (executil.CmdResult, error) {
	if name == "partclone.chkimg" {
		return r.runChkimg(args, stdin)
	}
	return r.osRunner.RunWithStdin(ctx, stdin, name, args...)
}

func (r *stubVerifyRunner) RunToWriter(ctx context.Context, stdout io.Writer, name string, args ...string) ([]byte, error) {
	return r.osRunner.RunToWriter(ctx, stdout, name, args...)
}

func (r *stubVerifyRunner) RunPipelineToWriter(ctx context.Context, stdout io.Writer, first, second executil.CommandSpec) error {
	var buf bytes.Buffer
	if _, err := r.osRunner.RunToWriter(ctx, &buf, first.Name, first.Args...); err != nil {
		return err
	}
	if second.Name == "partclone.chkimg" {
		_, err := r.runChkimg(second.Args, &buf)
		return err
	}
	return r.osRunner.RunPipelineToWriter(ctx, stdout, first, second)
}

func (r *stubVerifyRunner) RunPipeline(ctx context.Context, first, second executil.CommandSpec) (executil.CmdResult, error) {
	var out bytes.Buffer
	err := r.RunPipelineToWriter(ctx, &out, first, second)
	return executil.CmdResult{Stdout: out.Bytes()}, err
}

func (r *stubVerifyRunner) runChkimg(args []string, stdin io.Reader) (executil.CmdResult, error) {
	if r.failChkimg {
		return executil.CmdResult{ExitCode: 1}, fmt.Errorf("partclone.chkimg simulated failure")
	}
	var src string
	for i := 0; i < len(args); i++ {
		if args[i] == "-s" && i+1 < len(args) {
			src = args[i+1]
		}
	}
	var payload []byte
	var err error
	if src == "-" {
		r.chkimgSawStdin = true
		payload, err = io.ReadAll(stdin)
	} else {
		r.chkimgSawFile = true
		payload, err = os.ReadFile(src)
	}
	if err != nil {
		return executil.CmdResult{ExitCode: 1}, err
	}
	if !strings.HasPrefix(string(payload), mockPartcloneMagic) {
		return executil.CmdResult{ExitCode: 1}, fmt.Errorf("invalid partclone header")
	}
	return executil.CmdResult{}, nil
}

func compressWithZstd(t *testing.T, raw []byte) []byte {
	t.Helper()
	cmd := exec.Command("zstd", "-c", "-q")
	cmd.Stdin = bytes.NewReader(raw)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("zstd compress failed: %v", err)
	}
	return out
}

func buildFixtureArtifact(t *testing.T, rootPayload, efiPayload []byte) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "host01-stage0-20261227T120000Z")
	if err := os.MkdirAll(filepath.Join(dir, "metadata"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "external"), 0o700); err != nil {
		t.Fatal(err)
	}

	rootZst := compressWithZstd(t, rootPayload)
	efiZst := compressWithZstd(t, efiPayload)
	gptBytes := []byte("MOCK_GPT_BACKUP_BINARY_DATA\n")

	mustWrite := func(rel string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, rel), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(manifest.RootImageFilename, rootZst)
	mustWrite(manifest.EFIImageFilename, efiZst)
	mustWrite(manifest.GPTBackupFilename, gptBytes)
	mustWrite("metadata/lsblk-disk.json", []byte(fmt.Sprintf(`{"blockdevices":[{"name":"/dev/nvme0n1","path":"/dev/nvme0n1","size":512110190592,"pttype":"gpt","children":[{"partuuid":"11111111-1111-4111-8111-111111111111","size":%d}]}]}`, len(efiPayload))))
	mustWrite("metadata/sfdisk-dump.txt", []byte("label: gpt\ndevice: /dev/nvme0n1\n"))
	mustWrite("metadata/sfdisk.json", []byte(`{"partitiontable":{"label":"gpt","device":"/dev/nvme0n1"}}`))
	mustWrite("metadata/sgdisk-print.txt", []byte("Disk /dev/nvme0n1: 1000215216 sectors\n"))
	mustWrite("external/packages.tsv", []byte("package\tarchitecture\tversion\tstatus\tsource\nbash\tamd64\t5.2\tinstall ok installed\t\n"))

	sha256Rev := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	m := &manifest.Manifest{
		SchemaVersion: manifest.CurrentSchemaVersion,
		CapturedAtUTC: "2026-12-27T12:00:00Z",
		Stage:         "stage0",
		ArtifactName:  "host01-stage0-20261227T120000Z",
		HostLabel:     "host01",
		Build:         buildinfo.Resolve(sha256Rev, "false", "release", "go1.26.1", "linux", "amd64", nil),
		Source: manifest.SourceInfo{
			Disk: manifest.DiskRecord{
				StablePath:              "/dev/disk/by-id/nvme-EXAMPLE_0001",
				ResolvedPath:            "/dev/nvme0n1",
				KName:                   "nvme0n1",
				Major:                   259,
				Minor:                   0,
				SizeBytes:               512110190592,
				LogicalSectorSizeBytes:  512,
				PhysicalSectorSizeBytes: 4096,
				PTType:                  "gpt",
			},
			RootPartition: manifest.PartitionRecord{
				StablePath:      "/dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222",
				ResolvedPath:    "/dev/nvme0n1p2",
				KName:           "nvme0n1p2",
				ParentKName:     "nvme0n1",
				Major:           259,
				Minor:           2,
				SizeBytes:       68719476736,
				StartSector:     2099200,
				SectorSizeBytes: 512,
				FSType:          "ext4",
				PartUUID:        "22222222-2222-4222-8222-222222222222",
			},
			EFIPartition: manifest.PartitionRecord{
				StablePath:      "/dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111",
				ResolvedPath:    "/dev/nvme0n1p1",
				KName:           "nvme0n1p1",
				ParentKName:     "nvme0n1",
				Major:           259,
				Minor:           1,
				SizeBytes:       uint64(len(efiPayload)),
				StartSector:     2048,
				SectorSizeBytes: 512,
				FSType:          "vfat",
				PartUUID:        "11111111-1111-4111-8111-111111111111",
				PartType:        manifest.EFIPartTypeGUID,
			},
			ProtectedPersistentPartition: manifest.ProtectedPartitionRecord{
				PartitionRecord: manifest.PartitionRecord{
					StablePath:      "/dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333",
					ResolvedPath:    "/dev/nvme0n1p3",
					KName:           "nvme0n1p3",
					ParentKName:     "nvme0n1",
					Major:           259,
					Minor:           3,
					SizeBytes:       442316972032,
					StartSector:     136316928,
					SectorSizeBytes: 512,
					PartUUID:        "33333333-3333-4333-8333-333333333333",
				},
				Imaged: false,
			},
		},
		Destination: manifest.DestinationRecord{
			MountTarget:              "/mnt/recovery",
			MountSource:              "/dev/sdc1",
			FSType:                   "ext4",
			BlockAncestryInspectable: true,
		},
		Artifacts: manifest.ArtifactsInfo{
			RootImage: manifest.RootImageRecord{
				Path:                manifest.RootImageFilename,
				Format:              "partclone.ext4+zstd",
				ZstdLevel:           3,
				CompressedSizeBytes: uint64(len(rootZst)),
			},
			EFIImage: manifest.EFIImageRecord{
				Path:                          manifest.EFIImageFilename,
				Format:                        "raw+zstd",
				ZstdLevel:                     3,
				CompressedSizeBytes:           uint64(len(efiZst)),
				ExpectedUncompressedSizeBytes: uint64(len(efiPayload)),
			},
			GPTBackup: manifest.GPTBackupRecord{
				Path:                 manifest.GPTBackupFilename,
				SizeBytes:            uint64(len(gptBytes)),
				DisasterRecoveryOnly: true,
			},
			MetadataFiles: MandatoryMetadataFiles(),
			ExternalFiles: manifest.ExternalFilesRecord{
				PackageManifest: "external/packages.tsv",
			},
		},
		ChecksumsFile: manifest.ChecksumsFilename,
	}

	mBytes, err := m.MarshalPretty()
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(manifest.ManifestFilename, mBytes)

	rehashFixture(t, dir, append(MandatoryArtifacts(), "external/packages.tsv"))
	return dir
}

func rehashFixture(t *testing.T, dir string, files []string) {
	t.Helper()
	sums, err := publish.GenerateSHA256SUMS(dir, files)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.ChecksumsFilename), sums, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyHappyPathStreamAndTempFile(t *testing.T) {
	efiData := bytes.Repeat([]byte("E"), 4096)
	dir := buildFixtureArtifact(t, []byte(mockPartcloneMagic+"ext4-data"), efiData)
	tmpDir := t.TempDir()

	runner := newStubVerifyRunner()
	var logBuf bytes.Buffer
	res, err := Verify(context.Background(), Options{
		ArtifactDir: dir,
		ChkimgMode:  ChkimgModeStream,
		TmpDir:      tmpDir,
		Runner:      runner,
		Progress:    &logBuf,
	})
	if err != nil {
		t.Fatalf("stream verify failed: %v", err)
	}
	if !runner.chkimgSawStdin || res.EFIDecompressedBytes != 4096 || res.CheckedFiles != 9 {
		t.Fatalf("unexpected verify result: %+v stdin=%t", res, runner.chkimgSawStdin)
	}
	if !strings.Contains(logBuf.String(), "does NOT prove authenticity or a successful restoration/boot") {
		t.Fatalf("expected verification limitation disclaimer in output: %s", logBuf.String())
	}

	runner2 := newStubVerifyRunner()
	res2, err := Verify(context.Background(), Options{
		ArtifactDir: dir,
		ChkimgMode:  ChkimgModeTempFile,
		TmpDir:      tmpDir,
		Runner:      runner2,
	})
	if err != nil {
		t.Fatalf("temp-file verify failed: %v", err)
	}
	if !runner2.chkimgSawFile || res2.EFIDecompressedBytes != 4096 {
		t.Fatalf("unexpected temp-file verify result: %+v file=%t", res2, runner2.chkimgSawFile)
	}
	entries, err := os.ReadDir(tmpDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected temp dir cleaned up, found %d entries", len(entries))
	}
}

func TestVerifyRejectsIntegrityAndContainmentViolations(t *testing.T) {
	efiData := bytes.Repeat([]byte("E"), 4096)
	validRoot := []byte(mockPartcloneMagic + "ext4-data")

	t.Run("missing mandatory file", func(t *testing.T) {
		dir := buildFixtureArtifact(t, validRoot, efiData)
		_ = os.Remove(filepath.Join(dir, manifest.GPTBackupFilename))
		_, err := Verify(context.Background(), Options{ArtifactDir: dir, Runner: newStubVerifyRunner()})
		if err == nil || !strings.Contains(err.Error(), "gpt-backup.bin") {
			t.Fatalf("expected missing gpt-backup.bin error, got %v", err)
		}
	})

	t.Run("unexpected stray file in artifact directory", func(t *testing.T) {
		dir := buildFixtureArtifact(t, validRoot, efiData)
		_ = os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("stray"), 0o600)
		_, err := Verify(context.Background(), Options{ArtifactDir: dir, Runner: newStubVerifyRunner()})
		if err == nil || !strings.Contains(err.Error(), "unexpected file") {
			t.Fatalf("expected unexpected file error, got %v", err)
		}
	})

	t.Run("symlinked file inside artifact directory", func(t *testing.T) {
		dir := buildFixtureArtifact(t, validRoot, efiData)
		outside := filepath.Join(t.TempDir(), "outside.bin")
		_ = os.WriteFile(outside, []byte("outside"), 0o600)
		_ = os.Remove(filepath.Join(dir, manifest.GPTBackupFilename))
		_ = os.Symlink(outside, filepath.Join(dir, manifest.GPTBackupFilename))
		_, err := Verify(context.Background(), Options{ArtifactDir: dir, Runner: newStubVerifyRunner()})
		if err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("expected symlink refusal, got %v", err)
		}
	})

	t.Run("SHA256SUMS missing entry", func(t *testing.T) {
		dir := buildFixtureArtifact(t, validRoot, efiData)
		data, _ := os.ReadFile(filepath.Join(dir, manifest.ChecksumsFilename))
		var kept []string
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if !strings.Contains(line, "gpt-backup.bin") {
				kept = append(kept, line)
			}
		}
		_ = os.WriteFile(filepath.Join(dir, manifest.ChecksumsFilename), []byte(strings.Join(kept, "\n")+"\n"), 0o600)
		_, err := Verify(context.Background(), Options{ArtifactDir: dir, Runner: newStubVerifyRunner()})
		if err == nil || !strings.Contains(err.Error(), "missing required entry") {
			t.Fatalf("expected missing SHA256SUMS entry error, got %v", err)
		}
	})

	t.Run("SHA256SUMS hash mismatch", func(t *testing.T) {
		dir := buildFixtureArtifact(t, validRoot, efiData)
		_ = os.WriteFile(filepath.Join(dir, "metadata/sfdisk-dump.txt"), []byte("tampered\n"), 0o600)
		_, err := Verify(context.Background(), Options{ArtifactDir: dir, Runner: newStubVerifyRunner()})
		if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
			t.Fatalf("expected SHA-256 mismatch error, got %v", err)
		}
	})

	t.Run("corrupt zstd stream even with updated manifest and SHA256SUMS", func(t *testing.T) {
		dir := buildFixtureArtifact(t, validRoot, efiData)
		corrupt := []byte("not-a-zstd-stream")
		_ = os.WriteFile(filepath.Join(dir, manifest.EFIImageFilename), corrupt, 0o600)
		updateManifestAndSums(t, dir, func(m *manifest.Manifest) {
			m.Artifacts.EFIImage.CompressedSizeBytes = uint64(len(corrupt))
		})
		_, err := Verify(context.Background(), Options{ArtifactDir: dir, Runner: newStubVerifyRunner()})
		if err == nil || !strings.Contains(err.Error(), "Zstandard integrity check failed") {
			t.Fatalf("expected zstd failure, got %v", err)
		}
	})

	t.Run("incorrect EFI uncompressed length", func(t *testing.T) {
		dir := buildFixtureArtifact(t, validRoot, efiData)
		shortEFI := compressWithZstd(t, []byte("short"))
		_ = os.WriteFile(filepath.Join(dir, manifest.EFIImageFilename), shortEFI, 0o600)
		updateManifestAndSums(t, dir, func(m *manifest.Manifest) {
			m.Artifacts.EFIImage.CompressedSizeBytes = uint64(len(shortEFI))
		})
		_, err := Verify(context.Background(), Options{ArtifactDir: dir, Runner: newStubVerifyRunner()})
		if err == nil || !strings.Contains(err.Error(), "EFI decompressed byte count") {
			t.Fatalf("expected EFI length mismatch error, got %v", err)
		}
	})

	t.Run("corrupt Partclone payload rejected by partclone.chkimg", func(t *testing.T) {
		dir := buildFixtureArtifact(t, []byte("BAD_HEADER_NO_MAGIC"), efiData)
		_, err := Verify(context.Background(), Options{ArtifactDir: dir, Runner: newStubVerifyRunner()})
		if err == nil || !strings.Contains(err.Error(), "Partclone stream verification failed") {
			t.Fatalf("expected Partclone verification error, got %v", err)
		}
	})

	t.Run("duplicate JSON key in manifest rejected", func(t *testing.T) {
		dir := buildFixtureArtifact(t, validRoot, efiData)
		raw, _ := os.ReadFile(filepath.Join(dir, manifest.ManifestFilename))
		dup := strings.Replace(string(raw), `"stage": "stage0",`, `"stage": "stage0", "stage": "stage1",`, 1)
		_ = os.WriteFile(filepath.Join(dir, manifest.ManifestFilename), []byte(dup), 0o600)
		rehashFixture(t, dir, append(MandatoryArtifacts(), "external/packages.tsv"))
		_, err := Verify(context.Background(), Options{ArtifactDir: dir, Runner: newStubVerifyRunner()})
		if err == nil || !strings.Contains(err.Error(), "duplicate JSON key") {
			t.Fatalf("expected duplicate JSON key error, got %v", err)
		}
	})

	t.Run("lsblk metadata size disagrees with manifest", func(t *testing.T) {
		dir := buildFixtureArtifact(t, validRoot, efiData)
		_ = os.WriteFile(filepath.Join(dir, "metadata/lsblk-disk.json"), []byte(`{"blockdevices":[{"name":"/dev/nvme0n1","size":999,"pttype":"gpt"}]}`), 0o600)
		rehashFixture(t, dir, append(MandatoryArtifacts(), "external/packages.tsv"))
		_, err := Verify(context.Background(), Options{ArtifactDir: dir, Runner: newStubVerifyRunner()})
		if err == nil || !strings.Contains(err.Error(), "disagrees with manifest") {
			t.Fatalf("expected metadata disagreement error, got %v", err)
		}
	})
}

func updateManifestAndSums(t *testing.T, dir string, mutate func(*manifest.Manifest)) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, manifest.ManifestFilename))
	if err != nil {
		t.Fatal(err)
	}
	var m manifest.Manifest
	if err := manifest.DecodeStrict(raw, &m); err != nil {
		t.Fatal(err)
	}
	mutate(&m)
	updated, err := m.MarshalPretty()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.ManifestFilename), updated, 0o600); err != nil {
		t.Fatal(err)
	}
	rehashFixture(t, dir, append(MandatoryArtifacts(), "external/packages.tsv"))
}
