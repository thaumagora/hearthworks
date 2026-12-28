package buildinfo

import (
	"strings"
	"testing"
)

func TestIsValidCommitHashAndRef(t *testing.T) {
	sha1 := "0123456789abcdef0123456789abcdef01234567"
	sha256 := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	if !IsValidCommitHash(sha1) {
		t.Fatalf("expected 40-char SHA-1 to be valid")
	}
	if !IsValidCommitHash(sha256) {
		t.Fatalf("expected 64-char SHA-256 to be valid")
	}
	if !IsValidCommitRef(sha256 + "-dirty") {
		t.Fatalf("expected 64-char SHA-256 with -dirty to be valid commit ref")
	}
	for _, bad := range []string{"", "abc123", sha1 + "0", sha256 + "0", strings.Repeat("g", 64), sha256 + "-dirty"} {
		if IsValidCommitHash(bad) {
			t.Fatalf("expected %q to be invalid commit hash", bad)
		}
	}
}

func TestResolveProvenanceStates(t *testing.T) {
	sha256Rev := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	t.Run("clean release SHA-256 build is trusted", func(t *testing.T) {
		info := Resolve(sha256Rev, "false", "release", "go1.26.1", "linux", "amd64", nil)
		if !info.TrustedBuild || !info.Stamped || info.Dirty {
			t.Fatalf("unexpected provenance: %+v", info)
		}
		if info.Revision != sha256Rev {
			t.Fatalf("got revision %q, want %q", info.Revision, sha256Rev)
		}
		if info.BuildIdentity != AppVersion+"+0123456789ab" {
			t.Fatalf("unexpected build identity: %q", info.BuildIdentity)
		}
	})

	t.Run("dirty build is untrusted", func(t *testing.T) {
		info := Resolve(sha256Rev, "true", "dev", "go1.26.1", "linux", "amd64", nil)
		if info.TrustedBuild || !info.Dirty || !info.Stamped {
			t.Fatalf("unexpected provenance: %+v", info)
		}
		if info.BuildIdentity != AppVersion+"+0123456789ab-dirty" {
			t.Fatalf("unexpected build identity: %q", info.BuildIdentity)
		}
	})

	t.Run("dev mode build even with clean commit is untrusted", func(t *testing.T) {
		info := Resolve(sha256Rev, "false", "dev", "go1.26.1", "linux", "amd64", nil)
		if info.TrustedBuild || info.Dirty || !info.Stamped {
			t.Fatalf("unexpected provenance: %+v", info)
		}
		if info.BuildIdentity != AppVersion+"+0123456789ab-dev" {
			t.Fatalf("unexpected build identity: %q", info.BuildIdentity)
		}
	})

	t.Run("unstamped build is untrusted", func(t *testing.T) {
		info := Resolve("", "", "", "go1.26.1", "linux", "amd64", nil)
		if info.TrustedBuild || info.Stamped || info.Revision != "unstamped" {
			t.Fatalf("unexpected provenance: %+v", info)
		}
		if info.BuildIdentity != AppVersion+"+unstamped" {
			t.Fatalf("unexpected build identity: %q", info.BuildIdentity)
		}
	})

	t.Run("falls back to Go debug BuildInfo VCS settings", func(t *testing.T) {
		info := Resolve("", "", "", "go1.26.1", "linux", "amd64", map[string]string{
			"vcs.revision": sha256Rev,
			"vcs.modified": "false",
		})
		if !info.TrustedBuild || !info.Stamped || info.Dirty || info.Revision != sha256Rev {
			t.Fatalf("unexpected provenance from vcs settings: %+v", info)
		}
	})

	t.Run("FormatHuman includes key fields", func(t *testing.T) {
		info := Resolve(sha256Rev, "false", "release", "go1.26.1", "linux", "amd64", nil)
		text := info.FormatHuman()
		for _, want := range []string{AppName, AppVersion, sha256Rev, "trusted_build: true", "dirty: false", "go1.26.1"} {
			if !strings.Contains(text, want) {
				t.Fatalf("FormatHuman missing %q in:\n%s", want, text)
			}
		}
	})
}
