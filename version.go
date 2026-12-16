package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

type versionConditionKind uint8

const (
	versionConditionNone versionConditionKind = iota
	versionConditionMajor
	versionConditionExact
)

type packageVersionCondition struct {
	Name      string
	Requested string
	Kind      versionConditionKind
	Major     string
}

type installRequest struct {
	Condition packageVersionCondition
	Alias     string
}

type resolvedPackageVersion struct {
	Attribute   string
	Revision    string
	Requested   string
	Version     string
	MainProgram string
	Fixed       bool
}

type fixedVersionCandidate struct {
	Name      string
	Version   string
	Revision  string
	Attribute string
	Source    string
}

func packageAttribute(name string, record packageRecord) string {
	if record.Attribute != "" {
		return record.Attribute
	}
	return name
}

func packageRecordPackageName(name string, record packageRecord) string {
	if record.PackageName != "" {
		return record.PackageName
	}
	return name
}

func packageRecordCondition(name string, record packageRecord) (packageVersionCondition, error) {
	if record.VersionSpec == "" {
		return packageVersionCondition{Name: name}, nil
	}
	packageName := record.PackageName
	if packageName == "" {
		packageName = name
	}
	return parsePackageVersionCondition(packageName + record.VersionSpec)
}

var (
	majorConditionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)
	exactConditionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	nixAttributePattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_'-]*$`)
)

const (
	legacyAarch64DarwinPackageSet = "legacyPackages.aarch64-darwin"
	knownNodejs221Revision        = "8a9a1e6369d83265d9a21dc62ced894b3e08edb4"
	knownNodejs224Revision        = "72a34294124e3cd4456561593ca31c92dfe2faa2"
	knownOlderPackageRevision     = "50ab793786d9de88ee30ec4e4c24fb4236fc2674"
)

// fixedVersionCatalog contains small, public nixpkgs history anchors. Every
// candidate is evaluated and compared before it can be returned.
var fixedVersionCatalog = []fixedVersionCandidate{
	{
		Name:      "nodejs",
		Version:   "22.1.0",
		Revision:  knownNodejs221Revision,
		Attribute: "nodejs_22",
		Source:    "https://github.com/NixOS/nixpkgs/blob/8a9a1e6369d83265d9a21dc62ced894b3e08edb4/pkgs/development/web/nodejs/v22.nix",
	},
	{
		Name:      "nodejs",
		Version:   "22.24.0",
		Revision:  knownNodejs224Revision,
		Attribute: "nodejs_22",
		Source:    "https://github.com/NixOS/nixpkgs/blob/72a34294124e3cd4456561593ca31c92dfe2faa2/pkgs/development/web/nodejs/v22.nix",
	},
	{
		Name:      "ripgrep",
		Version:   "14.1.1",
		Revision:  knownOlderPackageRevision,
		Attribute: "ripgrep",
		Source:    "https://github.com/NixOS/nixpkgs/blob/50ab793786d9de88ee30ec4e4c24fb4236fc2674/pkgs/by-name/ri/ripgrep/package.nix",
	},
	{
		Name:      "hello",
		Version:   "2.12.1",
		Revision:  knownOlderPackageRevision,
		Attribute: "hello",
		Source:    "https://github.com/NixOS/nixpkgs/blob/50ab793786d9de88ee30ec4e4c24fb4236fc2674/pkgs/by-name/he/hello/package.nix",
	},
}

func parsePackageVersionCondition(input string) (packageVersionCondition, error) {
	if strings.Count(input, "@") == 0 {
		if !validName(input) {
			return packageVersionCondition{}, fmt.Errorf("invalid package name: %q", input)
		}
		return packageVersionCondition{Name: input}, nil
	}
	if strings.Count(input, "@") != 1 {
		return packageVersionCondition{}, fmt.Errorf("version must use the form name@22 or name@22.1.0: %q", input)
	}
	parts := strings.SplitN(input, "@", 2)
	if !validName(parts[0]) {
		return packageVersionCondition{}, fmt.Errorf("invalid package name: %q", parts[0])
	}
	condition := packageVersionCondition{Name: parts[0], Requested: "@" + parts[1]}
	switch {
	case majorConditionPattern.MatchString(parts[1]):
		condition.Kind = versionConditionMajor
		condition.Major = parts[1]
	case exactConditionPattern.MatchString(parts[1]):
		condition.Kind = versionConditionExact
		condition.Major = strings.SplitN(parts[1], ".", 2)[0]
	default:
		return packageVersionCondition{}, fmt.Errorf("version must use the form @22 or @22.1.0: %q", input)
	}
	return condition, nil
}

