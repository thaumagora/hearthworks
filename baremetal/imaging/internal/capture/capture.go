package capture

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hearthworks/baremetal/imaging/internal/buildinfo"
	"hearthworks/baremetal/imaging/internal/executil"
	"hearthworks/baremetal/imaging/internal/manifest"
	"hearthworks/baremetal/imaging/internal/preflight"
	"hearthworks/baremetal/imaging/internal/publish"
	"hearthworks/baremetal/imaging/internal/verify"
)

// Options configures an offline capture or dry-run invocation.
type Options struct {
	DiskPath           string
	RootPartPath       string
	EFIPartPath        string
	PersistentPartPath string
	OutputDir          string
	OutputMount        string
	Stage              string
	HostLabel          string
	ArtifactName       string
	InstallerID        string
	DeploymentCommit   string
	PackageManifest    string
	InventoryMetadata  string
	ZstdLevel          int
	ChkimgMode         string
	VerifyTmpDir       string
	DryRun             bool

	// Injectable dependencies for tests.
	Runner    executil.Runner
	System    preflight.System
	Renamer   publish.Renamer
	BuildInfo *buildinfo.Info
	Now       func() time.Time
	Progress  io.Writer
}

// Result reports the outcome of a dry run or completed capture.
type Result struct {
	DryRun         bool
	ArtifactName   string
	FinalDir       string
	Preflight      *preflight.Result
	Manifest       *manifest.Manifest
	VerifyResult   *verify.Result
	PlannedActions []string
}

// ValidateOptions performs semantic validation on parsed capture CLI options.
func ValidateOptions(opts Options) error {
	if opts.DiskPath == "" {
		return errors.New("missing required --disk PATH")
	}
	if opts.RootPartPath == "" {
		return errors.New("missing required --root-part PATH")
	}
	if opts.EFIPartPath == "" {
		return errors.New("missing required --efi-part PATH")
	}
	if opts.PersistentPartPath == "" {
		return errors.New("missing required --persistent-part PATH")
	}
	if opts.OutputDir == "" {
		return errors.New("missing required --output-dir DIR")
	}
	if opts.Stage != "stage0" && opts.Stage != "stage1" {
		return fmt.Errorf("invalid --stage %q (expected stage0 or stage1)", opts.Stage)
	}
	if err := preflight.ValidateStableDevicePath("--disk", opts.DiskPath); err != nil {
		return err
	}
	if err := preflight.ValidateStableDevicePath("--root-part", opts.RootPartPath); err != nil {
		return err
	}
	if err := preflight.ValidateStableDevicePath("--efi-part", opts.EFIPartPath); err != nil {
		return err
	}
	if err := preflight.ValidateStableDevicePath("--persistent-part", opts.PersistentPartPath); err != nil {
		return err
	}
	if opts.HostLabel != "" {
		if err := manifest.ValidateSafeName("--host-label", opts.HostLabel); err != nil {
			return err
		}
	}
	if opts.ArtifactName != "" {
		if err := manifest.ValidateSafeName("--artifact-name", opts.ArtifactName); err != nil {
			return err
		}
	}
	if opts.ZstdLevel < 1 || opts.ZstdLevel > 19 {
		return fmt.Errorf("invalid --zstd-level %d (expected 1..19)", opts.ZstdLevel)
	}
	if opts.ChkimgMode != verify.ChkimgModeStream && opts.ChkimgMode != verify.ChkimgModeTempFile {
		return fmt.Errorf("invalid --chkimg-mode %q (expected %q or %q)", opts.ChkimgMode, verify.ChkimgModeStream, verify.ChkimgModeTempFile)
	}
	if opts.DeploymentCommit != "" && !buildinfo.IsValidCommitRef(opts.DeploymentCommit) {
		return fmt.Errorf("invalid --deployment-commit %q (expected 40-char SHA-1 or 64-char SHA-256 hex with optional -dirty)", opts.DeploymentCommit)
	}
	if opts.PackageManifest != "" {
		if err := validateExternalInputFile("--package-manifest", opts.PackageManifest); err != nil {
			return err
		}
	}
	if opts.InventoryMetadata != "" {
		if err := validateExternalInputFile("--inventory-metadata", opts.InventoryMetadata); err != nil {
			return err
		}
	}
	return nil
}

