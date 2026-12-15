package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const versionTestLatestRevision = "72a34294124e3cd4456561593ca31c92dfe2faa2"

type fakeNixResult struct {
	json     string
	stderr   string
	exitCode int
}

func newVersionFakeNix(t *testing.T, results map[string]fakeNixResult) (string, string) {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "nix")
	log := filepath.Join(root, "calls.log")
	var script strings.Builder
	script.WriteString("#!/bin/sh\n")
	script.WriteString(`if [ "$1" != "eval" ] || [ "$2" != "--json" ]; then exit 90; fi` + "\n")
	script.WriteString("printf '%s\\n' \"$3\" >> " + shellQuote(log) + "\n")
	script.WriteString("case \"$3\" in\n")
	for query, result := range results {
		script.WriteString(shellQuote(query) + ")\n")
		if result.stderr != "" {
			script.WriteString("printf '%s\\n' " + shellQuote(result.stderr) + " >&2\n")
		}
		if result.json != "" {
			script.WriteString("printf '%s\\n' " + shellQuote(result.json) + "\n")
		}
		if result.exitCode == 0 {
			script.WriteString("exit 0\n;;\n")
		} else {
			script.WriteString(fmt.Sprintf("exit %d\n;;\n", result.exitCode))
		}
	}
	script.WriteString(`*) printf '%s\n' "error: attribute '$3' missing" >&2; exit 1 ;;` + "\n")
	script.WriteString("esac\n")
	if err := os.WriteFile(bin, []byte(script.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func versionQuery(revision, attribute, field string) string {
	return "github:NixOS/nixpkgs/" + revision + "#" + legacyAarch64DarwinPackageSet + "." + attribute + "." + field
}

func readVersionCalls(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	return lines
}

func TestParsePackageVersionCondition(t *testing.T) {
	tests := []struct {
		input string
		want  packageVersionCondition
	}{
		{input: "nodejs", want: packageVersionCondition{Name: "nodejs"}},
		{input: "nodejs@22", want: packageVersionCondition{Name: "nodejs", Requested: "@22", Kind: versionConditionMajor, Major: "22"}},
		{input: "nodejs@22.1.0", want: packageVersionCondition{Name: "nodejs", Requested: "@22.1.0", Kind: versionConditionExact, Major: "22"}},
		{input: "ripgrep@14", want: packageVersionCondition{Name: "ripgrep", Requested: "@14", Kind: versionConditionMajor, Major: "14"}},
		{input: "tool@0", want: packageVersionCondition{Name: "tool", Requested: "@0", Kind: versionConditionMajor, Major: "0"}},
	}
	for _, test := range tests {
		got, err := parsePackageVersionCondition(test.input)
		if err != nil || got != test.want {
			t.Errorf("parsePackageVersionCondition(%q) = %#v, %v; want %#v", test.input, got, err, test.want)
		}
	}
}

func TestParsePackageVersionConditionRejectsMalformedInput(t *testing.T) {
	for _, input := range []string{"", "nodejs@", "nodejs@x", "nodejs@22.1", "nodejs@22.1.0.1", "nodejs@@22", "nodejs;abort()@22", "nodejs.version@22", "nodejs@022", "nodejs@22.01.0"} {
		if got, err := parsePackageVersionCondition(input); err == nil {
			t.Errorf("parsePackageVersionCondition(%q) = %#v, want error", input, got)
		}
	}
}

func TestUnversionedConditionDoesNotEvaluateNix(t *testing.T) {
	bin, log := newVersionFakeNix(t, nil)
	condition, err := parsePackageVersionCondition("ripgrep")
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolvePackageVersion(context.Background(), bin, "", condition)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attribute != "ripgrep" || got.Revision != "" || got.Version != "" || got.Requested != "" {
		t.Fatalf("unversioned result = %#v", got)
	}
	if calls := readVersionCalls(t, log); len(calls) != 0 {
		t.Fatalf("unversioned request ran nix eval: %v", calls)
	}
}

func TestMajorConditionResolvesCurrentVersionedAttribute(t *testing.T) {
	results := map[string]fakeNixResult{
		versionQuery(versionTestLatestRevision, "nodejs_22", "version"):          {json: `"22.24.0"`},
		versionQuery(versionTestLatestRevision, "nodejs_22", "meta.mainProgram"): {json: `"node"`},
	}
	bin, _ := newVersionFakeNix(t, results)
	condition, _ := parsePackageVersionCondition("nodejs@22")
	got, err := resolvePackageVersion(context.Background(), bin, versionTestLatestRevision, condition)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attribute != "nodejs_22" || got.Revision != versionTestLatestRevision || got.Version != "22.24.0" || got.MainProgram != "node" || got.Fixed {
		t.Fatalf("resolved major condition = %#v", got)
	}
}

func TestMajorConditionFallsBackToCurrentUnversionedAttribute(t *testing.T) {
	results := map[string]fakeNixResult{
		versionQuery(versionTestLatestRevision, "nodejs", "version"):          {json: `"22.23.0"`},
		versionQuery(versionTestLatestRevision, "nodejs", "meta.mainProgram"): {json: `"node"`},
	}
	bin, log := newVersionFakeNix(t, results)
	condition, _ := parsePackageVersionCondition("nodejs@22")
	got, err := resolvePackageVersion(context.Background(), bin, versionTestLatestRevision, condition)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attribute != "nodejs" || got.Version != "22.23.0" || got.MainProgram != "node" {
		t.Fatalf("resolved unversioned attribute = %#v", got)
	}
	calls := readVersionCalls(t, log)
	if len(calls) != 3 || calls[0] != versionQuery(versionTestLatestRevision, "nodejs_22", "version") {
		t.Fatalf("versioned attribute should be checked before fallback: %v", calls)
	}
}

func TestExactConditionUsesCatalogOnlyAfterStrictCurrentMismatch(t *testing.T) {
	results := map[string]fakeNixResult{
		versionQuery(versionTestLatestRevision, "nodejs_22", "version"):       {json: `"22.24.0"`},
		versionQuery(versionTestLatestRevision, "nodejs", "version"):          {json: `"24.15.0"`},
		versionQuery(knownNodejs221Revision, "nodejs_22", "version"):          {json: `"22.1.0"`},
		versionQuery(knownNodejs221Revision, "nodejs_22", "meta.mainProgram"): {json: `"node"`},
	}
	bin, log := newVersionFakeNix(t, results)
	condition, _ := parsePackageVersionCondition("nodejs@22.1.0")
	got, err := resolvePackageVersion(context.Background(), bin, versionTestLatestRevision, condition)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attribute != "nodejs_22" || got.Revision != knownNodejs221Revision || got.Version != "22.1.0" || got.MainProgram != "node" || !got.Fixed {
		t.Fatalf("resolved exact condition = %#v", got)
	}
	wantHistoricalQuery := versionQuery(knownNodejs221Revision, "nodejs_22", "version")
	if !contains(readVersionCalls(t, log), wantHistoricalQuery) {
		t.Fatalf("historical catalog candidate was not evaluated; calls=%v", readVersionCalls(t, log))
	}
}

func TestExactConditionCanMatchCurrentAttribute(t *testing.T) {
	results := map[string]fakeNixResult{
		versionQuery(versionTestLatestRevision, "nodejs_22", "version"):          {json: `"22.24.0"`},
		versionQuery(versionTestLatestRevision, "nodejs_22", "meta.mainProgram"): {json: `"node"`},
	}
	bin, log := newVersionFakeNix(t, results)
	condition, _ := parsePackageVersionCondition("nodejs@22.24.0")
	got, err := resolvePackageVersion(context.Background(), bin, versionTestLatestRevision, condition)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != versionTestLatestRevision || got.Version != "22.24.0" || !got.Fixed {
		t.Fatalf("resolved current exact condition = %#v", got)
	}
	if calls := readVersionCalls(t, log); len(calls) != 2 {
		t.Fatalf("catalog was unnecessarily evaluated after exact current match: %v", calls)
	}
}

func TestExactConditionCanResolvePublicHistoricalCandidate(t *testing.T) {
	otherLatestRevision := "0123456789abcdef0123456789abcdef01234567"
	results := map[string]fakeNixResult{
		versionQuery(knownNodejs224Revision, "nodejs_22", "version"):          {json: `"22.24.0"`},
		versionQuery(knownNodejs224Revision, "nodejs_22", "meta.mainProgram"): {json: `"node"`},
	}
	bin, _ := newVersionFakeNix(t, results)
	condition, _ := parsePackageVersionCondition("nodejs@22.24.0")
	got, err := resolvePackageVersion(context.Background(), bin, otherLatestRevision, condition)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != knownNodejs224Revision || got.Attribute != "nodejs_22" || got.Version != "22.24.0" || got.MainProgram != "node" || !got.Fixed {
		t.Fatalf("resolved historical catalog condition = %#v", got)
	}
}

func TestVersionMismatchDoesNotSubstituteNearestPackage(t *testing.T) {
	results := map[string]fakeNixResult{
		versionQuery(versionTestLatestRevision, "nodejs_22", "version"): {json: `"22.1.0"`},
		versionQuery(versionTestLatestRevision, "nodejs", "version"):    {json: `"24.15.0"`},
	}
	bin, _ := newVersionFakeNix(t, results)
	condition, _ := parsePackageVersionCondition("nodejs@22.1.1")
	got, err := resolvePackageVersion(context.Background(), bin, versionTestLatestRevision, condition)
	if err == nil || got != (resolvedPackageVersion{}) {
		t.Fatalf("mismatched exact request resolved to %#v, err=%v", got, err)
	}
}

func TestCatalogCandidateMustMatchItsRecordedVersion(t *testing.T) {
	results := map[string]fakeNixResult{
		versionQuery(versionTestLatestRevision, "nodejs_22", "version"): {json: `"22.24.0"`},
		versionQuery(versionTestLatestRevision, "nodejs", "version"):    {json: `"24.15.0"`},
		versionQuery(knownNodejs221Revision, "nodejs_22", "version"):    {json: `"22.1.1"`},
	}
	bin, _ := newVersionFakeNix(t, results)
	condition, _ := parsePackageVersionCondition("nodejs@22.1.0")
	got, err := resolvePackageVersion(context.Background(), bin, versionTestLatestRevision, condition)
	if err == nil || got != (resolvedPackageVersion{}) {
		t.Fatalf("catalog mismatch resolved to %#v, err=%v", got, err)
	}
}

func TestNixFailureDoesNotFallBackToHistoricalCatalog(t *testing.T) {
	results := map[string]fakeNixResult{
		versionQuery(versionTestLatestRevision, "nodejs_22", "version"): {
			stderr:   "error: cannot fetch nixpkgs metadata",
			exitCode: 1,
		},
	}
	bin, log := newVersionFakeNix(t, results)
	condition, _ := parsePackageVersionCondition("nodejs@22.1.0")
	got, err := resolvePackageVersion(context.Background(), bin, versionTestLatestRevision, condition)
	if err == nil || got != (resolvedPackageVersion{}) {
		t.Fatalf("Nix evaluation failure resolved to %#v, err=%v", got, err)
	}
	if calls := readVersionCalls(t, log); len(calls) != 1 {
		t.Fatalf("Nix failure should stop resolution without a catalog fallback: %v", calls)
	}
}

func TestMajorMismatchDoesNotFallBackToAnotherSeries(t *testing.T) {
	results := map[string]fakeNixResult{
		versionQuery(versionTestLatestRevision, "nodejs_22", "version"): {json: `"23.1.0"`},
		versionQuery(versionTestLatestRevision, "nodejs", "version"):    {json: `"24.15.0"`},
	}
	bin, _ := newVersionFakeNix(t, results)
	condition, _ := parsePackageVersionCondition("nodejs@22")
	got, err := resolvePackageVersion(context.Background(), bin, versionTestLatestRevision, condition)
	if err == nil || got != (resolvedPackageVersion{}) {
		t.Fatalf("mismatched major request resolved to %#v, err=%v", got, err)
	}
}

func TestNixEvaluationOnlyAcceptsValidatedAttributeAndKnownFields(t *testing.T) {
	bin, log := newVersionFakeNix(t, nil)
	if _, _, err := evalNixString(context.Background(), bin, versionTestLatestRevision, "nodejs;builtins.abort()", "version"); err == nil {
		t.Fatal("unsafe attribute was accepted")
	}
	if _, _, err := evalNixString(context.Background(), bin, versionTestLatestRevision, "nodejs", "builtins.abort()"); err == nil {
		t.Fatal("unapproved Nix field was accepted")
	}
	if calls := readVersionCalls(t, log); len(calls) != 0 {
		t.Fatalf("validation failure invoked fake nix: %v", calls)
	}
}

func TestMainProgramCanBeAbsentWithoutLosingVersionMatch(t *testing.T) {
	results := map[string]fakeNixResult{
		versionQuery(versionTestLatestRevision, "ripgrep_14", "version"): {json: `"14.1.0"`},
		versionQuery(versionTestLatestRevision, "ripgrep_14", "meta.mainProgram"): {
			stderr:   "error: attribute 'mainProgram' missing",
			exitCode: 1,
		},
	}
	bin, _ := newVersionFakeNix(t, results)
	condition, _ := parsePackageVersionCondition("ripgrep@14")
	got, err := resolvePackageVersion(context.Background(), bin, versionTestLatestRevision, condition)
	if err != nil || got.Version != "14.1.0" || got.MainProgram != "" {
		t.Fatalf("missing optional mainProgram = %#v, %v", got, err)
	}
}

func TestFixedCatalogHasPrimarySourcesAndStrictEntries(t *testing.T) {
	for _, candidate := range fixedVersionCatalog {
		if candidate.Name == "" || candidate.Version == "" || !validRevision(candidate.Revision) || !validNixAttribute(candidate.Attribute) || !strings.HasPrefix(candidate.Source, "https://github.com/NixOS/nixpkgs/blob/") {
			t.Errorf("invalid fixed version catalog entry: %#v", candidate)
		}
	}
}

func TestHistoricalCatalogEntriesAreMatchedAtTheirPinnedSources(t *testing.T) {
	for _, test := range []struct {
		input, attribute, version, command string
	}{
		{"ripgrep@14.1.1", "ripgrep", "14.1.1", "rg"},
		{"hello@2.12.1", "hello", "2.12.1", "hello"},
	} {
		condition, err := parsePackageVersionCondition(test.input)
		if err != nil {
			t.Fatal(err)
		}
		results := map[string]fakeNixResult{
			versionQuery(knownOlderPackageRevision, test.attribute, "version"):          {json: `"` + test.version + `"`},
			versionQuery(knownOlderPackageRevision, test.attribute, "meta.mainProgram"): {json: `"` + test.command + `"`},
		}
		bin, _ := newVersionFakeNix(t, results)
		got, err := resolvePackageVersion(context.Background(), bin, versionTestLatestRevision, condition)
		if err != nil || got.Revision != knownOlderPackageRevision || got.Attribute != test.attribute || got.Version != test.version || got.MainProgram != test.command || !got.Fixed {
			t.Errorf("resolve %s = %#v, %v", test.input, got, err)
		}
	}
}

func TestVersionedInstallStoresRequestedAndResolvedVersions(t *testing.T) {
	h := newMugHarness(t)
	project, _ := newProjectDirs(t)
	code, _, stderr := h.invoke(t, project, "install", "nodejs@22")
	if code != 0 {
		t.Fatalf("versioned install failed (%d): %s", code, stderr)
	}
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	state, err := loadState(paths)
	if err != nil {
		t.Fatal(err)
	}
	record := state.Packages["nodejs"]
	if record.VersionSpec != "@22" || record.ResolvedVersion != "22.24.0" || record.Attribute != "nodejs_22" || record.MainProgram != "node" {
		t.Fatalf("version metadata = %#v", record)
	}
	if len(record.Commands) != 3 || !contains(record.Commands, "node") || !contains(record.Commands, "npm") || !contains(record.Commands, "npx") {
		t.Fatalf("published package commands = %v", record.Commands)
	}
	code, stdout, stderr := h.invoke(t, project, "list")
	if code != 0 || !strings.Contains(stdout, "@22") || !strings.Contains(stdout, "22.24.0") || stderr != "" {
		t.Fatalf("list version details = (%d, %q, %q)", code, stdout, stderr)
	}
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	code, _, stderr = h.invoke(t, project, "upgrade", "nodejs")
	if code != 0 {
		t.Fatalf("upgrade range failed (%d): %s", code, stderr)
	}
	state, err = loadState(paths)
	if err != nil || state.Packages["nodejs"].Revision != revTwo || state.Packages["nodejs"].ResolvedVersion != "22.24.0" {
		t.Fatalf("upgraded record = %#v, %v", state.Packages["nodejs"], err)
	}
	assertFakeNixOnly(t, h)
}

func TestExactVersionUsesCatalogAndUpgradeSkipsPin(t *testing.T) {
	h := newMugHarness(t)
	project, _ := newProjectDirs(t)
	code, _, stderr := h.invoke(t, project, "install", "nodejs@22.1.0")
	if code != 0 {
		t.Fatalf("exact install failed (%d): %s", code, stderr)
	}
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	state, err := loadState(paths)
	if err != nil {
		t.Fatal(err)
	}
	record := state.Packages["nodejs"]
	if record.VersionSpec != "@22.1.0" || record.ResolvedVersion != "22.1.0" || record.Revision != knownNodejs221Revision || record.Attribute != "nodejs_22" {
		t.Fatalf("fixed version record = %#v", record)
	}
	before, err := os.ReadFile(h.logFile)
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := h.invoke(t, project, "upgrade", "nodejs")
	after, readErr := os.ReadFile(h.logFile)
	if code != 0 || readErr != nil || string(before) != string(after) || !strings.Contains(stdout, "固定バージョン") || stderr != "" {
		t.Fatalf("fixed upgrade should skip without Nix lookup: (%d, %q, %q), readErr=%v", code, stdout, stderr, readErr)
	}
}
