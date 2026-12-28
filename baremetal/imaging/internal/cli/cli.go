package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"hearthworks/baremetal/imaging/internal/buildinfo"
	"hearthworks/baremetal/imaging/internal/capture"
	"hearthworks/baremetal/imaging/internal/executil"
	"hearthworks/baremetal/imaging/internal/preflight"
	"hearthworks/baremetal/imaging/internal/publish"
	"hearthworks/baremetal/imaging/internal/verify"
)

const (
	ExitOK    = 0
	ExitFail  = 1
	ExitUsage = 2
)

// UsageError signals CLI syntax or semantic option errors (exit code 2).
type UsageError struct {
	Err error
}

func (e UsageError) Error() string { return e.Err.Error() }
func (e UsageError) Unwrap() error { return e.Err }

func usageErr(format string, args ...any) error {
	return UsageError{Err: fmt.Errorf(format, args...)}
}

// Deps holds injectable dependencies for CLI execution and testing.
type Deps struct {
	Stdout    io.Writer
	Stderr    io.Writer
	Runner    executil.Runner
	System    preflight.System
	Renamer   publish.Renamer
	BuildInfo *buildinfo.Info
}

// Run executes the hearthworks-image CLI and returns a process exit code.
func Run(ctx context.Context, args []string, deps Deps) int {
	if deps.Stdout == nil {
		deps.Stdout = io.Discard
	}
	if deps.Stderr == nil {
		deps.Stderr = io.Discard
	}

	if len(args) == 0 {
		printRootUsage(deps.Stderr)
		return ExitUsage
	}

	cmd := args[0]
	subArgs := args[1:]

	switch cmd {
	case "-h", "--help", "help":
		if len(subArgs) > 0 {
			_, _ = fmt.Fprintf(deps.Stderr, "error: unexpected argument for %s: %s\n", cmd, subArgs[0])
			return ExitUsage
		}
		printRootUsage(deps.Stdout)
		return ExitOK
	case "version":
		return runVersion(subArgs, deps)
	case "capture":
		return runCapture(ctx, subArgs, deps)
	case "verify":
		return runVerify(ctx, subArgs, deps)
	default:
		_, _ = fmt.Fprintf(deps.Stderr, "error: unknown command %q (expected version, capture, or verify)\n\n", cmd)
		printRootUsage(deps.Stderr)
		return ExitUsage
	}
}

func runVersion(args []string, deps Deps) int {
	jsonOut, help, err := ParseVersionArgs(args)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "error: %v\n", err)
		return ExitUsage
	}
	if help {
		printVersionUsage(deps.Stdout)
		return ExitOK
	}

	info := buildinfo.Current()
	if deps.BuildInfo != nil {
		info = *deps.BuildInfo
	}
	if jsonOut {
		b, err := json.MarshalIndent(info, "", "  ")
		if err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "error: marshal version info: %v\n", err)
			return ExitFail
		}
		_, _ = fmt.Fprintf(deps.Stdout, "%s\n", b)
		return ExitOK
	}
	_, _ = io.WriteString(deps.Stdout, info.FormatHuman())
	return ExitOK
}

// ParseVersionArgs parses `hearthworks-image version` flags strictly.
func ParseVersionArgs(args []string) (jsonOut bool, help bool, err error) {
	seen := map[string]bool{}
	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			return false, true, nil
		case "--json":
			if seen["--json"] {
				return false, false, usageErr("duplicate flag --json")
			}
			seen["--json"] = true
			jsonOut = true
		default:
			if strings.HasPrefix(arg, "-") {
				return false, false, usageErr("unknown flag %q for version", arg)
			}
			return false, false, usageErr("unexpected positional argument %q for version", arg)
		}
	}
	return jsonOut, false, nil
}