func validateExternalInputFile(flagName, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s cannot be read: %w", flagName, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s must be a regular file: %s", flagName, path)
	}
	if info.Size() == 0 {
		return fmt.Errorf("%s must not be empty: %s", flagName, path)
	}
	return nil
}

// Run executes read-only preflight, dry-run reporting, or full staged capture,
// verification, and atomic no-replace publication.
func Run(ctx context.Context, opts Options) (*Result, error) {
	if opts.ZstdLevel == 0 {
		opts.ZstdLevel = 3
	}
	if opts.ChkimgMode == "" {
		opts.ChkimgMode = verify.ChkimgModeStream
	}
	if err := ValidateOptions(opts); err != nil {
		return nil, err
	}

	runner := opts.Runner
	if runner == nil {
		runner = executil.NewOSRunner()
	}
	sys := opts.System
	if sys == nil {
		sys = preflight.NewLinuxSystem()
	}
	renamer := opts.Renamer
	if renamer == nil {
		renamer = publish.NewLinuxRenamer()
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	progress := opts.Progress
	if progress == nil {
		progress = io.Discard
	}
	binfo := buildinfo.Current()
	if opts.BuildInfo != nil {
		binfo = *opts.BuildInfo
	}

	nowUTC := nowFn().UTC()
	capturedAtUTC := nowUTC.Format("2006-01-02T15:04:05Z")
	compactTS := nowUTC.Format("20060102T150405Z")

	artifactName := opts.ArtifactName
	if artifactName == "" {
		if opts.HostLabel != "" {
			artifactName = fmt.Sprintf("%s-%s-%s", opts.HostLabel, opts.Stage, compactTS)
		} else {
			artifactName = fmt.Sprintf("%s-%s", opts.Stage, compactTS)
		}
	}

	pfCfg := preflight.Config{
		DiskPath:           opts.DiskPath,
		RootPartPath:       opts.RootPartPath,
		EFIPartPath:        opts.EFIPartPath,
		PersistentPartPath: opts.PersistentPartPath,
		OutputDir:          opts.OutputDir,
		OutputMount:        opts.OutputMount,
		ArtifactName:       artifactName,
		ChkimgMode:         opts.ChkimgMode,
		VerifyTmpDir:       opts.VerifyTmpDir,
		Runner:             runner,
		System:             sys,
	}

	_, _ = fmt.Fprintf(progress, "[capture] running read-only preflight (stage=%s, dry_run=%t)\n", opts.Stage, opts.DryRun)
	pfRes, err := preflight.Run(ctx, pfCfg)
	if err != nil {
		return nil, err
	}

	planned := plannedCommands(pfRes, opts.ZstdLevel, opts.ChkimgMode)
	printPreflightSummary(progress, opts, pfRes, artifactName, planned)

	if opts.DryRun {
		_, _ = fmt.Fprintf(progress, "[capture] dry-run complete: no output files created and no source state changed.\n")
		return &Result{
			DryRun:         true,
			ArtifactName:   artifactName,
			FinalDir:       pfRes.FinalDirPath,
			Preflight:      pfRes,
			PlannedActions: planned,
		}, nil
	}

	// Repeat essential source safety checks immediately before reading source contents.
	_, _ = fmt.Fprintf(progress, "[capture] re-checking source identity and inactivity before reading source partitions\n")
	if err := preflight.RecheckSourceBeforeRead(ctx, pfCfg, pfRes); err != nil {
		return nil, err
	}

	// Create unique staging directory owned strictly by this invocation on the destination filesystem.
	stageDir, err := os.MkdirTemp(pfRes.OutputDirCanon, fmt.Sprintf(".capture-staging-%s.*", artifactName))
	if err != nil {
		return nil, fmt.Errorf("create staging directory in %s: %w", pfRes.OutputDirCanon, err)
	}
	_ = os.Chmod(stageDir, 0o700)

	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stageDir)
		}
	}()

	metaDir := filepath.Join(stageDir, "metadata")
	if err := os.Mkdir(metaDir, 0o700); err != nil {
		return nil, fmt.Errorf("create metadata staging directory: %w", err)
	}
	_ = os.Chmod(metaDir, 0o700)

	diskDev := pfRes.Source.Disk.ResolvedPath
	rootDev := pfRes.Source.RootPartition.ResolvedPath
	efiDev := pfRes.Source.EFIPartition.ResolvedPath
	persDev := pfRes.Source.ProtectedPersistentPartition.ResolvedPath

	// 1. Collect disk/partition metadata.
	_, _ = fmt.Fprintf(progress, "[capture] collecting structured disk and partition metadata\n")
	metadataFiles := []string{
		"metadata/lsblk-disk.json",
		"metadata/sfdisk-dump.txt",
		"metadata/sfdisk.json",
		"metadata/sgdisk-print.txt",
	}

	if err := runCommandToStrictFile(ctx, runner, filepath.Join(stageDir, "metadata/lsblk-disk.json"),
		"lsblk", "--json", "--bytes", "--paths", "--output-all", "--", diskDev); err != nil {
		return nil, err
	}
	if err := runCommandToStrictFile(ctx, runner, filepath.Join(stageDir, "metadata/sfdisk-dump.txt"),
		"sfdisk", "--dump", "--", diskDev); err != nil {
		return nil, err
	}
	if err := runCommandToStrictFile(ctx, runner, filepath.Join(stageDir, "metadata/sfdisk.json"),
		"sfdisk", "--json", "--", diskDev); err != nil {
		return nil, err
	}
	if err := runCommandToStrictFile(ctx, runner, filepath.Join(stageDir, "metadata/sgdisk-print.txt"),
		"sgdisk", "--print", "--", diskDev); err != nil {
		return nil, err
	}

	if blkidRes, err := runner.Run(ctx, "blkid", "--", diskDev, rootDev, efiDev, persDev); err == nil && len(blkidRes.Stdout) > 0 {
		if err := publish.WriteFileStrict(filepath.Join(stageDir, "metadata/blkid.txt"), blkidRes.Stdout, 0o600); err != nil {
			return nil, err
		}
		metadataFiles = append(metadataFiles, "metadata/blkid.txt")
	}

	// 2. Save GPT backup (disaster recovery only).
	_, _ = fmt.Fprintf(progress, "[capture] saving GPT partition table backup (disaster recovery only)\n")
	gptPath := filepath.Join(stageDir, manifest.GPTBackupFilename)
	if _, err := runner.Run(ctx, "sgdisk", "--backup="+gptPath, "--", diskDev); err != nil {
		return nil, fmt.Errorf("sgdisk --backup failed: %w", err)
	}
	_ = os.Chmod(gptPath, 0o600)
	gptInfo, err := syncAndStatFile(gptPath)
	if err != nil {
		return nil, fmt.Errorf("verify GPT backup file: %w", err)
	}
	if gptInfo.Size() == 0 {
		return nil, errors.New("sgdisk produced an empty gpt-backup.bin")
	}

	// 3. Stream ext4 root partition through partclone.ext4 -> zstd (normal safety checks, no -F/-I).
	zstdLevelArg := "-" + strconv.Itoa(opts.ZstdLevel)
	partcloneLog := filepath.Join(stageDir, "metadata/partclone-capture.log")
	rootImgPath := filepath.Join(stageDir, manifest.RootImageFilename)
	_, _ = fmt.Fprintf(progress, "[capture] streaming ext4 root partition (%s) via partclone.ext4 | zstd %s\n", rootDev, zstdLevelArg)
	rootSize, err := runPipelineToStrictFile(
		ctx,
		runner,
		rootImgPath,
		executil.CommandSpec{Name: "partclone.ext4", Args: []string{"-c", "-q", "-s", rootDev, "-o", "-", "-L", partcloneLog}},
		executil.CommandSpec{Name: "zstd", Args: []string{"-c", zstdLevelArg, "-T0"}},
	)
	if err != nil {
		return nil, fmt.Errorf("root partition capture failed: %w", err)
	}
	if logInfo, err := os.Stat(partcloneLog); err == nil && logInfo.Size() > 0 {
		_ = os.Chmod(partcloneLog, 0o600)
		if _, err := syncAndStatFile(partcloneLog); err != nil {
			return nil, err
		}
		metadataFiles = append(metadataFiles, "metadata/partclone-capture.log")
	} else {
		_ = os.Remove(partcloneLog)
	}

	// 4. Stream raw read-only EFI partition through dd -> zstd.
	efiImgPath := filepath.Join(stageDir, manifest.EFIImageFilename)
	_, _ = fmt.Fprintf(progress, "[capture] streaming FAT32 EFI partition (%s) via dd | zstd %s\n", efiDev, zstdLevelArg)
	efiSize, err := runPipelineToStrictFile(
		ctx,
		runner,
		efiImgPath,
		executil.CommandSpec{Name: "dd", Args: []string{"if=" + efiDev, "bs=4M", "status=none"}},
		executil.CommandSpec{Name: "zstd", Args: []string{"-c", zstdLevelArg, "-T0"}},
	)
	if err != nil {
		return nil, fmt.Errorf("EFI partition capture failed: %w", err)
	}

	// 5. Copy optional externally collected metadata read-only (never booting/chrooting target OS).
	var extFiles manifest.ExternalFilesRecord
	if opts.PackageManifest != "" || opts.InventoryMetadata != "" {
		extDir := filepath.Join(stageDir, "external")
		if err := os.Mkdir(extDir, 0o700); err != nil {
			return nil, fmt.Errorf("create external staging directory: %w", err)
		}
		_ = os.Chmod(extDir, 0o700)
	}
	if opts.PackageManifest != "" {
		rel := "external/packages.tsv"
		if _, err := publish.CopyFileStrict(opts.PackageManifest, filepath.Join(stageDir, rel)); err != nil {
			return nil, fmt.Errorf("copy package manifest: %w", err)
		}
		extFiles.PackageManifest = rel
	}
	if opts.InventoryMetadata != "" {
		rel := "external/inventory-metadata.json"
		if _, err := publish.CopyFileStrict(opts.InventoryMetadata, filepath.Join(stageDir, rel)); err != nil {
			return nil, fmt.Errorf("copy inventory metadata: %w", err)
		}
		extFiles.InventoryMetadata = rel
	}

	// 6. Write manifest.json.
	_, _ = fmt.Fprintf(progress, "[capture] writing manifest.json\n")
	m := &manifest.Manifest{
		SchemaVersion: manifest.CurrentSchemaVersion,
		CapturedAtUTC: capturedAtUTC,
		Stage:         opts.Stage,
		ArtifactName:  artifactName,
		HostLabel:     opts.HostLabel,
		Build:         binfo,
		Deployment: manifest.DeploymentProvenance{
			DeploymentCommit: opts.DeploymentCommit,
			InstallerID:      opts.InstallerID,
		},
		RecoveryEnv: manifest.RecoveryEnvironment{
			OSPrettyName:  sys.ReadOSReleasePrettyName(),
			KernelRelease: captureFirstLine(ctx, runner, "uname", "-r"),
		},
		Tools: manifest.ToolVersions{
			PartcloneExt4:   captureFirstLine(ctx, runner, "partclone.ext4", "--version"),
			PartcloneChkimg: captureFirstLine(ctx, runner, "partclone.chkimg", "--version"),
			Zstd:            captureFirstLine(ctx, runner, "zstd", "--version"),
			Sgdisk:          captureFirstLine(ctx, runner, "sgdisk", "--version"),
			Sfdisk:          captureFirstLine(ctx, runner, "sfdisk", "--version"),
			Lsblk:           captureFirstLine(ctx, runner, "lsblk", "--version"),
			Blkid:           captureFirstLine(ctx, runner, "blkid", "--version"),
			Findmnt:         captureFirstLine(ctx, runner, "findmnt", "--version"),
			Swapon:          captureFirstLine(ctx, runner, "swapon", "--version"),
		},
		Source:      pfRes.Source,
		Destination: pfRes.Destination,
		Artifacts: manifest.ArtifactsInfo{
			RootImage: manifest.RootImageRecord{
				Path:                manifest.RootImageFilename,
				Format:              "partclone.ext4+zstd",
				ZstdLevel:           opts.ZstdLevel,
				CompressedSizeBytes: rootSize,
			},
			EFIImage: manifest.EFIImageRecord{
				Path:                          manifest.EFIImageFilename,
				Format:                        "raw+zstd",
				ZstdLevel:                     opts.ZstdLevel,
				CompressedSizeBytes:           efiSize,
				ExpectedUncompressedSizeBytes: pfRes.Source.EFIPartition.SizeBytes,
			},
			GPTBackup: manifest.GPTBackupRecord{
				Path:                 manifest.GPTBackupFilename,
				SizeBytes:            uint64(gptInfo.Size()),
				DisasterRecoveryOnly: true,
			},
			MetadataFiles: metadataFiles,
			ExternalFiles: extFiles,
		},
		ChecksumsFile: manifest.ChecksumsFilename,
	}

	manifestBytes, err := m.MarshalPretty()
	if err != nil {
		return nil, fmt.Errorf("marshal manifest.json: %w", err)
	}
	if err := publish.WriteFileStrict(filepath.Join(stageDir, manifest.ManifestFilename), manifestBytes, 0o600); err != nil {
		return nil, err
	}

	// 7. Generate SHA256SUMS covering the complete artifact set (including manifest.json, excluding SHA256SUMS).
	_, _ = fmt.Fprintf(progress, "[capture] generating SHA256SUMS\n")
	hashTargets := []string{
		manifest.ManifestFilename,
		manifest.RootImageFilename,
		manifest.EFIImageFilename,
		manifest.GPTBackupFilename,
	}
	hashTargets = append(hashTargets, metadataFiles...)
	if extFiles.PackageManifest != "" {
		hashTargets = append(hashTargets, extFiles.PackageManifest)
	}
	if extFiles.InventoryMetadata != "" {
		hashTargets = append(hashTargets, extFiles.InventoryMetadata)
	}

	sumsBytes, err := publish.GenerateSHA256SUMS(stageDir, hashTargets)
	if err != nil {
		return nil, fmt.Errorf("generate SHA256SUMS: %w", err)
	}
	if err := publish.WriteFileStrict(filepath.Join(stageDir, manifest.ChecksumsFilename), sumsBytes, 0o600); err != nil {
		return nil, err
	}

	// Sync staging directories before verification & publication.
	if err := syncStagingTree(stageDir, extFiles.PackageManifest != "" || extFiles.InventoryMetadata != ""); err != nil {
		return nil, err
	}

	// 8. Run shared verifier on staging directory before publication.
	_, _ = fmt.Fprintf(progress, "[capture] verifying staged artifacts before publication\n")
	verifyTmp := pfRes.Capacity.VerifyTmpDir
	if verifyTmp == "" {
		// Keep even small chkimg log files on independent destination storage during capture.
		verifyTmp = pfRes.OutputDirCanon
	}
	verRes, err := verify.Verify(ctx, verify.Options{
		ArtifactDir: stageDir,
		ChkimgMode:  opts.ChkimgMode,
		TmpDir:      verifyTmp,
		Runner:      runner,
		Progress:    progress,
	})
	if err != nil {
		return nil, fmt.Errorf("post-capture verification failed (staging will be removed and not published): %w", err)
	}

	// 9. Atomically publish using renameat2(RENAME_NOREPLACE); fail if collision or unsupported.
	_ = os.Chmod(stageDir, 0o700)
	if err := renamer.RenameNoReplace(stageDir, pfRes.FinalDirPath); err != nil {
		return nil, fmt.Errorf("atomic no-replace publication failed (preserving any existing artifact): %w", err)
	}
	published = true

	if err := publish.SyncDir(pfRes.OutputDirCanon); err != nil {
		return nil, fmt.Errorf("published artifact %s, but parent directory fsync failed: %w", pfRes.FinalDirPath, err)
	}

	_, _ = fmt.Fprintf(progress, "[capture] recovery artifact captured, verified, and published: %s\n", pfRes.FinalDirPath)

	return &Result{
		DryRun:         false,
		ArtifactName:   artifactName,
		FinalDir:       pfRes.FinalDirPath,
		Preflight:      pfRes,
		Manifest:       m,
		VerifyResult:   verRes,
		PlannedActions: planned,
	}, nil
}

