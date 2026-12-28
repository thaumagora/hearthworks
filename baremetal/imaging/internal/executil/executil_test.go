package executil

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestOSRunnerPipelineSuccessAndFailures(t *testing.T) {
	r := NewOSRunner()
	ctx := context.Background()

	// Happy path pipeline.
	var out bytes.Buffer
	err := r.RunPipelineToWriter(
		ctx,
		&out,
		CommandSpec{Name: "sh", Args: []string{"-c", "printf 'hello world\n'"}},
		CommandSpec{Name: "sh", Args: []string{"-c", "tr 'a-z' 'A-Z'"}},
	)
	if err != nil {
		t.Fatalf("pipeline failed unexpectedly: %v", err)
	}
	if out.String() != "HELLO WORLD\n" {
		t.Fatalf("unexpected pipeline output: %q", out.String())
	}

	// First process fails while second succeeds.
	out.Reset()
	err = r.RunPipelineToWriter(
		ctx,
		&out,
		CommandSpec{Name: "sh", Args: []string{"-c", "printf 'boom' >&2; exit 7"}},
		CommandSpec{Name: "sh", Args: []string{"-c", "cat"}},
	)
	if err == nil || !strings.Contains(err.Error(), "exit=7") {
		t.Fatalf("expected first-process failure with exit=7, got: %v", err)
	}

	// Second process fails while first produces stream.
	out.Reset()
	err = r.RunPipelineToWriter(
		ctx,
		&out,
		CommandSpec{Name: "sh", Args: []string{"-c", "printf 'data\n'"}},
		CommandSpec{Name: "sh", Args: []string{"-c", "printf 'bad2' >&2; exit 9"}},
	)
	if err == nil || !strings.Contains(err.Error(), "exit=9") {
		t.Fatalf("expected second-process failure with exit=9, got: %v", err)
	}
}

func TestOSRunnerPipelineCancellation(t *testing.T) {
	r := NewOSRunner()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	var out bytes.Buffer
	start := time.Now()
	err := r.RunPipelineToWriter(
		ctx,
		&out,
		CommandSpec{Name: "sh", Args: []string{"-c", "sleep 10"}},
		CommandSpec{Name: "sh", Args: []string{"-c", "cat"}},
	)
	if err == nil {
		t.Fatalf("expected cancellation error, got nil")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("pipeline cancellation took too long: %v", time.Since(start))
	}
}

func TestResolveExecutableFindsSbinForUnprivilegedPath(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin")
	if !pathIncludesSystemBin("/usr/bin:/bin") {
		t.Fatal("expected /usr/bin:/bin to be recognized as system PATH")
	}
	if pathIncludesSystemBin("/custom/mock/bin") {
		t.Fatal("did not expect /custom/mock/bin to trigger sbin fallback")
	}
	// sfdisk or blkid lives in /usr/sbin on Debian/Ubuntu.
	resolved, err := resolveExecutable("blkid")
	if err != nil {
		t.Skipf("blkid not installed in /usr/sbin or /sbin: %v", err)
	}
	if !strings.HasSuffix(resolved, "/blkid") {
		t.Fatalf("unexpected resolved path: %q", resolved)
	}
}