func parsePackageVersionInputs(inputs []string) ([]packageVersionCondition, []error) {
	conditions := make([]packageVersionCondition, 0, len(inputs))
	failures := make([]error, 0)
	seen := make(map[string]packageVersionCondition)
	conflicted := make(map[string]bool)
	for _, input := range inputs {
		condition, err := parsePackageVersionCondition(input)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if previous, exists := seen[condition.Name]; exists {
			if previous.Requested != condition.Requested {
				if !conflicted[condition.Name] {
					failures = append(failures, fmt.Errorf("conflicting version conditions for package %s", condition.Name))
				}
				conflicted[condition.Name] = true
			}
			continue
		}
		seen[condition.Name] = condition
		conditions = append(conditions, condition)
	}
	if len(conflicted) == 0 {
		return conditions, failures
	}
	filtered := conditions[:0]
	for _, condition := range conditions {
		if !conflicted[condition.Name] {
			filtered = append(filtered, condition)
		}
	}
	return filtered, failures
}

func parseInstallRequests(args []string) ([]installRequest, []error) {
	requests := make([]installRequest, 0, len(args))
	failures := make([]error, 0)
	invalid := make(map[int]bool)
	fatalParse := false
	lastRequest := -1
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--as" {
			if lastRequest < 0 || i+1 >= len(args) || requests[lastRequest].Alias != "" {
				failures = append(failures, errors.New("--as NAME can be used only once after a package specifier"))
				fatalParse = true
				lastRequest = -1
				continue
			}
			i++
			alias := args[i]
			if !validName(alias) || alias == "mug" || alias == "nixmug" {
				failures = append(failures, fmt.Errorf("invalid or reserved alias: %q", alias))
				invalid[lastRequest] = true
				lastRequest = -1
				continue
			}
			requests[lastRequest].Alias = alias
			lastRequest = -1
			continue
		}
		condition, err := parsePackageVersionCondition(arg)
		if err != nil {
			failures = append(failures, err)
			lastRequest = -1
			continue
		}
		requests = append(requests, installRequest{Condition: condition})
		lastRequest = len(requests) - 1
	}
	if fatalParse {
		return nil, failures
	}

	filtered := make([]installRequest, 0, len(requests))
	seen := make(map[string]installRequest)
	conflicts := make(map[string]bool)
	for index, request := range requests {
		if invalid[index] {
			continue
		}
		condition := request.Condition
		if request.Alias != "" && condition.Kind == versionConditionNone {
			failures = append(failures, fmt.Errorf("an alias requires a version condition: %s", condition.Name))
			conflicts[installIdentity(request)] = true
			continue
		}
		identity := installIdentity(request)
		if previous, exists := seen[identity]; exists {
			if previous.Condition.Name != condition.Name || previous.Condition.Requested != condition.Requested || previous.Alias != request.Alias {
				if !conflicts[identity] {
					failures = append(failures, fmt.Errorf("conflicting conditions for managed name %s", identity))
				}
				conflicts[identity] = true
			}
			continue
		}
		seen[identity] = request
		filtered = append(filtered, request)
	}
	if len(conflicts) == 0 {
		return filtered, failures
	}
	result := filtered[:0]
	for _, request := range filtered {
		if !conflicts[installIdentity(request)] {
			result = append(result, request)
		}
	}
	return result, failures
}

// resolvePackageVersion is read-only: callers should update state only after it
// returns a complete matching result. An unversioned name never invokes Nix.
func resolvePackageVersion(ctx context.Context, nixBinary, latestRevision string, condition packageVersionCondition) (resolvedPackageVersion, error) {
	if condition.Kind == versionConditionNone {
		return resolvedPackageVersion{Attribute: condition.Name, Revision: latestRevision}, nil
	}
	if !validRevision(latestRevision) {
		return resolvedPackageVersion{}, errors.New("invalid latest nixpkgs revision")
	}
	if nixBinary == "" {
		nixBinary = "nix"
	}
	attributes := candidateAttributes(condition)
	for _, attribute := range attributes {
		version, available, err := evalPackageVersion(ctx, nixBinary, latestRevision, attribute)
		if err != nil {
			return resolvedPackageVersion{}, err
		}
		if !available || !condition.matches(version) {
			continue
		}
		mainProgram, err := evalMainProgram(ctx, nixBinary, latestRevision, attribute)
		if err != nil {
			return resolvedPackageVersion{}, err
		}
		return resolvedPackageVersion{
			Attribute: attribute, Revision: latestRevision, Requested: condition.Requested,
			Version: version, MainProgram: mainProgram, Fixed: condition.Kind == versionConditionExact,
		}, nil
	}

	if condition.Kind == versionConditionExact {
		for _, candidate := range fixedVersionCatalog {
			if candidate.Name != condition.Name || candidate.Version != strings.TrimPrefix(condition.Requested, "@") {
				continue
			}
			if !validRevision(candidate.Revision) || !validNixAttribute(candidate.Attribute) || candidate.Source == "" {
				return resolvedPackageVersion{}, errors.New("invalid fixed-version catalog entry")
			}
			version, available, err := evalPackageVersion(ctx, nixBinary, candidate.Revision, candidate.Attribute)
			if err != nil {
				return resolvedPackageVersion{}, err
			}
			if !available || version != candidate.Version || !condition.matches(version) {
				continue
			}
			mainProgram, err := evalMainProgram(ctx, nixBinary, candidate.Revision, candidate.Attribute)
			if err != nil {
				return resolvedPackageVersion{}, err
			}
			return resolvedPackageVersion{
				Attribute: candidate.Attribute, Revision: candidate.Revision, Requested: condition.Requested,
				Version: version, MainProgram: mainProgram, Fixed: true,
			}, nil
		}
	}
	return resolvedPackageVersion{}, fmt.Errorf("cannot find version %q in an available Nix attribute", condition.Requested)
}

