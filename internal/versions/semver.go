// Package versions compares CLI and application releases.
package versions

import (
	"errors"
	"regexp"
	"strings"
)

// CompareSemver compares semantic versions without considering build metadata.
func CompareSemver(left, right string) (int, error) {
	if !semverPattern.MatchString(left) || !semverPattern.MatchString(right) {
		return 0, errors.New("invalid version for comparison")
	}
	leftCore, leftPre := semverParts(left)
	rightCore, rightPre := semverParts(right)
	for i := range leftCore {
		if compared := compareNumericStrings(leftCore[i], rightCore[i]); compared != 0 {
			return compared, nil
		}
	}
	if len(leftPre) == 0 && len(rightPre) == 0 {
		return 0, nil
	}
	if len(leftPre) == 0 {
		return 1, nil
	}
	if len(rightPre) == 0 {
		return -1, nil
	}
	for i := 0; i < len(leftPre) && i < len(rightPre); i++ {
		leftNumeric, rightNumeric := IsNumeric(leftPre[i]), IsNumeric(rightPre[i])
		switch {
		case leftNumeric && rightNumeric:
			if compared := compareNumericStrings(leftPre[i], rightPre[i]); compared != 0 {
				return compared, nil
			}
		case leftNumeric:
			return -1, nil
		case rightNumeric:
			return 1, nil
		default:
			if leftPre[i] < rightPre[i] {
				return -1, nil
			}
			if leftPre[i] > rightPre[i] {
				return 1, nil
			}
		}
	}
	if len(leftPre) < len(rightPre) {
		return -1, nil
	}
	if len(leftPre) > len(rightPre) {
		return 1, nil
	}
	return 0, nil
}

func semverParts(version string) ([]string, []string) {
	withoutBuild := strings.SplitN(version, "+", 2)[0]
	parts := strings.SplitN(withoutBuild, "-", 2)
	core := strings.Split(parts[0], ".")
	if len(parts) == 1 {
		return core, nil
	}
	return core, strings.Split(parts[1], ".")
}

// IsNumeric reports whether value contains one or more ASCII digits.
func IsNumeric(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func compareNumericStrings(left, right string) int {
	left = strings.TrimLeft(left, "0")
	right = strings.TrimLeft(right, "0")
	if left == "" {
		left = "0"
	}
	if right == "" {
		right = "0"
	}
	if len(left) < len(right) {
		return -1
	}
	if len(left) > len(right) {
		return 1
	}
	if left < right {
		return -1
	}
	if left > right {
		return 1
	}
	return 0
}

var semverPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

// ValidSemver reports whether the version matches the package version format.
func ValidSemver(value string) bool { return semverPattern.MatchString(value) }
