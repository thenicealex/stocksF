// Package update implements proxy-aware GitHub Releases update checking,
// SHA-256 verified DMG downloading, and atomic macOS .app self-replacement.
package update

import (
	"strconv"
	"strings"
)

// SemVer represents a parsed semantic version (major.minor.patch[-prerelease]).
type SemVer struct {
	Major int
	Minor int
	Patch int
	Pre   string
}

// ParseVersion parses a version string such as "v0.5.0", "0.5.0", or "0.6.0-rc.1".
func ParseVersion(raw string) (SemVer, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return SemVer{}, false
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	var pre string
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
		if pre == "" {
			return SemVer{}, false
		}
		for _, id := range strings.Split(pre, ".") {
			if id == "" {
				return SemVer{}, false
			}
		}
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return SemVer{}, false
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil || maj < 0 {
		return SemVer{}, false
	}
	min, err := strconv.Atoi(parts[1])
	if err != nil || min < 0 {
		return SemVer{}, false
	}
	patch := 0
	if len(parts) == 3 {
		patch, err = strconv.Atoi(parts[2])
		if err != nil || patch < 0 {
			return SemVer{}, false
		}
	}
	return SemVer{Major: maj, Minor: min, Patch: patch, Pre: pre}, true
}

// Compare returns -1 if a < b, 0 if a == b, and +1 if a > b.
// Stable releases rank higher than pre-releases of the same major.minor.patch.
func Compare(a, b SemVer) int {
	if a.Major != b.Major {
		return cmpInt(a.Major, b.Major)
	}
	if a.Minor != b.Minor {
		return cmpInt(a.Minor, b.Minor)
	}
	if a.Patch != b.Patch {
		return cmpInt(a.Patch, b.Patch)
	}
	switch {
	case a.Pre == b.Pre:
		return 0
	case a.Pre == "":
		return 1
	case b.Pre == "":
		return -1
	default:
		return comparePrerelease(a.Pre, b.Pre)
	}
}

// comparePrerelease compares two non-empty SemVer 2.0.0 pre-release strings
// according to SemVer 2.0.0 §11.4.
func comparePrerelease(a, b string) int {
	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	for i := 0; i < len(aParts) && i < len(bParts); i++ {
		if aParts[i] == bParts[i] {
			continue
		}
		aNum := isASCIIUint(aParts[i])
		bNum := isASCIIUint(bParts[i])
		switch {
		case aNum && bNum:
			if c := cmpDecimalString(aParts[i], bParts[i]); c != 0 {
				return c
			}
		case aNum:
			return -1
		case bNum:
			return 1
		default:
			return strings.Compare(aParts[i], bParts[i])
		}
	}
	if len(aParts) != len(bParts) {
		return cmpInt(len(aParts), len(bParts))
	}
	return 0
}

func isASCIIUint(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func cmpDecimalString(a, b string) int {
	a = strings.TrimLeft(a, "0")
	b = strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		return cmpInt(len(a), len(b))
	}
	return strings.Compare(a, b)
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	return 1
}

// IsNewer reports whether candidate is strictly newer than current.
func IsNewer(candidate, current string) bool {
	c, okC := ParseVersion(candidate)
	cur, okCur := ParseVersion(current)
	if !okC || !okCur {
		return false
	}
	return Compare(c, cur) > 0
}
