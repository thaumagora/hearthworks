package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"hearthworks/baremetal/imaging/internal/buildinfo"
)

func TestVersionCLI(t *testing.T) {
	sha256Rev := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	bi := buildinfo.Resolve(sha256Rev, "false", "release", "go1.26.1", "linux", "amd64", nil)

	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"version", "--json"}, Deps{
		Stdout:    &out,
		Stderr:    &errBuf,
		BuildInfo: &bi,
	})
	if code != ExitOK {
		t.Fatalf("expected ExitOK, got %d (stderr=%s)", code, errBuf.String())
	}
	var decoded buildinfo.Info
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid version JSON: %v", err)
	}
	if decoded.Revision != sha256Rev || !decoded.TrustedBuild {
		t.Fatalf("unexpected version JSON: %+v", decoded)
	}

	// Duplicate and unknown flags rejected.
	for _, args := range [][]string{
		{"version", "--json", "--json"},
		{"version", "--bogus"},
		{"version", "extra"},
	} {
		out.Reset()
		errBuf.Reset()
		if got := Run(context.Background(), args, Deps{Stdout: &out, Stderr: &errBuf}); got != ExitUsage {
			t.Fatalf("args %v: expected ExitUsage, got %d", args, got)
		}
	}
}

func TestParseCaptureArgsRejectsBadCLIInputs(t *testing.T) {
	base := []string{
		"--disk", "/dev/disk/by-id/nvme-EXAMPLE_0001",
		"--root-part", "/dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222",
		"--efi-part", "/dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111",
		"--persistent-part", "/dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333",
		"--output-dir", "/mnt/recovery",
		"--stage", "stage0",
	}

	if _, help, err := ParseCaptureArgs(base); err != nil || help {
		t.Fatalf("expected valid capture args, got err=%v help=%v", err, help)
	}

	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "missing value at end",
			args: []string{"--disk"},
			want: "requires a value",
		},
		{
			name: "flag-like token supplied as value",
			args: []string{"--disk", "--root-part", "/dev/disk/by-partuuid/x"},
			want: "flag-like token",
		},
		{
			name: "duplicate option",
			args: append(append([]string{}, base...), "--stage", "stage1"),
			want: "duplicate option --stage",
		},
		{
			name: "conflicting artifact-name and name",
			args: append(append([]string{}, base...), "--artifact-name", "a", "--name", "b"),
			want: "conflicting option",
		},
		{
			name: "unknown flag",
			args: append(append([]string{}, base...), "--unknown"),
			want: "unknown flag",
		},
		{
			name: "unexpected positional argument",
			args: append(append([]string{}, base...), "extra-arg"),
			want: "unexpected positional",
		},
		{
			name: "verify-tmp-dir without temp-file mode",
			args: append(append([]string{}, base...), "--verify-tmp-dir", "/mnt/tmp"),
			want: "requires --chkimg-mode temp-file",
		},
		{
			name: "non-integer zstd level",
			args: append(append([]string{}, base...), "--zstd-level", "fast"),
			want: "must be an integer",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ParseCaptureArgs(tc.args)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got error %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}

func TestParseVerifyArgsRejectsBadCLIInputs(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"missing artifact-dir", []string{}},
		{"flag-like value", []string{"--artifact-dir", "--tmp-dir"}},
		{"duplicate artifact-dir", []string{"--artifact-dir", "/a", "--artifact-dir", "/b"}},
		{"positional argument", []string{"/some/dir"}},
		{"unknown flag", []string{"--artifact-dir", "/a", "--bogus"}},
		{"invalid chkimg-mode", []string{"--artifact-dir", "/a", "--chkimg-mode", "bad"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			code := Run(context.Background(), append([]string{"verify"}, tc.args...), Deps{
				Stdout: &out,
				Stderr: &errBuf,
			})
			if code != ExitUsage {
				t.Fatalf("expected ExitUsage (2), got %d (stderr=%s)", code, errBuf.String())
			}
		})
	}
}
