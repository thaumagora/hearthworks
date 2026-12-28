package buildinfo

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
)

const (
	AppName    = "hearthworks-image"
	AppVersion = "0.2.0"
)

// These variables may be stamped at build time via -ldflags -X.
var (
	vcsRevision = ""
	vcsDirty    = ""
	buildMode   = ""
)

// Info describes the application version and embedded VCS build provenance.
type Info struct {
	AppName       string `json:"app_name"`
	AppVersion    string `json:"app_version"`
	Revision      string `json:"revision"`
	Dirty         bool   `json:"dirty"`
	Stamped       bool   `json:"stamped"`
	TrustedBuild  bool   `json:"trusted_build"`
	BuildMode     string `json:"build_mode"`
	BuildIdentity string `json:"build_identity"`
	GoVersion     string `json:"go_version"`
	GOOS          string `json:"goos"`
	GOARCH        string `json:"goarch"`
}

// Current returns the resolved build provenance for the running binary.
func Current() Info {
	vcsSettings := map[string]string{}
	goVer := runtime.Version()
	if bi, ok := debug.ReadBuildInfo(); ok {
		if bi.GoVersion != "" {
			goVer = bi.GoVersion
		}
		for _, s := range bi.Settings {
			vcsSettings[s.Key] = s.Value
		}
	}
	return Resolve(vcsRevision, vcsDirty, buildMode, goVer, runtime.GOOS, runtime.GOARCH, vcsSettings)
}

// Resolve computes deterministic, reproducible build provenance from explicit
// link-time stamps and optional Go debug.BuildInfo VCS settings.
func Resolve(rev, dirtyStr, mode, goVersion, goos, goarch string, vcsSettings map[string]string) Info {
	rev = strings.TrimSpace(rev)
	dirtyStr = strings.TrimSpace(strings.ToLower(dirtyStr))
	mode = strings.TrimSpace(strings.ToLower(mode))

	if rev == "" && vcsSettings != nil {
		rev = strings.TrimSpace(vcsSettings["vcs.revision"])
	}
	if dirtyStr == "" && vcsSettings != nil {
		dirtyStr = strings.TrimSpace(strings.ToLower(vcsSettings["vcs.modified"]))
	}

	dirty := false
	switch dirtyStr {
	case "true", "1", "yes":
		dirty = true
	case "false", "0", "no":
		dirty = false
	case "":
		// Unknown dirty state when unstamped is treated as untrusted below.
	default:
		dirty = true
	}

	validRev := IsValidCommitHash(rev)
	stamped := validRev && (dirtyStr == "true" || dirtyStr == "false" || dirtyStr == "1" || dirtyStr == "0" || dirtyStr == "yes" || dirtyStr == "no")
	if !validRev {
		rev = "unstamped"
		stamped = false
	} else {
		rev = strings.ToLower(rev)
	}

	if mode == "" {
		if stamped && !dirty {
			mode = "vcs"
		} else {
			mode = "dev"
		}
	}

	trusted := stamped && !dirty && mode != "dev"

	var identity string
	if !validRev {
		identity = fmt.Sprintf("%s+unstamped", AppVersion)
	} else {
		shortRev := rev
		if len(shortRev) > 12 {
			shortRev = shortRev[:12]
		}
		if dirty {
			identity = fmt.Sprintf("%s+%s-dirty", AppVersion, shortRev)
		} else if mode == "dev" {
			identity = fmt.Sprintf("%s+%s-dev", AppVersion, shortRev)
		} else {
			identity = fmt.Sprintf("%s+%s", AppVersion, shortRev)
		}
	}

	return Info{
		AppName:       AppName,
		AppVersion:    AppVersion,
		Revision:      rev,
		Dirty:         dirty,
		Stamped:       stamped,
		TrustedBuild:  trusted,
		BuildMode:     mode,
		BuildIdentity: identity,
		GoVersion:     goVersion,
		GOOS:          goos,
		GOARCH:        goarch,
	}
}

// IsValidCommitHash reports whether s is a full 40-character SHA-1 or
// 64-character SHA-256 hexadecimal Git commit identifier.
func IsValidCommitHash(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// IsValidCommitRef reports whether s is a valid full 40- or 64-character
// hexadecimal Git commit identifier with an optional "-dirty" suffix.
func IsValidCommitRef(s string) bool {
	trimmed := strings.TrimSuffix(s, "-dirty")
	return IsValidCommitHash(trimmed)
}

// FormatHuman renders the build provenance for the `version` subcommand.
func (i Info) FormatHuman() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", i.AppName, i.AppVersion)
	fmt.Fprintf(&b, "build_identity: %s\n", i.BuildIdentity)
	fmt.Fprintf(&b, "revision: %s\n", i.Revision)
	fmt.Fprintf(&b, "dirty: %t\n", i.Dirty)
	fmt.Fprintf(&b, "stamped: %t\n", i.Stamped)
	fmt.Fprintf(&b, "trusted_build: %t\n", i.TrustedBuild)
	fmt.Fprintf(&b, "build_mode: %s\n", i.BuildMode)
	fmt.Fprintf(&b, "go_version: %s\n", i.GoVersion)
	fmt.Fprintf(&b, "platform: %s/%s\n", i.GOOS, i.GOARCH)
	return b.String()
}
