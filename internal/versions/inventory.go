package versions

import "strings"

// UpdateStatus compares a release to the installed version, using a build number to break ties.
func UpdateStatus(installed, installedBuild, version, build string) string {
	cmp, ok := Compare(version, installed)
	if ok && cmp == 0 && build != "" && installedBuild != "" {
		cmp, ok = Compare(build, installedBuild)
	}
	switch {
	case !ok:
		return "unknown"
	case cmp > 0:
		return "available"
	case cmp < 0:
		return "ahead"
	default:
		return "current"
	}
}

// Compare returns the ordering and whether the versions can be compared safely.
// Avoid guessing the order of arbitrary labels or package-specific suffixes.
func Compare(a, b string) (int, bool) {
	a, b = strings.TrimPrefix(a, "v"), strings.TrimPrefix(b, "v")
	if a == "" || b == "" || a == "latest" || b == "latest" || len(a) > 128 || len(b) > 128 {
		return 0, false
	}
	if a == b {
		return 0, true
	}
	if c, err := CompareSemver(a, b); err == nil {
		return c, true
	}
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for _, parts := range [][]string{x, y} {
		for _, v := range parts {
			if !IsNumeric(v) {
				return 0, false
			}
		}
	}
	for len(x) < len(y) {
		x = append(x, "0")
	}
	for len(y) < len(x) {
		y = append(y, "0")
	}
	for i := range x {
		if c := compareNumericStrings(x[i], y[i]); c != 0 {
			return c, true
		}
	}
	return 0, true
}
