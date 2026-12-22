package domain

import (
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"
)

// A release's version is a semver string the publisher carries
// (docs/2026-10-10-design-application.md §4): "1.2.0", "0.1.0-dev.17", with no leading
// "v" and no build metadata. The node never assigns one; it checks the
// rules at publish (usecase.Build). The helpers wrap golang.org/x/mod/semver,
// which wants the leading "v".

// IsValidVersion reports whether v is a full semver version
// (MAJOR.MINOR.PATCH with an optional prerelease), written without a
// leading "v" and without build metadata.
func IsValidVersion(v string) bool {
	if v == "" || strings.HasPrefix(v, "v") {
		return false
	}
	sv := "v" + v
	return semver.IsValid(sv) && semver.Canonical(sv) == sv
}

// ParseVersion is IsValidVersion as an error: req.invalid.params on the
// field version when v is not one.
func ParseVersion(v string) error {
	if IsValidVersion(v) {
		return nil
	}
	return Invalid("invalid version", FieldDetail("version", "format.semver",
		fmt.Sprintf("%q is not a semver version (MAJOR.MINOR.PATCH, an optional -prerelease, no leading v)", v)))
}

// CompareVersions is -1, 0 or +1 as a is below, equal to or above b in
// semver precedence. Both must be valid (IsValidVersion); an invalid one
// sorts below every valid one.
func CompareVersions(a, b string) int { return semver.Compare("v"+a, "v"+b) }

// VersionMajor is v's major number (0 for an invalid v).
func VersionMajor(v string) int { return versionPart(v, 0) }

// VersionMinor is v's minor number (0 for an invalid v).
func VersionMinor(v string) int { return versionPart(v, 1) }

func versionPart(v string, i int) int {
	if !IsValidVersion(v) {
		return 0
	}
	core := strings.TrimPrefix(semver.Canonical("v"+v), "v")
	if p := semver.Prerelease("v" + v); p != "" {
		core = strings.TrimSuffix(core, p)
	}
	parts := strings.SplitN(core, ".", 3)
	n, _ := strconv.Atoi(parts[i])
	return n
}

// SameVersionLine reports whether a and b are in one compatibility line:
// the same major, or below 1.0 the same major.minor. Within a line the
// contract may not change (docs/2026-10-10-design-application.md §4).
func SameVersionLine(a, b string) bool {
	if VersionMajor(a) != VersionMajor(b) {
		return false
	}
	return VersionMajor(a) > 0 || VersionMinor(a) == VersionMinor(b)
}

// NextVersionLine is the lowest version of the line after v's: the next
// major, or below 1.0 the next minor ("1.4.2" -> "2.0.0", "0.3.9" ->
// "0.4.0"). It is what a contract change must raise to.
func NextVersionLine(v string) string {
	if major := VersionMajor(v); major > 0 {
		return fmt.Sprintf("%d.0.0", major+1)
	}
	return fmt.Sprintf("0.%d.0", VersionMinor(v)+1)
}

// devPrerelease is the prerelease prefix of a disposable build.
const devPrerelease = "-dev."

// DevVersion is the n-th disposable prerelease on base: "<base>-dev.<n>".
func DevVersion(base string, n int) string { return base + devPrerelease + strconv.Itoa(n) }

// IsDevVersion reports whether v is a disposable prerelease
// "<base>-dev.<n>" (base a release version with no prerelease, n a
// positive integer) and returns its parts.
func IsDevVersion(v string) (base string, n int, ok bool) {
	i := strings.Index(v, devPrerelease)
	if i < 0 || !IsValidVersion(v) {
		return "", 0, false
	}
	base, num := v[:i], v[i+len(devPrerelease):]
	if !IsValidVersion(base) || semver.Prerelease("v"+base) != "" {
		return "", 0, false
	}
	if num == "" || num[0] == '0' || strings.Trim(num, "0123456789") != "" {
		return "", 0, false
	}
	n, err := strconv.Atoi(num)
	if err != nil {
		return "", 0, false
	}
	return base, n, true
}