func runCommandToStrictFile(ctx context.Context, runner executil.Runner, dstPath, name string, args ...string) error {
	res, err := runner.Run(ctx, name, args...)
	if err != nil {
		return fmt.Errorf("%s failed: %w", name, err)
	}
	if len(res.Stdout) == 0 {
		return fmt.Errorf("%s produced empty output for %s", name, filepath.Base(dstPath))
	}
	return publish.WriteFileStrict(dstPath, res.Stdout, 0o600)
}

func runPipelineToStrictFile(ctx context.Context, runner executil.Runner, dstPath string, first, second executil.CommandSpec) (uint64, error) {
	f, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, fmt.Errorf("create %s: %w", dstPath, err)
	}
	pipeErr := runner.RunPipelineToWriter(ctx, f, first, second)
	_ = f.Chmod(0o600)
	syncErr := f.Sync()
	info, statErr := f.Stat()
	closeErr := f.Close()

	if pipeErr != nil {
		return 0, pipeErr
	}
	if syncErr != nil {
		return 0, fmt.Errorf("fsync %s: %w", dstPath, syncErr)
	}
	if closeErr != nil {
		return 0, fmt.Errorf("close %s: %w", dstPath, closeErr)
	}
	if statErr != nil {
		return 0, fmt.Errorf("stat %s: %w", dstPath, statErr)
	}
	if info.Size() == 0 {
		return 0, fmt.Errorf("pipeline %s | %s produced empty output file %s", first.Name, second.Name, filepath.Base(dstPath))
	}
	return uint64(info.Size()), nil
}

