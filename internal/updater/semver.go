package updater

import (
	"cmp"
	"strconv"
	"strings"
)

type semver struct {
	major, minor, patch int
	pre                 string
}

// ParseSemver parses a semantic version string (optional leading "v"/"V",
// optional "-prerelease" restricted to dot-separated [0-9A-Za-z-]+ identifiers,
// and optional "+build" restricted to dot-separated [0-9A-Za-z-]+ identifiers).
func ParseSemver(v string) (major, minor, patch int, prerelease string, ok bool) {
	sv, parsed := parseSemver(v)
	if !parsed {
		return 0, 0, 0, "", false
	}
	return sv.major, sv.minor, sv.patch, sv.pre, true
}

func parseSemver(raw string) (semver, bool) {
	s := strings.TrimSpace(raw)
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		s = s[1:]
	}
	s, build, hasBuild := strings.Cut(s, "+")
	if hasBuild && !isValidSemverIdentifiers(build) {
		return semver{}, false
	}
	core, pre, hasPre := strings.Cut(s, "-")
	if hasPre && !isValidSemverIdentifiers(pre) {
		return semver{}, false
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	maj, ok1 := parseNonNegInt(parts[0])
	minV, ok2 := parseNonNegInt(parts[1])
	pat, ok3 := parseNonNegInt(parts[2])
	if !ok1 || !ok2 || !ok3 {
		return semver{}, false
	}
	return semver{major: maj, minor: minV, patch: pat, pre: pre}, true
}

func isValidSemverIdentifiers(s string) bool {
	if s == "" {
		return false
	}
	for _, id := range strings.Split(s, ".") {
		if id == "" {
			return false
		}
		for i := 0; i < len(id); i++ {
			c := id[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

func parseNonNegInt(s string) (int, bool) {
	if s == "" || strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' }) {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// CompareSemver compares two semantic version strings (optional leading "v",
// optional "-prerelease" and "+build" suffixes). It returns -1 if current < latest,
// 1 if current > latest, and 0 if equal or if either string is unparseable.
func CompareSemver(current, latest string) int {
	cur, okCur := parseSemver(current)
	lat, okLat := parseSemver(latest)
	if !okCur || !okLat {
		return 0
	}
	if c := cmp.Or(cmp.Compare(cur.major, lat.major), cmp.Compare(cur.minor, lat.minor), cmp.Compare(cur.patch, lat.patch)); c != 0 {
		return c
	}
	if cur.pre == lat.pre {
		return 0
	}
	if cur.pre == "" {
		return 1
	}
	if lat.pre == "" {
		return -1
	}
	return comparePrerelease(cur.pre, lat.pre)
}

func comparePrerelease(a, b string) int {
	ap, bp := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(ap), len(bp)) {
		an, aNum := parseNonNegInt(ap[i])
		bn, bNum := parseNonNegInt(bp[i])
		if aNum && bNum {
			if c := cmp.Compare(an, bn); c != 0 {
				return c
			}
		} else if aNum != bNum {
			if aNum {
				return -1
			}
			return 1
		} else if c := cmp.Compare(ap[i], bp[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(ap), len(bp))
}