// ParseCaptureArgs parses `hearthworks-image capture` arguments strictly
// without performing semantic validation (which lives in capture.ValidateOptions).
func ParseCaptureArgs(args []string) (capture.Options, bool, error) {
	opts := capture.Options{
		ZstdLevel:  3,
		ChkimgMode: verify.ChkimgModeStream,
	}
	seen := map[string]bool{}

	takeValue := func(flagName string, hasInline bool, inlineVal string, i *int) (string, error) {
		var val string
		if hasInline {
			val = inlineVal
		} else {
			if *i+1 >= len(args) {
				return "", usageErr("%s requires a value", flagName)
			}
			*i++
			val = args[*i]
		}
		if val == "" {
			return "", usageErr("%s requires a non-empty value", flagName)
		}
		if strings.HasPrefix(val, "-") {
			return "", usageErr("%s received flag-like token %q instead of a value", flagName, val)
		}
		return val, nil
	}

	markSeen := func(canonical string) error {
		if seen[canonical] {
			return usageErr("duplicate option %s", canonical)
		}
		seen[canonical] = true
		return nil
	}

	for i := 0; i < len(args); i++ {
		raw := args[i]
		if raw == "--" {
			if i+1 < len(args) {
				return opts, false, usageErr("unexpected positional argument %q", args[i+1])
			}
			break
		}
		if !strings.HasPrefix(raw, "-") {
			return opts, false, usageErr("unexpected positional argument %q", raw)
		}

		name := raw
		hasInline := false
		inlineVal := ""
		if idx := strings.IndexByte(raw, '='); idx >= 0 {
			name = raw[:idx]
			hasInline = true
			inlineVal = raw[idx+1:]
		}

		switch name {
		case "-h", "--help":
			if hasInline {
				return opts, false, usageErr("%s does not take a value", name)
			}
			return opts, true, nil
		case "--dry-run":
			if err := markSeen("--dry-run"); err != nil {
				return opts, false, err
			}
			if hasInline {
				return opts, false, usageErr("--dry-run does not take a value")
			}
			opts.DryRun = true
		case "--disk":
			if err := markSeen("--disk"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--disk", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.DiskPath = val
		case "--root-part":
			if err := markSeen("--root-part"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--root-part", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.RootPartPath = val
		case "--efi-part":
			if err := markSeen("--efi-part"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--efi-part", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.EFIPartPath = val
		case "--persistent-part":
			if err := markSeen("--persistent-part"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--persistent-part", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.PersistentPartPath = val
		case "--output-dir":
			if err := markSeen("--output-dir"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--output-dir", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.OutputDir = val
		case "--output-mount":
			if err := markSeen("--output-mount"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--output-mount", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.OutputMount = val
		case "--stage":
			if err := markSeen("--stage"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--stage", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.Stage = strings.ToLower(val)
		case "--host-label":
			if err := markSeen("--host-label"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--host-label", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.HostLabel = val
		case "--artifact-name", "--name":
			if seen["--artifact-name"] {
				return opts, false, usageErr("duplicate or conflicting option %s (artifact name already specified)", name)
			}
			seen["--artifact-name"] = true
			val, err := takeValue(name, hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.ArtifactName = val
		case "--installer-id":
			if err := markSeen("--installer-id"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--installer-id", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.InstallerID = val
		case "--deployment-commit":
			if err := markSeen("--deployment-commit"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--deployment-commit", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.DeploymentCommit = val
		case "--package-manifest":
			if err := markSeen("--package-manifest"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--package-manifest", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.PackageManifest = val
		case "--inventory-metadata":
			if err := markSeen("--inventory-metadata"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--inventory-metadata", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.InventoryMetadata = val
		case "--zstd-level":
			if err := markSeen("--zstd-level"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--zstd-level", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			n, err := strconv.Atoi(val)
			if err != nil {
				return opts, false, usageErr("invalid --zstd-level %q: must be an integer 1..19", val)
			}
			opts.ZstdLevel = n
		case "--chkimg-mode":
			if err := markSeen("--chkimg-mode"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--chkimg-mode", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.ChkimgMode = val
		case "--verify-tmp-dir":
			if err := markSeen("--verify-tmp-dir"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--verify-tmp-dir", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.VerifyTmpDir = val
		default:
			return opts, false, usageErr("unknown flag %q for capture", name)
		}
	}

	if opts.VerifyTmpDir != "" && opts.ChkimgMode != verify.ChkimgModeTempFile {
		return opts, false, usageErr("--verify-tmp-dir requires --chkimg-mode temp-file")
	}

	return opts, false, nil
}

func runCapture(ctx context.Context, args []string, deps Deps) int {
	opts, help, err := ParseCaptureArgs(args)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "error: %v\n", err)
		return ExitUsage
	}
	if help {
		printCaptureUsage(deps.Stdout)
		return ExitOK
	}
	if err := capture.ValidateOptions(opts); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "error: %v\n", err)
		return ExitUsage
	}

	opts.Runner = deps.Runner
	opts.System = deps.System
	opts.Renamer = deps.Renamer
	opts.BuildInfo = deps.BuildInfo
	opts.Progress = deps.Stderr

	if _, err := capture.Run(ctx, opts); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "error: %v\n", err)
		var uerr UsageError
		if errors.As(err, &uerr) {
			return ExitUsage
		}
		return ExitFail
	}
	return ExitOK
}

// ParseVerifyArgs parses `hearthworks-image verify` arguments strictly.
func ParseVerifyArgs(args []string) (verify.Options, bool, error) {
	opts := verify.Options{
		ChkimgMode: verify.ChkimgModeStream,
	}
	seen := map[string]bool{}

	takeValue := func(flagName string, hasInline bool, inlineVal string, i *int) (string, error) {
		var val string
		if hasInline {
			val = inlineVal
		} else {
			if *i+1 >= len(args) {
				return "", usageErr("%s requires a value", flagName)
			}
			*i++
			val = args[*i]
		}
		if val == "" {
			return "", usageErr("%s requires a non-empty value", flagName)
		}
		if strings.HasPrefix(val, "-") {
			return "", usageErr("%s received flag-like token %q instead of a value", flagName, val)
		}
		return val, nil
	}

	markSeen := func(canonical string) error {
		if seen[canonical] {
			return usageErr("duplicate option %s", canonical)
		}
		seen[canonical] = true
		return nil
	}

	for i := 0; i < len(args); i++ {
		raw := args[i]
		if raw == "--" {
			if i+1 < len(args) {
				return opts, false, usageErr("unexpected positional argument %q", args[i+1])
			}
			break
		}
		if !strings.HasPrefix(raw, "-") {
			return opts, false, usageErr("unexpected positional argument %q (use --artifact-dir DIR)", raw)
		}

		name := raw
		hasInline := false
		inlineVal := ""
		if idx := strings.IndexByte(raw, '='); idx >= 0 {
			name = raw[:idx]
			hasInline = true
			inlineVal = raw[idx+1:]
		}

		switch name {
		case "-h", "--help":
			if hasInline {
				return opts, false, usageErr("%s does not take a value", name)
			}
			return opts, true, nil
		case "--artifact-dir":
			if err := markSeen("--artifact-dir"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--artifact-dir", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.ArtifactDir = val
		case "--chkimg-mode":
			if err := markSeen("--chkimg-mode"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--chkimg-mode", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.ChkimgMode = val
		case "--tmp-dir":
			if err := markSeen("--tmp-dir"); err != nil {
				return opts, false, err
			}
			val, err := takeValue("--tmp-dir", hasInline, inlineVal, &i)
			if err != nil {
				return opts, false, err
			}
			opts.TmpDir = val
		default:
			return opts, false, usageErr("unknown flag %q for verify", name)
		}
	}

	return opts, false, nil
}

func validateVerifyOptions(opts verify.Options) error {
	if opts.ArtifactDir == "" {
		return usageErr("missing required --artifact-dir DIR")
	}
	if opts.ChkimgMode != verify.ChkimgModeStream && opts.ChkimgMode != verify.ChkimgModeTempFile {
		return usageErr("invalid --chkimg-mode %q (expected %q or %q)", opts.ChkimgMode, verify.ChkimgModeStream, verify.ChkimgModeTempFile)
	}
	return nil
}

func runVerify(ctx context.Context, args []string, deps Deps) int {
	opts, help, err := ParseVerifyArgs(args)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "error: %v\n", err)
		return ExitUsage
	}
	if help {
		printVerifyUsage(deps.Stdout)
		return ExitOK
	}
	if err := validateVerifyOptions(opts); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "error: %v\n", err)
		return ExitUsage
	}

	opts.Runner = deps.Runner
	opts.Progress = deps.Stderr

	if _, err := verify.Verify(ctx, opts); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "error: %v\n", err)
		return ExitFail
	}
	return ExitOK
}

func printRootUsage(w io.Writer) {
	_, _ = io.WriteString(w, `Usage: hearthworks-image <command> [OPTIONS]

Offline bare-metal Linux OS image capture and integrity verification.

Commands:
  version   Show application version, embedded revision, toolchain, and build identity
  capture   Run read-only preflight (--dry-run) or capture and verify an offline OS image
  verify    Independently verify a captured recovery artifact directory

Run 'hearthworks-image <command> --help' for command-specific options.
`)
}

func printVersionUsage(w io.Writer) {
	_, _ = io.WriteString(w, `Usage: hearthworks-image version [--json]

Report application version, embedded VCS revision, dirty status, Go toolchain,
and reproducible build identity.

Options:
  --json      Emit build provenance as JSON
  -h, --help  Show this help message
`)
}

func printCaptureUsage(w io.Writer) {
	_, _ = io.WriteString(w, `Usage: hearthworks-image capture \
  --disk PATH --root-part PATH --efi-part PATH --persistent-part PATH \
  --output-dir DIR --stage stage0|stage1 [OPTIONS]

Required options:
  --disk PATH                 Source physical disk (/dev/disk/by-id/... or /dev/disk/by-path/...)
  --root-part PATH            Source ext4 root partition (/dev/disk/by-*)
  --efi-part PATH             Source FAT32 EFI System Partition (/dev/disk/by-*)
  --persistent-part PATH      Protected persistent partition (/dev/disk/by-*); never imaged
  --output-dir DIR            Existing writable directory on independent persistent storage
  --stage stage0|stage1       Operator recovery stage label

Optional options:
  --output-mount DIR          Expected active mountpoint containing --output-dir
                              (required when --output-dir is a subdirectory on a mount)
  --dry-run                   Run read-only preflight and show planned commands without writing
  --host-label LABEL          Short host label prefix for default artifact name
  --artifact-name NAME        Explicit single-component artifact directory name (alias: --name)
  --installer-id TEXT         Installer media identity or checksum note
  --deployment-commit HASH    Private deployment commit ID (40- or 64-char hex, optional -dirty)
  --package-manifest PATH     Externally collected installed-package manifest (copied read-only)
  --inventory-metadata PATH   Externally collected host metadata JSON (copied read-only)
  --zstd-level N              Zstandard compression level 1..19 (default: 3)
  --chkimg-mode MODE          Post-capture Partclone check mode: stream (default) or temp-file
  --verify-tmp-dir DIR        Independent temp directory for --chkimg-mode temp-file
  -h, --help                  Show this help message
`)
}

func printVerifyUsage(w io.Writer) {
	_, _ = io.WriteString(w, `Usage: hearthworks-image verify --artifact-dir DIR [OPTIONS]

Independently verify a captured recovery artifact directory without accessing
source block devices or requiring root privileges.

Required options:
  --artifact-dir DIR          Recovery artifact directory to verify

Optional options:
  --chkimg-mode MODE          Partclone verification mode: stream (default) or temp-file
  --tmp-dir DIR               Parent directory for temporary verification files
  -h, --help                  Show this help message
`)
}