func syncAndStatFile(path string) (os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	syncErr := f.Sync()
	info, statErr := f.Stat()
	closeErr := f.Close()
	if syncErr != nil {
		return nil, syncErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if statErr != nil {
		return nil, statErr
	}
	return info, nil
}

func syncStagingTree(stageDir string, hasExternal bool) error {
	if err := publish.SyncDir(filepath.Join(stageDir, "metadata")); err != nil {
		return err
	}
	if hasExternal {
		if err := publish.SyncDir(filepath.Join(stageDir, "external")); err != nil {
			return err
		}
	}
	return publish.SyncDir(stageDir)
}

func captureFirstLine(ctx context.Context, runner executil.Runner, name string, args ...string) string {
	res, err := runner.Run(ctx, name, args...)
	raw := string(res.Stdout)
	if strings.TrimSpace(raw) == "" {
		raw = string(res.Stderr)
	}
	if err != nil && strings.TrimSpace(raw) == "" {
		return ""
	}
	if idx := strings.IndexByte(raw, '\n'); idx >= 0 {
		raw = raw[:idx]
	}
	return strings.TrimSpace(raw)
}

func plannedCommands(pf *preflight.Result, zstdLevel int, chkimgMode string) []string {
	d := pf.Source.Disk.ResolvedPath
	r := pf.Source.RootPartition.ResolvedPath
	e := pf.Source.EFIPartition.ResolvedPath
	return []string{
		fmt.Sprintf("lsblk --json --bytes --paths --output-all -- %s > metadata/lsblk-disk.json", d),
		fmt.Sprintf("sfdisk --dump -- %s > metadata/sfdisk-dump.txt", d),
		fmt.Sprintf("sfdisk --json -- %s > metadata/sfdisk.json", d),
		fmt.Sprintf("sgdisk --print -- %s > metadata/sgdisk-print.txt", d),
		fmt.Sprintf("sgdisk --backup=gpt-backup.bin -- %s", d),
		fmt.Sprintf("partclone.ext4 -c -q -s %s -o - -L metadata/partclone-capture.log | zstd -c -%d -T0 > root.ext4.partclone.zst", r, zstdLevel),
		fmt.Sprintf("dd if=%s bs=4M status=none | zstd -c -%d -T0 > efi.raw.zst", e, zstdLevel),
		fmt.Sprintf("verify (chkimg_mode=%s) -> renameat2(RENAME_NOREPLACE) -> %s", chkimgMode, pf.FinalDirPath),
	}
}

func printPreflightSummary(w io.Writer, opts Options, pf *preflight.Result, artifactName string, planned []string) {
	d := pf.Source.Disk
	r := pf.Source.RootPartition
	e := pf.Source.EFIPartition
	p := pf.Source.ProtectedPersistentPartition
	_, _ = fmt.Fprintf(w, "[capture] preflight passed:\n")
	_, _ = fmt.Fprintf(w, "  stage:                %s\n", opts.Stage)
	_, _ = fmt.Fprintf(w, "  artifact_name:        %s\n", artifactName)
	_, _ = fmt.Fprintf(w, "  source_disk:          %s -> %s (%d:%d, %d bytes, log_sec=%d, phy_sec=%d, pttype=%s, model=%s)\n",
		d.StablePath, d.ResolvedPath, d.Major, d.Minor, d.SizeBytes, d.LogicalSectorSizeBytes, d.PhysicalSectorSizeBytes, d.PTType, d.Model)
	_, _ = fmt.Fprintf(w, "  root_partition:       %s -> %s (%d:%d, %d bytes, start_sector=%d, ext4, partuuid=%s) [IMAGED: partclone.ext4+zstd]\n",
		r.StablePath, r.ResolvedPath, r.Major, r.Minor, r.SizeBytes, r.StartSector, r.PartUUID)
	_, _ = fmt.Fprintf(w, "  efi_partition:        %s -> %s (%d:%d, %d bytes, start_sector=%d, vfat, partuuid=%s) [IMAGED: raw+zstd]\n",
		e.StablePath, e.ResolvedPath, e.Major, e.Minor, e.SizeBytes, e.StartSector, e.PartUUID)
	_, _ = fmt.Fprintf(w, "  persistent_partition: %s -> %s (%d:%d, %d bytes, start_sector=%d, fstype=%s, partuuid=%s) [PROTECTED: NOT IMAGED]\n",
		p.StablePath, p.ResolvedPath, p.Major, p.Minor, p.SizeBytes, p.StartSector, nonEmptyOr(p.FSType, "unformatted"), p.PartUUID)
	_, _ = fmt.Fprintf(w, "  destination_mount:    target=%s source=%s fstype=%s block_ancestry_inspectable=%t\n",
		pf.Destination.MountTarget, pf.Destination.MountSource, pf.Destination.FSType, pf.Destination.BlockAncestryInspectable)
	if !pf.Destination.BlockAncestryInspectable {
		_, _ = fmt.Fprintf(w, "  destination_note:     local block ancestry is not inspectable; physical independence from source disk is an operator prerequisite\n")
	}
	_, _ = fmt.Fprintf(w, "  capacity:             available=%d bytes, conservative_required=%d bytes (capture=%d, verify_temp=%d; no compression savings assumed)\n",
		pf.Capacity.DestinationAvailableBytes, pf.Capacity.DestinationTotalRequired, pf.Capacity.CaptureRequiredBytes, pf.Capacity.VerifyTempRequiredBytes)
	_, _ = fmt.Fprintf(w, "  final_artifact_path:  %s\n", pf.FinalDirPath)
	if opts.DryRun {
		_, _ = fmt.Fprintf(w, "  planned_commands:\n")
		for _, c := range planned {
			_, _ = fmt.Fprintf(w, "    - %s\n", c)
		}
	}
}

func nonEmptyOr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