func candidateAttributes(condition packageVersionCondition) []string {
	if condition.Kind == versionConditionNone {
		return []string{condition.Name}
	}
	attributes := []string{condition.Name + "_" + condition.Major, condition.Name}
	unique := make([]string, 0, len(attributes))
	seen := map[string]bool{}
	for _, attribute := range attributes {
		if !seen[attribute] && validNixAttribute(attribute) {
			unique = append(unique, attribute)
			seen[attribute] = true
		}
	}
	return unique
}

func (condition packageVersionCondition) matches(version string) bool {
	if !semverPattern.MatchString(version) {
		return false
	}
	switch condition.Kind {
	case versionConditionMajor:
		return strings.SplitN(version, ".", 2)[0] == condition.Major
	case versionConditionExact:
		return version == strings.TrimPrefix(condition.Requested, "@")
	default:
		return false
	}
}

func compareSemver(left, right string) (int, error) {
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
		leftNumeric, rightNumeric := isNumericIdentifier(leftPre[i]), isNumericIdentifier(rightPre[i])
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

func isNumericIdentifier(value string) bool {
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

func validNixAttribute(attribute string) bool {
	return nixAttributePattern.MatchString(attribute)
}

func evalPackageVersion(ctx context.Context, nixBinary, revision, attribute string) (string, bool, error) {
	value, missing, err := evalNixString(ctx, nixBinary, revision, attribute, "version")
	if err != nil {
		return "", false, err
	}
	if missing || !semverPattern.MatchString(value) {
		return "", false, nil
	}
	return value, true, nil
}

func evalMainProgram(ctx context.Context, nixBinary, revision, attribute string) (string, error) {
	value, _, err := evalNixString(ctx, nixBinary, revision, attribute, "meta.mainProgram")
	if err != nil {
		return "", err
	}
	if value != "" && !validCommand(value) {
		return "", fmt.Errorf("invalid meta.mainProgram for Nix attribute %s: %q", attribute, value)
	}
	return value, nil
}

func evalNixString(ctx context.Context, nixBinary, revision, attribute, field string) (string, bool, error) {
	if !validRevision(revision) {
		return "", false, fmt.Errorf("invalid nixpkgs revision: %q", revision)
	}
	if !validNixAttribute(attribute) {
		return "", false, fmt.Errorf("Nix attribute is not allowed: %q", attribute)
	}
	if field != "version" && field != "meta.mainProgram" {
		return "", false, errors.New("nix eval field is not allowed")
	}
	ref := "github:NixOS/nixpkgs/" + revision + "#" + legacyAarch64DarwinPackageSet + "." + attribute + "." + field
	cmd := exec.CommandContext(ctx, nixBinary, "eval", "--json", ref)
	cmd.Env = nixProcessEnvironment(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		if isMissingNixAttribute(stderr.String()) {
			return "", true, nil
		}
		return "", false, fmt.Errorf("nix eval %s failed: %w: %s", ref, err, strings.TrimSpace(stderr.String()))
	}
	var value *string
	decoder := json.NewDecoder(bytes.NewReader(output))
	if err := decoder.Decode(&value); err != nil {
		return "", false, fmt.Errorf("invalid JSON from nix eval %s: %w", ref, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return "", false, fmt.Errorf("nix eval %s returned trailing JSON data", ref)
		}
		return "", false, fmt.Errorf("invalid JSON from nix eval %s: %w", ref, err)
	}
	if value == nil {
		if field == "meta.mainProgram" {
			return "", false, nil
		}
		return "", false, fmt.Errorf("nix eval %s did not return a string", ref)
	}
	return *value, false, nil
}

func isMissingNixAttribute(message string) bool {
	message = strings.ToLower(message)
	return strings.Contains(message, "attribute ") &&
		(strings.Contains(message, " missing") || strings.Contains(message, " does not exist") || strings.Contains(message, " does not provide attribute"))
}
