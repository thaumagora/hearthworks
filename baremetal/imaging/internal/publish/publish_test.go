package publish

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRenameNoReplace(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "stage")
	dst := filepath.Join(dir, "final")
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileStrict(filepath.Join(src, "f.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := RenameNoReplace(src, dst); err != nil {
		t.Fatalf("RenameNoReplace failed on non-existent target: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "f.txt")); err != nil {
		t.Fatalf("expected published file: %v", err)
	}

	// Second rename onto existing target must fail with ErrAlreadyExists and preserve dst.
	src2 := filepath.Join(dir, "stage2")
	if err := os.Mkdir(src2, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileStrict(filepath.Join(src2, "f.txt"), []byte("overwrite\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := RenameNoReplace(src2, dst)
	if !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("expected ErrAlreadyExists, got %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "f.txt"))
	if err != nil || string(got) != "hello\n" {
		t.Fatalf("existing destination was altered: %q err=%v", got, err)
	}
}

func TestConfinedRegularFileRejectsSymlinksAndTraversal(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "metadata"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "metadata", "ok.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linkdir")); err != nil {
		t.Fatal(err)
	}

	if _, _, err := ConfinedRegularFile(root, "metadata/ok.txt"); err != nil {
		t.Fatalf("expected metadata/ok.txt to pass, got %v", err)
	}
	for _, bad := range []string{"../escape", "/etc/passwd", "link.txt", "linkdir/secret.txt", "metadata"} {
		if _, _, err := ConfinedRegularFile(root, bad); err == nil {
			t.Fatalf("expected ConfinedRegularFile to reject %q", bad)
		}
	}
}
