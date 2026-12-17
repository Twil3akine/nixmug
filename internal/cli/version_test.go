package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nixmug/internal/console"
	"nixmug/internal/nix"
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
	script.WriteString("printf '%s\\n' \"$3\" >> " + console.ShellQuote(log) + "\n")
	script.WriteString("case \"$3\" in\n")
	for query, result := range results {
		script.WriteString(console.ShellQuote(query) + ")\n")
		if result.stderr != "" {
			script.WriteString("printf '%s\\n' " + console.ShellQuote(result.stderr) + " >&2\n")
		}
		if result.json != "" {
			script.WriteString("printf '%s\\n' " + console.ShellQuote(result.json) + "\n")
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

func TestParseInstallRequestsAssociatesAndValidatesAliases(t *testing.T) {
	requests, failures := parseInstallRequests([]string{"nodejs@22", "--as", "node22", "nodejs@22.1.0", "--as", "node2210"})
	if len(failures) != 0 || len(requests) != 2 || requests[0].Alias != "node22" || requests[1].Alias != "node2210" {
		t.Fatalf("parsed alias installs = %#v, failures=%v", requests, failures)
	}
	for _, args := range [][]string{
		{"nodejs", "--as", "node"},
		{"nodejs@22", "--as", "mug"},
		{"--as", "node22", "nodejs@22"},
		{"nodejs@22", "--as", "one", "hello@2.12.1", "--as", "one"},
	} {
		requests, failures = parseInstallRequests(args)
		if len(failures) == 0 || len(requests) != 0 {
			t.Errorf("parseInstallRequests(%v) = %#v, %v; want rejected", args, requests, failures)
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
	if !slices.Contains(readVersionCalls(t, log), wantHistoricalQuery) {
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
		if candidate.Name == "" || candidate.Version == "" || !nix.ValidRevision(candidate.Revision) || !validNixAttribute(candidate.Attribute) || !strings.HasPrefix(candidate.Source, "https://github.com/NixOS/nixpkgs/blob/") {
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
	if len(record.Commands) != 3 || !slices.Contains(record.Commands, "node") || !slices.Contains(record.Commands, "npm") || !slices.Contains(record.Commands, "npx") {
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

func TestRetryPreservesPinnedAndAliasedRequests(t *testing.T) {
	h := newMugHarness(t)
	h.setenv(t, "NIXMUG_TEST_REV", "unavailable")
	code, _, stderr := h.invoke(t, t.TempDir(), "install", "nodejs@22.1.0", "nodejs@22", "--as", "node22")
	if code != 1 || !strings.Contains(stderr, "Retry: nixmug install nodejs@22.1.0 nodejs@22 --as node22\n") {
		t.Fatalf("retry lost a constraint or alias: %d %s", code, stderr)
	}
}

func TestPackageNameSelectsAllManagedAliases(t *testing.T) {
	h := newMugHarness(t)
	h.setenv(t, "PATH", h.publicBin+string(os.PathListSeparator)+h.fakeBin)
	dir := t.TempDir()
	if code, _, err := h.invoke(t, dir, "install", "nodejs@22", "--as", "node22", "nodejs@22.1.0", "--as", "node2210"); code != 0 {
		t.Fatal(err)
	}
	code, out, stderr := h.invoke(t, dir, "list", "nodejs", "node22")
	if code != 0 || stderr != "" || !strings.Contains(out, "Packages: 2") || !strings.Contains(out, "node2210") {
		t.Fatalf("package filter failed: %d %s %s", code, out, stderr)
	}
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	state, err := loadState(paths)
	if err != nil {
		t.Fatal(err)
	}
	// Skip host profile discovery while still collecting managed records.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	items, _ := collectNixInventory(ctx, paths, state)
	matched, missing := selectInventory(items, []string{"nodejs"})
	if len(missing) != 0 || len(matched) != 2 {
		t.Fatalf("combined inventory lost the aliases: %v, missing %v", matched, missing)
	}
}

func TestDoctorUnaliasedVersion(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	h.setenv(t, "PATH", h.publicBin+string(os.PathListSeparator)+h.fakeBin)
	if code, _, err := h.invoke(t, dir, "install", "nodejs@22"); code != 0 {
		t.Fatal(err)
	}
	code, out, err := h.invoke(t, dir, "doctor", "-v", "node")
	if code != 0 || err != "" || strings.Count(out, "alias: none") != 2 {
		t.Fatalf("unexpected alias status: %d %s %s", code, out, err)
	}
}

func TestAliasInstallPublishesOnlyMainProgramAndPreservesDefaultPATHCommands(t *testing.T) {
	h := newMugHarness(t)
	project, _ := newProjectDirs(t)
	defaults := filepath.Join(t.TempDir(), "existing-bin")
	if err := os.MkdirAll(defaults, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"node", "npm", "npx"} {
		path := filepath.Join(defaults, command)
		if err := os.WriteFile(path, []byte("#!/bin/sh\necho existing-"+command+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h.setenv(t, "PATH", strings.Join([]string{defaults, h.fakeBin}, string(os.PathListSeparator)))
	code, _, stderr := h.invoke(t, project, "install", "nodejs@22", "--as", "node22", "nodejs@22.1.0", "--as", "node2210")
	if code != 0 {
		t.Fatalf("alias install failed (%d): %s", code, stderr)
	}
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	state, err := loadState(paths)
	if err != nil {
		t.Fatal(err)
	}
	record, exists := state.Packages["node22"]
	if !exists || record.PackageName != "nodejs" || record.Alias != "node22" || record.MainProgram != "node" || record.VersionSpec != "@22" || record.ResolvedVersion != "22.24.0" || len(record.Commands) != 1 || record.Commands[0] != "node22" {
		t.Fatalf("alias lock record = %#v, exists=%t", record, exists)
	}
	pinned := state.Packages["node2210"]
	if pinned.PackageName != "nodejs" || pinned.Alias != "node2210" || pinned.VersionSpec != "@22.1.0" || pinned.ResolvedVersion != "22.1.0" || pinned.Revision != knownNodejs221Revision || len(pinned.Commands) != 1 || pinned.Commands[0] != "node2210" {
		t.Fatalf("pinned alias lock record = %#v", pinned)
	}
	publicAlias := filepath.Join(h.publicBin, "node22")
	link, err := os.Readlink(publicAlias)
	if err != nil || !strings.HasSuffix(link, string(filepath.Separator)+"bin"+string(filepath.Separator)+"node") {
		t.Fatalf("alias link target = %q, %v", link, err)
	}
	for _, command := range []string{"node", "npm", "npx"} {
		if _, err := os.Lstat(filepath.Join(h.publicBin, command)); !os.IsNotExist(err) {
			t.Fatalf("install created a NixMug %s command: %v", command, err)
		}
	}
	output, err := h.runShell(t, project, h.publicBin+string(os.PathListSeparator)+defaults+string(os.PathListSeparator)+h.fakeBin, "node; npm; npx; node22")
	if err != nil || output != "existing-node\nexisting-npm\nexisting-npx\nnode 22.24.0" {
		t.Fatalf("default commands or alias ran unexpectedly: %q, %v", output, err)
	}
	pinnedOutput, err := h.runShell(t, project, h.publicBin+string(os.PathListSeparator)+defaults+string(os.PathListSeparator)+h.fakeBin, "node2210")
	if err != nil || pinnedOutput != "node 22.1.0" {
		t.Fatalf("fixed alias ran unexpectedly: %q, %v", pinnedOutput, err)
	}
	assertFakeNixOnly(t, h)
}

func TestAliasCollisionLeavesPATHCandidateUntouched(t *testing.T) {
	h := newMugHarness(t)
	project, _ := newProjectDirs(t)
	foreign := filepath.Join(t.TempDir(), "foreign-bin")
	if err := os.MkdirAll(foreign, 0o700); err != nil {
		t.Fatal(err)
	}
	foreignPath := filepath.Join(foreign, "node22")
	content := []byte("#!/bin/sh\necho foreign\n")
	if err := os.WriteFile(foreignPath, content, 0o700); err != nil {
		t.Fatal(err)
	}
	h.setenv(t, "PATH", strings.Join([]string{foreign, h.fakeBin}, string(os.PathListSeparator)))
	code, _, _ := h.invoke(t, project, "install", "nodejs@22", "--as", "node22")
	if code == 0 {
		t.Fatal("alias colliding with a PATH entry was installed")
	}
	if got, err := os.ReadFile(foreignPath); err != nil || string(got) != string(content) {
		t.Fatalf("foreign PATH command changed: %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(h.publicBin, "node22")); !os.IsNotExist(err) {
		t.Fatalf("colliding alias was published: %v", err)
	}
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	state, err := loadState(paths)
	if err != nil || len(state.Packages) != 0 {
		t.Fatalf("collision changed lock state: %#v, %v", state, err)
	}
}

func TestAliasRejectsUnknownMainProgramWithoutPublishing(t *testing.T) {
	h := newMugHarness(t)
	project, _ := newProjectDirs(t)
	h.setenv(t, "NIXMUG_TEST_MAIN_PROGRAM", "missing-command")
	code, _, _ := h.invoke(t, project, "install", "nodejs@22", "--as", "node22")
	if code == 0 {
		t.Fatal("alias with a missing main program was installed")
	}
	if _, err := os.Lstat(filepath.Join(h.publicBin, "node22")); !os.IsNotExist(err) {
		t.Fatalf("unknown main program alias was published: %v", err)
	}
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	state, err := loadState(paths)
	if err != nil || len(state.Packages) != 0 {
		t.Fatalf("unknown main program changed lock state: %#v, %v", state, err)
	}
}

func TestAliasCollisionLeavesPublicFileUntouched(t *testing.T) {
	h := newMugHarness(t)
	project, _ := newProjectDirs(t)
	foreignPath := filepath.Join(h.publicBin, "node22")
	if err := os.MkdirAll(h.publicBin, 0o700); err != nil {
		t.Fatal(err)
	}
	content := []byte("foreign managed-bin entry\n")
	if err := os.WriteFile(foreignPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, _ := h.invoke(t, project, "install", "nodejs@22", "--as", "node22")
	if code == 0 {
		t.Fatal("alias replaced an existing public file")
	}
	if got, err := os.ReadFile(foreignPath); err != nil || string(got) != string(content) {
		t.Fatalf("public file changed: %q, %v", got, err)
	}
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	state, err := loadState(paths)
	if err != nil || len(state.Packages) != 0 {
		t.Fatalf("public file collision changed lock state: %#v, %v", state, err)
	}
}

func TestAliasCannotReplaceAnExistingManagedAlias(t *testing.T) {
	h := newMugHarness(t)
	project, _ := newProjectDirs(t)
	code, _, stderr := h.invoke(t, project, "install", "nodejs@22", "--as", "node22")
	if code != 0 {
		t.Fatalf("initial alias install failed (%d): %s", code, stderr)
	}
	publicAlias := filepath.Join(h.publicBin, "node22")
	originalTarget, err := os.Readlink(publicAlias)
	if err != nil {
		t.Fatal(err)
	}
	code, _, _ = h.invoke(t, project, "install", "hello@2.12.1", "--as", "node22")
	if code == 0 {
		t.Fatal("a second package replaced an existing alias")
	}
	if target, err := os.Readlink(publicAlias); err != nil || target != originalTarget {
		t.Fatalf("existing alias changed: %q, %v", target, err)
	}
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	state, err := loadState(paths)
	if err != nil || len(state.Packages) != 1 || state.Packages["node22"].PackageName != "nodejs" {
		t.Fatalf("managed alias record changed: %#v, %v", state, err)
	}
}

func TestAliasesSyncUpgradeRunAndRemoveIndependently(t *testing.T) {
	h := newMugHarness(t)
	project, _ := newProjectDirs(t)
	defaults := filepath.Join(t.TempDir(), "existing-bin")
	if err := os.MkdirAll(defaults, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"node", "npm", "npx"} {
		if err := os.WriteFile(filepath.Join(defaults, command), []byte("#!/bin/sh\necho existing-"+command+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, defaults, h.fakeBin}, string(os.PathListSeparator)))
	code, _, stderr := h.invoke(t, project, "install", "nodejs@22", "--as", "node22", "nodejs@22.1.0", "--as", "node2210")
	if code != 0 {
		t.Fatalf("install aliases failed (%d): %s", code, stderr)
	}
	code, _, stderr = h.invoke(t, project, "sync")
	if code != 0 {
		t.Fatalf("sync aliases failed (%d): %s", code, stderr)
	}
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	state, err := loadState(paths)
	if err != nil || state.Packages["node22"].VersionSpec != "@22" || state.Packages["node2210"].ResolvedVersion != "22.1.0" {
		t.Fatalf("sync lost alias version metadata: %#v, %v", state.Packages, err)
	}
	code, stdout, stderr := h.invoke(t, project, "list")
	if code != 0 || !strings.Contains(stdout, "node22") || !strings.Contains(stdout, "node2210") || !strings.Contains(stdout, "22.1.0") || stderr != "" {
		t.Fatalf("list aliases = (%d, %q, %q)", code, stdout, stderr)
	}
	beforeFixedUpgrade, err := os.ReadFile(h.logFile)
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = h.invoke(t, project, "upgrade", "node2210")
	afterFixedUpgrade, readErr := os.ReadFile(h.logFile)
	if code != 0 || readErr != nil || string(beforeFixedUpgrade) != string(afterFixedUpgrade) || !strings.Contains(stdout, "is pinned to version") || stderr != "" {
		t.Fatalf("named fixed alias upgrade = (%d, %q, %q), readErr=%v", code, stdout, stderr, readErr)
	}
	code, stdout, stderr = h.invoke(t, project, "run", "node2210")
	if code != 0 || stdout != "node 22.1.0\n" || stderr != "" {
		t.Fatalf("run fixed alias = (%d, %q, %q)", code, stdout, stderr)
	}
	code, stdout, stderr = h.invoke(t, project, "doctor", "node2210", "--verbose")
	if code != 0 || !strings.Contains(stdout, "Source: NixMug / package: nodejs / alias: node2210 / version: 22.1.0") || stderr != "" {
		t.Fatalf("doctor alias = (%d, %q, %q)", code, stdout, stderr)
	}

	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	h.setenv(t, "NIXMUG_TEST_NODE_VERSION", "22.20.0")
	oldLink, err := os.Readlink(filepath.Join(h.publicBin, "node22"))
	if err != nil {
		t.Fatal(err)
	}
	code, _, stderr = h.invoke(t, project, "upgrade", "node22")
	if code == 0 || !strings.Contains(stderr, "is older than the current version") {
		t.Fatalf("range upgrade should refuse an implicit downgrade: (%d, %q)", code, stderr)
	}
	newLink, err := os.Readlink(filepath.Join(h.publicBin, "node22"))
	if err != nil || newLink != oldLink {
		t.Fatalf("downgrade attempt changed alias target: %q, %v", newLink, err)
	}
	state, err = loadState(paths)
	if err != nil || state.Packages["node22"].Revision != revOne || state.Packages["node22"].ResolvedVersion != "22.24.0" {
		t.Fatalf("downgrade attempt changed lock record: %#v, %v", state.Packages["node22"], err)
	}

	h.setenv(t, "NIXMUG_TEST_NODE_VERSION", "22.25.0")
	code, stdout, stderr = h.invoke(t, project, "upgrade", "--all")
	if code != 0 || !strings.Contains(stdout, "node2210 is pinned to version") || stderr != "" {
		t.Fatalf("bulk range/fixed upgrade = (%d, %q, %q)", code, stdout, stderr)
	}
	state, err = loadState(paths)
	if err != nil || state.Packages["node22"].Revision != revTwo || state.Packages["node22"].ResolvedVersion != "22.25.0" || state.Packages["node2210"].Revision != knownNodejs221Revision {
		t.Fatalf("bulk upgrade updated the wrong aliases: %#v, %v", state.Packages, err)
	}

	code, _, stderr = h.invoke(t, project, "remove", "node22")
	if code != 0 {
		t.Fatalf("remove node22 failed (%d): %s", code, stderr)
	}
	if _, err := os.Lstat(filepath.Join(h.publicBin, "node22")); !os.IsNotExist(err) {
		t.Fatalf("removed alias remains: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(h.publicBin, "node2210")); err != nil {
		t.Fatalf("other alias was removed: %v", err)
	}
	output, err := h.runShell(t, project, h.publicBin+string(os.PathListSeparator)+defaults+string(os.PathListSeparator)+h.fakeBin, "node; npm; npx; node2210")
	if err != nil || output != "existing-node\nexisting-npm\nexisting-npx\nnode 22.1.0" {
		t.Fatalf("remove changed default commands or fixed alias: %q, %v", output, err)
	}
	state, err = loadState(paths)
	if err != nil || len(state.Packages) != 1 || state.Packages["node2210"].Alias != "node2210" {
		t.Fatalf("remove changed another alias record: %#v, %v", state.Packages, err)
	}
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
	if code != 0 || readErr != nil || string(before) != string(after) || !strings.Contains(stdout, "is pinned to version") || stderr != "" {
		t.Fatalf("fixed upgrade should skip without Nix lookup: (%d, %q, %q), readErr=%v", code, stdout, stderr, readErr)
	}
	code, stdout, stderr = h.invoke(t, project, "upgrade", "--all")
	afterAll, readErr := os.ReadFile(h.logFile)
	if code != 0 || readErr != nil || string(before) != string(afterAll) || !strings.Contains(stdout, "is pinned to version") || stderr != "" {
		t.Fatalf("fixed bulk upgrade should skip without Nix lookup: (%d, %q, %q), readErr=%v", code, stdout, stderr, readErr)
	}
}
