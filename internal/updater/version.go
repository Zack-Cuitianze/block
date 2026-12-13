package updater

import (
	"regexp"
	"strconv"
	"strings"
)

// devBuildVersion is the value BuildVersion keeps when no version is injected (go run / go test).
const devBuildVersion = "1.0.379"

// BuildVersion is injected at link time via -ldflags "-X block/internal/updater.BuildVersion=1.0.xxx".
var BuildVersion = devBuildVersion

// BuildChannel is injected at link time via -ldflags "-X block/internal/updater.BuildChannel=nightly|stable".
var BuildChannel = "stable"

// ReleaseChannel controls whether the updater follows stable or nightly releases.
type ReleaseChannel string

const (
	ReleaseStable  ReleaseChannel = "stable"
	ReleaseNightly ReleaseChannel = "nightly"
)

// NormalizeReleaseChannel normalizes persisted or build-time strings into ReleaseStable or ReleaseNightly.
func NormalizeReleaseChannel(raw string) ReleaseChannel {
	switch ReleaseChannel(strings.ToLower(strings.TrimSpace(raw))) {
	case ReleaseNightly:
		return ReleaseNightly
	default:
		return ReleaseStable
	}
}

// BuildReleaseChannel returns the release channel embedded into this binary at build time.
func BuildReleaseChannel() ReleaseChannel {
	return NormalizeReleaseChannel(BuildChannel)
}

// IsPackagedBuild reports whether the build script injected a real version.
func IsPackagedBuild() bool {
	return BuildVersion != devBuildVersion
}

// Semver represents a parsed major.minor.patch semantic version.
type Semver struct {
	Major int
	Minor int
	Patch int
}

var versionSuffixRe = regexp.MustCompile(`(?i)^[0-9a-z._-]+$`)

// ParseReleaseTag extracts the normalized "X.Y.Z" version, trimmed tag, and numeric Semver.
func ParseReleaseTag(raw string) (version string, tag string, sv Semver, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", Semver{}, false
	}
	// Reuse the original numeric substring. The common release tag has
	// no suffix and needs neither a regexp match nor a new string.
	ver := trimmed
	if ver[0] == 'v' || ver[0] == 'V' {
		ver = ver[1:]
	}
	ver, suffix, hasSuffix := strings.Cut(ver, "-")
	if hasSuffix && !versionSuffixRe.MatchString(suffix) {
		return "", "", Semver{}, false
	}
	major, rest, _ := strings.Cut(ver, ".")
	minor, patch, _ := strings.Cut(rest, ".")
	// Atoi also accepts a leading sign, which release numbers forbid.
	if major == "" || minor == "" || patch == "" || major[0] == '+' || minor[0] == '+' || patch[0] == '+' {
		return "", "", Semver{}, false
	}
	maj, err1 := strconv.Atoi(major)
	minV, err2 := strconv.Atoi(minor)
	pat, err3 := strconv.Atoi(patch)
	if err1 != nil || err2 != nil || err3 != nil {
		return "", "", Semver{}, false
	}
	return ver, trimmed, Semver{Major: maj, Minor: minV, Patch: pat}, true
}

// CurrentVersion returns the normalized running application version.
func CurrentVersion() string {
	if ver, _, _, ok := ParseReleaseTag(BuildVersion); ok {
		return ver
	}
	return "1.0.379"
}

// CompareVersion returns -1 if a < b, 0 if a == b, and +1 if a > b.
func CompareVersion(a, b string) int {
	_, _, left, okA := ParseReleaseTag(a)
	_, _, right, okB := ParseReleaseTag(b)
	if !okA && !okB {
		return 0
	}
	if !okA {
		return -1
	}
	if !okB {
		return 1
	}
	if left.Major != right.Major {
		if left.Major < right.Major {
			return -1
		}
		return 1
	}
	if left.Minor != right.Minor {
		if left.Minor < right.Minor {
			return -1
		}
		return 1
	}
	if left.Patch != right.Patch {
		if left.Patch < right.Patch {
			return -1
		}
		return 1
	}
	return 0
}
