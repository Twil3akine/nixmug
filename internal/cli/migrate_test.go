package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/testfixture"
)

func addNPMPrefix(t *testing.T, root, packageName, command, version string) (string, string) {
	t.Helper()
	prefix := filepath.Join(root, "prefix")
	binDir := filepath.Join(prefix, "bin")
	packageRoot := filepath.Join(prefix, "lib", "node_modules")
	for _, part := range strings.Split(packageName, "/") {
		packageRoot = filepath.Join(packageRoot, part)
	}
	executable := filepath.Join(packageRoot, "dist", "cli.js")
	writeAttributionExecutable(t, executable)
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"` + packageName + `","version":"` + version + `","bin":{"` + command + `":"./dist/cli.js"}}`
	if err := os.WriteFile(filepath.Join(packageRoot, "package.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(binDir, command)
	if err := os.Symlink(executable, bin); err != nil {
		t.Fatal(err)
	}
	return bin, executable
}

func invokeMigrationWithInput(t *testing.T, h *mugHarness, input string, args ...string) (int, string, string) {
	t.Helper()
	inputPath := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(inputPath, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(inputPath)
	if err != nil {
		t.Fatal(err)
	}
	oldStdin := os.Stdin
	os.Stdin = file
	t.Cleanup(func() {
		os.Stdin = oldStdin
		_ = file.Close()
	})
	return h.invoke(t, t.TempDir(), args...)
}

func TestMigratePreviewSelectsOneNPMPrefixWithoutChanges(t *testing.T) {
	h := newMugHarness(t)
	first, _ := addNPMPrefix(t, filepath.Join(t.TempDir(), "first"), "@openai/codex", "codex", "0.177.4")
	second, _ := addNPMPrefix(t, filepath.Join(t.TempDir(), "second"), "@openai/codex", "codex", "0.177.3")
	firstAlias := filepath.Join(t.TempDir(), "npm-bin-alias")
	if err := os.Symlink(filepath.Dir(first), firstAlias); err != nil {
		t.Fatal(err)
	}
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(first), filepath.Dir(first), firstAlias, filepath.Dir(second), h.fakeBin}, string(os.PathListSeparator)))

	code, stdout, stderr := h.invoke(t, t.TempDir(), "migrate", "codex", "--from", first, "-v")
	if code != 0 {
		t.Fatalf("migrate preview failed (%d): %s", code, stderr)
	}
	canonicalFirst, err := canonicalBinPath(first)
	if err != nil {
		t.Fatal(err)
	}
	canonicalSecond, err := canonicalBinPath(second)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Nix attribute: codex",
		"npm candidate #1 (selected): " + canonicalFirst,
		"package: @openai/codex / version: 0.177.4",
		"npm candidate #2 (keep): " + canonicalSecond,
		"package: @openai/codex / version: 0.177.3",
		"Expected first match on PATH: " + filepath.Join(h.publicBin, "codex"),
		"keep the npm package and its settings",
		"--apply",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("preview omitted %q:\n%s", want, stdout)
		}
	}
	if strings.Count(stdout, "npm candidate #") != 2 {
		t.Fatalf("duplicate PATH entries were shown as separate copies:\n%s", stdout)
	}
	if _, err := os.Lstat(h.stateFile); !os.IsNotExist(err) {
		t.Fatalf("preview changed state: %v", err)
	}
	if _, err := os.Stat(h.logFile); !os.IsNotExist(err) {
		t.Fatalf("preview invoked Nix: %v", err)
	}
	if _, err := os.Lstat(first); err != nil {
		t.Fatalf("preview changed selected npm link: %v", err)
	}
}

func TestMigratePreviewCanonicalizesNPMBinParentSymlink(t *testing.T) {
	h := newMugHarness(t)
	bin, _ := addNPMPrefix(t, t.TempDir(), "hello", "hello", "1.2.3")
	alias := filepath.Join(t.TempDir(), "bin-alias")
	if err := os.Symlink(filepath.Dir(bin), alias); err != nil {
		t.Fatal(err)
	}
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, alias}, string(os.PathListSeparator)))
	code, stdout, stderr := h.invoke(t, t.TempDir(), "migrate", "hello", "--from", filepath.Join(alias, "hello"))
	if code != 0 {
		t.Fatalf("migrate preview failed (%d): %s", code, stderr)
	}
	canonicalBin, err := canonicalBinPath(bin)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "selected  hello  1.2.3  "+canonicalBin) || strings.Count(stdout, "  selected  ") != 1 {
		t.Fatalf("preview did not canonicalize the parent symlink:\n%s", stdout)
	}
}

func TestMigratePreviewRequiresChoiceWhenMultipleNPMCopies(t *testing.T) {
	h := newMugHarness(t)
	first, _ := addNPMPrefix(t, filepath.Join(t.TempDir(), "first"), "@openai/codex", "codex", "0.177.4")
	second, _ := addNPMPrefix(t, filepath.Join(t.TempDir(), "second"), "@openai/codex", "codex", "0.177.3")
	h.setenv(t, "PATH", strings.Join([]string{filepath.Dir(first), filepath.Dir(second)}, string(os.PathListSeparator)))
	code, stdout, stderr := h.invoke(t, t.TempDir(), "migrate", "codex")
	if code != 0 || stderr != "" {
		t.Fatalf("preview failed (%d): %s", code, stderr)
	}
	canonicalFirst, _ := canonicalBinPath(first)
	canonicalSecond, _ := canonicalBinPath(second)
	if !strings.Contains(stdout, "Migration source: none selected") || !strings.Contains(stdout, canonicalFirst) || !strings.Contains(stdout, canonicalSecond) {
		t.Fatalf("preview did not show both copies and require a choice:\n%s", stdout)
	}
	if _, err := os.Lstat(h.stateFile); !os.IsNotExist(err) {
		t.Fatalf("preview changed state: %v", err)
	}
}

func TestMigratePreviewInfersNPMAttributeAndShowsPathShadow(t *testing.T) {
	h := newMugHarness(t)
	npmBin, _ := addNPMPrefix(t, t.TempDir(), "hello", "hello", "1.2.3")
	shadow := filepath.Join(t.TempDir(), "hello")
	writeAttributionExecutable(t, shadow)
	h.setenv(t, "PATH", strings.Join([]string{filepath.Dir(shadow), h.publicBin, filepath.Dir(npmBin)}, string(os.PathListSeparator)))
	code, stdout, stderr := h.invoke(t, t.TempDir(), "migrate", "hello")
	if code != 0 {
		t.Fatalf("migrate preview failed (%d): %s", code, stderr)
	}
	canonicalShadow, err := canonicalBinPath(shadow)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "New package: hello") || !strings.Contains(stdout, canonicalShadow) || strings.Contains(stdout, "prefix:") || strings.Contains(stdout, "GC root") {
		t.Fatalf("preview did not infer the attribute and PATH winner:\n%s", stdout)
	}
}

func TestMigrateHelpExplainsPreviewAndSwitchWithoutState(t *testing.T) {
	h := newMugHarness(t)
	h.setenv(t, "HOME", "")
	for _, flag := range []string{"--help", "-h"} {
		code, out, err := h.invoke(t, t.TempDir(), "migrate", flag)
		if code != 0 || err != "" {
			t.Fatalf("migrate %s: %d, %s", flag, code, err)
		}
		for _, want := range []string{"preview", "--from", "--to", "--apply", "confirmation", "exactly one command", "stay in place"} {
			if !strings.Contains(out, want) {
				t.Errorf("migrate %s omitted %q", flag, want)
			}
		}
	}
}

func TestMigratePreviewRejectsInvalidArguments(t *testing.T) {
	h := newMugHarness(t)
	for _, args := range [][]string{
		{"migrate"},
		{"migrate", "codex", "--from", "relative/codex"},
		{"migrate", "codex", "--from", "/tmp/other"},
		{"migrate", "codex", "--to", "bad/name"},
		{"migrate", "codex", "--unknown"},
	} {
		code, _, stderr := h.invoke(t, t.TempDir(), args...)
		if code != 2 || stderr == "" {
			t.Fatalf("runCLI(%q) = %d, stderr %q", args, code, stderr)
		}
	}
}

func TestMigrateApplyDeclineDoesNotChangeFilesOrState(t *testing.T) {
	h := newMugHarness(t)
	bin, target := addNPMPrefix(t, t.TempDir(), "codex", "codex", "1.2.3")
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(bin), h.fakeBin}, string(os.PathListSeparator)))
	config := filepath.Join(filepath.Dir(filepath.Dir(bin)), ".npmrc")
	configData := []byte("prefix=./prefix\n")
	if err := os.WriteFile(config, configData, 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ := invokeMigrationWithInput(t, h, "no\n", "migrate", "codex", "--from", bin, "--apply")
	if code != 0 || !strings.Contains(stdout, "No changes were made") {
		t.Fatalf("declined migration = %d, output %q", code, stdout)
	}
	if _, err := os.Lstat(h.stateFile); !os.IsNotExist(err) {
		t.Fatalf("declined migration created state: %v", err)
	}
	if _, err := os.Lstat(bin); err != nil {
		t.Fatalf("declined migration changed npm link: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("declined migration changed npm package: %v", err)
	}
	if got, err := os.ReadFile(config); err != nil || string(got) != string(configData) {
		t.Fatalf("declined migration changed npm config: %q, %v", got, err)
	}
	if _, err := os.Stat(h.logFile); !os.IsNotExist(err) {
		t.Fatalf("declined migration invoked Nix: %v", err)
	}
}

func TestMigrateApplySwitchesOneNPMEntryAndRemoveRestoresIt(t *testing.T) {
	h := newMugHarness(t)
	bin, target := addNPMPrefix(t, t.TempDir(), "@openai/codex", "codex", "0.177.4")
	otherBin, _ := addNPMPrefix(t, t.TempDir(), "@openai/codex", "codex", "0.177.3")
	h.setenv(t, "PATH", strings.Join([]string{filepath.Dir(bin), h.publicBin, filepath.Dir(otherBin), h.fakeBin}, string(os.PathListSeparator)))
	config := filepath.Join(filepath.Dir(filepath.Dir(bin)), ".npmrc")
	configData := []byte("prefix=/unchanged\n")
	if err := os.WriteFile(config, configData, 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := invokeMigrationWithInput(t, h, "yes\n", "migrate", "codex", "--from", bin, "--apply")
	if code != 0 {
		t.Fatalf("migration failed (%d): stdout %s; stderr %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "npm 0.177.4 → Nix unknown") || strings.Contains(stderr, "is older than npm version") {
		t.Fatalf("unknown Nix version was reported incorrectly: stdout %s; stderr %s", stdout, stderr)
	}
	if _, err := os.Lstat(bin); !os.IsNotExist(err) {
		t.Fatalf("selected npm link still exists: %v", err)
	}
	if _, err := os.Lstat(otherBin); err != nil {
		t.Fatalf("other npm copy was changed: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("npm package was removed: %v", err)
	}
	if got, err := os.ReadFile(config); err != nil || string(got) != string(configData) {
		t.Fatalf("npm config changed: %q, %v", got, err)
	}
	if output, err := h.runShell(t, t.TempDir(), h.publicBin+string(os.PathListSeparator)+filepath.Dir(otherBin)+string(os.PathListSeparator)+h.fakeBin, "codex"); err != nil || output != "codex 14.1.0" {
		t.Fatalf("NixMug was not selected: %q, %v", output, err)
	}
	state, err := loadState(userPaths{Home: h.home, StateDir: filepath.Dir(h.stateFile), LockFile: h.stateFile, LockPath: filepath.Join(filepath.Dir(h.stateFile), "lock"), BinDir: h.publicBin})
	if err != nil || state.Packages["codex"].Migration == nil {
		t.Fatalf("migration backup was not recorded: state %#v, %v", state, err)
	}
	code, _, stderr = h.invoke(t, t.TempDir(), "install", "codex")
	if code != 0 {
		t.Fatalf("repeated install of migrated package failed (%d): %s", code, stderr)
	}
	state, err = loadState(userPaths{Home: h.home, StateDir: filepath.Dir(h.stateFile), LockFile: h.stateFile, LockPath: filepath.Join(filepath.Dir(h.stateFile), "lock"), BinDir: h.publicBin})
	if err != nil || state.Packages["codex"].Migration == nil {
		t.Fatalf("install discarded migration backup: state %#v, %v", state, err)
	}
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	code, _, stderr = h.invoke(t, t.TempDir(), "upgrade", "codex")
	if code != 0 {
		t.Fatalf("upgrade migrated package failed (%d): %s", code, stderr)
	}
	state, err = loadState(userPaths{Home: h.home, StateDir: filepath.Dir(h.stateFile), LockFile: h.stateFile, LockPath: filepath.Join(filepath.Dir(h.stateFile), "lock"), BinDir: h.publicBin})
	if err != nil || state.Packages["codex"].Migration == nil {
		t.Fatalf("upgrade discarded migration backup: state %#v, %v", state, err)
	}
	code, _, stderr = h.invoke(t, t.TempDir(), "sync")
	if code != 0 {
		t.Fatalf("sync migrated package failed (%d): %s", code, stderr)
	}
	state, err = loadState(userPaths{Home: h.home, StateDir: filepath.Dir(h.stateFile), LockFile: h.stateFile, LockPath: filepath.Join(filepath.Dir(h.stateFile), "lock"), BinDir: h.publicBin})
	if err != nil || state.Packages["codex"].Migration == nil {
		t.Fatalf("sync discarded migration backup: state %#v, %v", state, err)
	}
	foreignEntry := []byte("do not replace\n")
	if err := os.WriteFile(bin, foreignEntry, 0o700); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = h.invoke(t, t.TempDir(), "remove", "codex")
	if code == 0 {
		t.Fatal("remove overwrote an external npm bin entry")
	}
	if got, err := os.ReadFile(bin); err != nil || string(got) != string(foreignEntry) {
		t.Fatalf("remove changed the occupied npm bin path: %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(h.publicBin, "codex")); err != nil {
		t.Fatalf("failed restoration removed NixMug command: %v", err)
	}
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = h.invoke(t, t.TempDir(), "remove", "codex")
	if code != 0 {
		t.Fatalf("remove failed (%d): %s", code, stderr)
	}
	if _, err := os.Lstat(bin); err != nil {
		t.Fatalf("remove did not restore npm link: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(h.publicBin, "codex")); !os.IsNotExist(err) {
		t.Fatalf("remove left NixMug command link: %v", err)
	}
}

func setFakeNixOutputVersion(t *testing.T, h *mugHarness, version string) {
	t.Helper()
	path := filepath.Join(h.fakeBin, "nix")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	old := `root="$NIXMUG_TEST_STORE/$pkg-$rev"`
	new := `root="$NIXMUG_TEST_STORE/hash-$pkg-` + version + `"`
	if strings.Count(string(data), old) != 1 {
		t.Fatalf("fake nix output root pattern was not unique")
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), old, new, 1)), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationVersionComparisonOnlyWarnsForKnownOlderStableVersions(t *testing.T) {
	for _, test := range []struct {
		npm, nix       string
		wantOlder      bool
		wantComparable bool
	}{
		{npm: "0.177.4", nix: "0.175.0", wantOlder: true, wantComparable: true},
		{npm: "0.177.4", nix: "0.177.4", wantComparable: true},
		{npm: "0.177.4", nix: "0.180.0", wantComparable: true},
		{npm: "0.177.4-beta.1", nix: "0.175.0"},
		{npm: "0.177.4", nix: ""},
	} {
		older, comparable := migrationNixVersionIsOlder(test.npm, test.nix)
		if older != test.wantOlder || comparable != test.wantComparable {
			t.Errorf("migrationNixVersionIsOlder(%q, %q) = (%v, %v), want (%v, %v)", test.npm, test.nix, older, comparable, test.wantOlder, test.wantComparable)
		}
	}
}

func TestMigrateConfirmsOlderSplitAndRenamedOutputs(t *testing.T) {
	for _, name := range []string{"codex-0.175.0-bin", "codex-cli-0.175.0-out", "tool-0.15"} {
		t.Run(name, func(t *testing.T) {
			h := newMugHarness(t)
			script := strings.Replace(fakeNixScript, `root="$NIXMUG_TEST_STORE/$pkg-$rev"`, `root="$NIXMUG_TEST_STORE/hash-`+name+`"`, 1)
			testfixture.WriteExecutable(t, filepath.Join(h.fakeBin, "nix"), script)
			bin, _ := addNPMPrefix(t, t.TempDir(), "codex", "codex", "0.177.4")
			h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(bin), h.fakeBin}, string(os.PathListSeparator)))
			code, stdout, stderr := invokeMigrationWithInput(t, h, "yes\nno\n", "migrate", "codex", "--from", bin, "--apply")
			if code != 0 || strings.Count(stderr, "[yes/no]") != 2 || !strings.Contains(stdout, "Downgrade canceled") {
				t.Fatalf("downgrade not confirmed: %d %s %s", code, stdout, stderr)
			}
			if _, err := os.Readlink(bin); err != nil {
				t.Fatalf("npm link changed: %v", err)
			}
			if _, err := os.Stat(h.stateFile); !os.IsNotExist(err) {
				t.Fatalf("migration committed after refusal: %v", err)
			}
		})
	}
}

func TestMigrateOlderNixVersionRequiresSecondApprovalBeforeChanges(t *testing.T) {
	h := newMugHarness(t)
	setFakeNixOutputVersion(t, h, "0.175.0")
	bin, _ := addNPMPrefix(t, t.TempDir(), "codex", "codex", "0.177.4")
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(bin), h.fakeBin}, string(os.PathListSeparator)))

	code, stdout, stderr := invokeMigrationWithInput(t, h, "yes\nno\n", "migrate", "codex", "--from", bin, "--apply")
	if code != 0 || !strings.Contains(stdout, "npm 0.177.4 → Nix 0.175.0") || !strings.Contains(stdout, "The npm link and NixMug state are unchanged") {
		t.Fatalf("declined older-version migration = %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "Nix version 0.175.0 is older than npm version 0.177.4") || strings.Count(stderr, "[yes/no]") != 2 {
		t.Fatalf("older version did not receive a second explicit confirmation: %q", stderr)
	}
	if _, err := os.Lstat(bin); err != nil {
		t.Fatalf("decline changed npm link: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(h.publicBin, "codex")); !os.IsNotExist(err) {
		t.Fatalf("decline left a NixMug public link: %v", err)
	}
	if _, err := os.Lstat(h.stateFile); !os.IsNotExist(err) {
		t.Fatalf("decline committed state: %v", err)
	}
	roots, err := filepath.Glob(filepath.Join(filepath.Dir(h.stateFile), "codex-"+revOne+"-sync-*"))
	if err != nil || len(roots) != 0 {
		t.Fatalf("decline did not clean candidate GC root: %v, %v", roots, err)
	}
}

func TestMigrateOlderNixVersionEOFDeclinesAndCleansCandidateRoot(t *testing.T) {
	h := newMugHarness(t)
	setFakeNixOutputVersion(t, h, "0.175.0")
	bin, _ := addNPMPrefix(t, t.TempDir(), "codex", "codex", "0.177.4")
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(bin), h.fakeBin}, string(os.PathListSeparator)))

	code, stdout, stderr := invokeMigrationWithInput(t, h, "yes\n", "migrate", "codex", "--from", bin, "--apply")
	if code != 0 || !strings.Contains(stdout, "The npm link and NixMug state are unchanged") || strings.Count(stderr, "[yes/no]") != 2 {
		t.Fatalf("EOF at second confirmation = %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if _, err := os.Lstat(bin); err != nil {
		t.Fatalf("EOF changed npm link: %v", err)
	}
	if _, err := os.Lstat(h.stateFile); !os.IsNotExist(err) {
		t.Fatalf("EOF committed state: %v", err)
	}
	roots, err := filepath.Glob(filepath.Join(filepath.Dir(h.stateFile), "codex-"+revOne+"-sync-*"))
	if err != nil || len(roots) != 0 {
		t.Fatalf("EOF did not clean candidate GC root: %v, %v", roots, err)
	}
}

func TestMigrateNewerNixVersionUsesSingleApprovalAndReportsVersions(t *testing.T) {
	h := newMugHarness(t)
	setFakeNixOutputVersion(t, h, "0.180.0")
	bin, _ := addNPMPrefix(t, t.TempDir(), "codex", "codex", "0.177.4")
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(bin), h.fakeBin}, string(os.PathListSeparator)))

	code, stdout, stderr := invokeMigrationWithInput(t, h, "yes\n", "migrate", "codex", "--from", bin, "--apply")
	if code != 0 || !strings.Contains(stdout, "npm 0.177.4 → Nix 0.180.0") || !strings.Contains(stdout, "Nix 0.180.0") {
		t.Fatalf("newer-version migration = %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if strings.Count(stderr, "[yes/no]") != 1 {
		t.Fatalf("non-downgrade should require only initial confirmation: %q", stderr)
	}
}

func TestMigrateApplyBuildFailureKeepsNPMLink(t *testing.T) {
	h := newMugHarness(t)
	bin, _ := addNPMPrefix(t, t.TempDir(), "codex", "codex", "1.2.3")
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(bin), h.fakeBin}, string(os.PathListSeparator)))
	h.setenv(t, "NIXMUG_FAIL_REV", revOne)
	h.setenv(t, "NIXMUG_FAIL_PACKAGE", "codex")
	code, _, _ := invokeMigrationWithInput(t, h, "yes\n", "migrate", "codex", "--from", bin, "--apply")
	if code == 0 {
		t.Fatal("migration unexpectedly succeeded")
	}
	if _, err := os.Lstat(bin); err != nil {
		t.Fatalf("build failure changed npm link: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(h.publicBin, "codex")); !os.IsNotExist(err) {
		t.Fatalf("build failure left a NixMug public link: %v", err)
	}
	if _, err := os.Lstat(h.stateFile); !os.IsNotExist(err) {
		t.Fatalf("build failure committed state: %v", err)
	}
}

func TestMigrateApplyStopsWhenAnotherCopyWillRemainSelected(t *testing.T) {
	h := newMugHarness(t)
	selected, _ := addNPMPrefix(t, t.TempDir(), "codex", "codex", "1.2.3")
	remaining, _ := addNPMPrefix(t, t.TempDir(), "codex", "codex", "1.2.4")
	h.setenv(t, "PATH", strings.Join([]string{filepath.Dir(remaining), h.publicBin, filepath.Dir(selected), h.fakeBin}, string(os.PathListSeparator)))
	code, stdout, stderr := invokeMigrationWithInput(t, h, "yes\n", "migrate", "codex", "--from", selected, "--apply")
	if code == 0 || !strings.Contains(stdout, remaining) || !strings.Contains(stderr, "would still take precedence on PATH") {
		t.Fatalf("migration did not stop for a remaining PATH winner: code %d, stdout %s, stderr %s", code, stdout, stderr)
	}
	for _, path := range []string{selected, remaining} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("migration changed npm copy %s: %v", path, err)
		}
	}
	if _, err := os.Lstat(h.stateFile); !os.IsNotExist(err) {
		t.Fatalf("PATH mismatch committed state: %v", err)
	}
	if _, err := os.Stat(h.logFile); !os.IsNotExist(err) {
		t.Fatalf("PATH mismatch unnecessarily invoked Nix: %v", err)
	}
}

func TestMigrateFailureRestoresOriginalLockFormat(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires ordinary directory permissions")
	}
	for _, original := range []string{`{"version":1,"packages":{},"extra":"keep"}`, `{"version":2,"packages":{}}`, `{"version":3,"packages":{}}`} {
		t.Run(original, func(t *testing.T) {
			h := newMugHarness(t)
			bin, target := addNPMPrefix(t, t.TempDir(), "codex", "codex", "1.2.3")
			h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(bin), h.fakeBin}, string(os.PathListSeparator)))
			if err := os.MkdirAll(filepath.Dir(h.stateFile), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(h.stateFile, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Dir(bin), 0500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(filepath.Dir(bin), 0700) })
			code, _, stderr := invokeMigrationWithInput(t, h, "yes\n", "migrate", "codex", "--from", bin, "--apply")
			if code == 0 || !strings.Contains(stderr, "Changes were rolled back") {
				t.Errorf("migration did not recover: %d %s", code, stderr)
			}
			if got, err := os.ReadFile(h.stateFile); err != nil || string(got) != original {
				t.Errorf("original lock changed: %q %v", got, err)
			}
			if got, err := os.Readlink(bin); err != nil || got != target {
				t.Errorf("npm link changed: %q %v", got, err)
			}
			if _, err := os.Lstat(filepath.Join(h.publicBin, "codex")); !os.IsNotExist(err) {
				t.Error("failed migration left a public link")
			}
			if matches, err := filepath.Glob(filepath.Join(filepath.Dir(h.stateFile), "codex-*")); err != nil || len(matches) > 0 {
				t.Errorf("failed migration left GC roots: %v %v", matches, err)
			}
		})
	}
}

func TestMigrateRemoveFailureUndoesOnlyNewNpmLinks(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires ordinary directory permissions")
	}
	for _, mode := range []string{"links", "state", "preexisting"} {
		t.Run(mode, func(t *testing.T) {
			h := newMugHarness(t)
			bin, target := addNPMPrefix(t, t.TempDir(), "codex", "codex", "1.2.3")
			h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(bin), h.fakeBin}, string(os.PathListSeparator)))
			if code, _, stderr := invokeMigrationWithInput(t, h, "yes\n", "migrate", "codex", "--from", bin, "--apply"); code != 0 {
				t.Fatal(stderr)
			}
			dir := filepath.Dir(h.stateFile)
			if mode == "links" {
				dir = h.publicBin
			}
			if mode == "preexisting" {
				if err := os.Symlink(target, bin); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Chmod(dir, 0500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
			if code, _, stderr := h.invoke(t, t.TempDir(), "remove", "codex"); code == 0 || h.lock(t)["codex"] != revOne {
				t.Fatalf("expected failed remove and intact state: %d %s", code, stderr)
			}
			if _, err := os.Stat(filepath.Join(h.publicBin, "codex")); err != nil {
				t.Fatalf("existing NixMug command lost: %v", err)
			}
			got, err := os.Readlink(bin)
			if mode == "preexisting" {
				if err != nil || got != target {
					t.Fatalf("existing npm link lost: %s %v", got, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("failed remove reactivated npm: %s %v", got, err)
			}
		})
	}
}

func TestMigrateRemoveKeepsNixStateWhenNPMSourceCannotBeRestored(t *testing.T) {
	h := newMugHarness(t)
	bin, target := addNPMPrefix(t, t.TempDir(), "codex", "codex", "1.2.3")
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(bin), h.fakeBin}, string(os.PathListSeparator)))
	code, _, stderr := invokeMigrationWithInput(t, h, "yes\n", "migrate", "codex", "--from", bin, "--apply")
	if code != 0 {
		t.Fatalf("migration failed (%d): %s", code, stderr)
	}
	if err := os.RemoveAll(filepath.Dir(filepath.Dir(target))); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = h.invoke(t, t.TempDir(), "remove", "codex")
	if code == 0 || !strings.Contains(stderr, "Cannot safely restore the original npm link") {
		t.Fatalf("remove did not stop when the npm source was unavailable: %d, %s", code, stderr)
	}
	if _, err := os.Lstat(filepath.Join(h.publicBin, "codex")); err != nil {
		t.Fatalf("remove discarded the working NixMug command: %v", err)
	}
	state, err := loadState(userPaths{Home: h.home, StateDir: filepath.Dir(h.stateFile), LockFile: h.stateFile, LockPath: filepath.Join(filepath.Dir(h.stateFile), "lock"), BinDir: h.publicBin})
	if err != nil || state.Packages["codex"].Migration == nil {
		t.Fatalf("remove discarded the recovery record: state %#v, %v", state, err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("test npm package directory unexpectedly remains: %v", err)
	}
}

func TestMigrateApplyRejectsNonSymlinkNPMEntryBeforeNixBuild(t *testing.T) {
	h := newMugHarness(t)
	bin, target := addNPMPrefix(t, t.TempDir(), "codex", "codex", "1.2.3")
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	entry := []byte("#!/bin/sh\nexit 0\n")
	if err := os.WriteFile(bin, entry, 0o700); err != nil {
		t.Fatal(err)
	}
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(bin), h.fakeBin}, string(os.PathListSeparator)))
	code, stdout, _ := invokeMigrationWithInput(t, h, "yes\n", "migrate", "codex", "--from", bin, "--apply")
	if code == 0 || !strings.Contains(stdout, "Global npm candidates: none") {
		t.Fatalf("migration did not reject the unrecognized npm entry: %d, %s", code, stdout)
	}
	if _, err := os.Lstat(bin); err != nil {
		t.Fatalf("migration changed the npm entry: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("migration changed the npm package: %v", err)
	}
	if _, err := os.Stat(h.logFile); !os.IsNotExist(err) {
		t.Fatalf("unsupported entry unnecessarily invoked Nix: %v", err)
	}
}

func TestInstallConflictSuggestsNPMMigrationPreview(t *testing.T) {
	h := newMugHarness(t)
	bin, _ := addNPMPrefix(t, t.TempDir(), "codex", "codex", "1.2.3")
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(bin), h.fakeBin}, string(os.PathListSeparator)))
	code, _, stderr := h.invoke(t, t.TempDir(), "install", "codex")
	canonicalBin, err := canonicalBinPath(bin)
	if err != nil {
		t.Fatal(err)
	}
	want := "mug migrate 'codex' --from '" + canonicalBin + "' --to 'codex'"
	if code == 0 || !strings.Contains(stderr, want) {
		t.Fatalf("install conflict did not suggest migration preview: code %d, stderr %s", code, stderr)
	}
	if _, err := os.Lstat(bin); err != nil {
		t.Fatalf("install conflict changed npm link: %v", err)
	}
	if _, err := os.Lstat(h.stateFile); !os.IsNotExist(err) {
		t.Fatalf("install conflict committed state: %v", err)
	}
}
