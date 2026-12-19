package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestExportReviewsInstallerWithoutAppUpdates(t *testing.T) {
	pkg := inventoryItem{Kind: "installer", Application: "/Applications/Studio.app", Status: "changed",
		Changed: true, Version: "2.0", Installed: "2.1", refreshCandidate: true}
	for _, apps := range [][]string{nil, {"/Applications/Other.app"}} {
		var out bytes.Buffer
		printExportReviews(&out, apps, []inventoryItem{pkg})
		if !strings.Contains(out.String(), "Studio PKG · 2.0 → 2.1 (saved → installed)") ||
			strings.Count(out.String(), "mug sync --refresh-apps --dry-run") != 1 || strings.Contains(out.String(), "mug add") {
			t.Fatal(out.String())
		}
	}
	var out bytes.Buffer
	pkg.Status, pkg.Next, pkg.refreshCandidate = "unknown", "cannot confirm signature", false
	printExportReviews(&out, nil, []inventoryItem{pkg})
	if !strings.Contains(out.String(), pkg.Next) || strings.Contains(out.String(), "→") || strings.Contains(out.String(), "--refresh-apps") {
		t.Fatal(out.String())
	}
}

func TestTransferOptionsRequireIndependentDigest(t *testing.T) {
	dir := t.TempDir()
	state := lockState{Version: lockVersion, Packages: map[string]packageRecord{}}
	lock, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	config, err := transferConfig(state, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	media := transferMedia{RefreshApps: true, Tools: []transferTool{
		{Provider: "cargo", Name: "example", Version: "1.2.3", Commands: []string{"demo"}},
	}}
	manifest, err := json.Marshal(transferManifest{Version: transferVersion, Platform: runtime.GOOS + "-" + runtime.GOARCH,
		Media: media, LockHash: digestBytes(lock), ConfigHash: digestBytes(config)})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"config.toml": config, "transfer.json": manifest, "nixmug.lock": lock} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var plain, verified transfer
	if err := plain.load(dir, ""); err != nil || !bytes.Equal(plain.config, config) || plain.verifiedMedia != nil {
		t.Fatalf("activated transfer options without a digest: %s %v", plain.config, err)
	}
	if err := verified.load(dir, digestBytes(manifest)); err != nil {
		t.Fatal(err)
	}
	cfg, err := parseConfig(verified.config)
	if err != nil || cfg.providers["example"].kind != "cargo" || !cfg.refreshAppsOnUpgrade || !bytes.Equal(verified.verifiedMedia, manifest) {
		t.Fatalf("missing verified declarations: %s %v", verified.config, err)
	}
	if err := verified.load(dir, strings.Repeat("0", 64)); err == nil {
		t.Fatal("accepted an incorrect digest")
	}
}

func TestNativeTransferRejectsAmbiguousOrRedirectedTargets(t *testing.T) {
	h := newMugHarness(t)
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	tool := transferTool{Provider: "npm", Name: "@example/tool", Version: "1.2.3", Commands: []string{"sample"}}
	if _, err := (providerTarget{"npm", tool.Name}).command(paths, nil, true); err != errRestoreManual {
		t.Fatalf("accepted missing verified manifest: %v", err)
	}
	cmd, err := tool.installCommand(paths)
	if err != nil || cmd.Args[len(cmd.Args)-1] != "@example/tool@1.2.3" {
		t.Fatalf("unexpected request: %v %v", cmd, err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(h.home, ".npm-global")); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.installCommand(paths); err == nil {
		t.Fatal("redirected prefix was accepted")
	}
	if (transferMedia{Tools: []transferTool{tool, tool}}).validateRequests() == nil {
		t.Fatal("duplicate external tool was accepted")
	}
	for _, version := range []string{"latest", "^1.0.0", "--script", "1.0.0/../../bad"} {
		tool.Version = version
		if tool.valid() {
			t.Fatalf("accepted %q", version)
		}
	}
}

func TestUserAgentTransferExcludesExtraSettings(t *testing.T) {
	const exe = "/home/example/.local/bin/demo"
	data := []byte(`{"Label":"org.example.demo","ProgramArguments":["/home/example/.local/bin/demo"],"RunAtLoad":true}`)
	if !simpleAgent(data, exe, []string{exe}) || simpleAgent(data, exe, []string{exe, "--extra"}) {
		t.Fatal("incorrect program argument check")
	}
	for _, key := range []string{"EnvironmentVariables", "KeepAlive", "StartInterval", "WorkingDirectory", "Unknown"} {
		b := append(bytes.Clone(data[:len(data)-1]), []byte(`,"`+key+`":{}}`)...)
		if simpleAgent(b, exe, []string{exe}) {
			t.Fatalf("exported %s", key)
		}
	}
	if code := exportCommand([]string{"--include-services", "--dry-run", "--lock-only"}); code != 2 {
		t.Fatalf("mixed export modes: %d", code)
	}
}

func TestTransferredNPMRequiresSelectionAndConfirmation(t *testing.T) {
	h := newMugHarness(t)
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureUserDirs(paths); err != nil {
		t.Fatal(err)
	}
	if err := writeConfig(paths, nil, []byte("[providers]\nnpm = [\"@example/tool\"]\n")); err != nil {
		t.Fatal(err)
	}
	manifest := transferManifest{Version: transferVersion, Platform: "darwin-arm64",
		Media: transferMedia{Tools: []transferTool{{Provider: "npm", Name: "@example/tool", Version: "2.0.1", Commands: []string{"sample"}}}}}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := publishTransferFile(filepath.Join(paths.StateDir, verifiedTransfer), data); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.fakeBin, "npm"), []byte("#!/bin/sh\necho ran > \"$HOME/ran\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := invokeMigrationWithInput(t, h, "yes\n", "sync", "--external")
	if code == 0 || !strings.Contains(out, "mug sync --external @example/tool") {
		t.Fatalf("missing registry review: %d %s %s", code, out, stderr)
	}
	code, out, stderr = invokeMigrationWithInput(t, h, "no\n", "sync", "--external", "@example/tool")
	if code != 0 || !strings.Contains(out, "@example/tool@2.0.1") {
		t.Fatalf("missing pinned request: %d %s %s", code, out, stderr)
	}
	if _, err := os.Stat(filepath.Join(h.home, "ran")); !os.IsNotExist(err) {
		t.Fatal("ran a provider without explicit selection and confirmation")
	}
}

func TestTransferredToolsCompareExistingInstallations(t *testing.T) {
	h := newMugHarness(t)
	paths, _ := pathsForUser()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(ensureUserDirs(paths))
	must(writeConfig(paths, nil, []byte("[providers]\nnpm = [\"@demo/tool\"]\ncargo = [\"rust-tool\"]\nuv = [\"python-tool\"]\n")))
	tools := []transferTool{
		{Provider: "npm", Name: "@demo/tool", Version: "1.2.3", Commands: []string{"demo"}},
		{Provider: "cargo", Name: "rust-tool", Version: "1.2.3", Commands: []string{"rust-bin"}},
		{Provider: "uv", Name: "python-tool", Version: "1.2.3", Commands: []string{"py-bin"}, With: map[string]string{"extra": "4.5.6"}},
	}
	for _, tool := range tools {
		must(os.WriteFile(filepath.Join(h.fakeBin, tool.Provider), []byte("#!/bin/sh\necho ran > \"$HOME/ran\"\n"), 0700))
	}
	record := filepath.Join(paths.StateDir, verifiedTransfer)
	save := func() {
		data, err := json.Marshal(transferManifest{Version: transferVersion, Platform: "darwin-arm64", Media: transferMedia{Tools: tools}})
		must(err)
		must(os.WriteFile(record, data, 0600))
	}
	check := func(args []string, want int, messages ...string) {
		t.Helper()
		code, out, se := invokeMigrationWithInput(t, h, "yes\n", append([]string{"sync", "--external"}, args...)...)
		if code != want {
			t.Fatalf("%v: exit %d: %s%s", args, code, out, se)
		}
		for _, msg := range messages {
			if !strings.Contains(out+se, msg) {
				t.Fatalf("%v: missing %q in %s%s", args, msg, out, se)
			}
		}
		if _, err := os.Lstat(filepath.Join(h.home, "ran")); !os.IsNotExist(err) {
			t.Fatal("unexpected provider execution")
		}
	}
	save()
	check([]string{"--dry-run", "@demo/tool", "rust-tool", "python-tool"}, 0, "@demo/tool@1.2.3", "--bin rust-bin", "python-tool==1.2.3")
	installDemoNPM(t, h)
	writeAttributionExecutable(t, filepath.Join(h.home, ".cargo/bin/rust-bin"))
	must(os.WriteFile(filepath.Join(h.home, ".cargo/.crates2.json"), []byte(`{"installs":{"rust-tool 1.2.3 (registry+https://github.com/rust-lang/crates.io-index)":{"bins":["rust-bin"],"profile":"release"}}}`), 0600))
	root := filepath.Join(h.home, ".local/share/uv/tools/python-tool")
	for _, v := range []string{"python_tool-1.2.3", "extra-4.5.6"} {
		must(os.MkdirAll(filepath.Join(root, "lib/python3.12/site-packages", v+".dist-info"), 0700))
	}
	exe, link := filepath.Join(root, "bin/py-bin"), filepath.Join(paths.BinDir, "py-bin")
	writeAttributionExecutable(t, exe)
	must(os.Symlink(exe, link))
	receipt := filepath.Join(root, "uv-receipt.toml")
	base := "[tool]\nrequirements = [{name = 'python-tool'}]\n[[tool.entrypoints]]\nname = \"py-bin\"\ninstall-path = \"" + link + "\"\n"
	with := strings.Replace(base, "}]", "}, {name = 'extra'}]", 1)
	must(os.WriteFile(receipt, []byte(with), 0600))
	check([]string{"--dry-run"}, 0, "@demo/tool", "rust-tool", "python-tool", "No provider commands")
	must(os.WriteFile(receipt, []byte(base), 0600))
	check([]string{"--dry-run", "python-tool"}, 1, "missing uv requirement extra")
	must(os.WriteFile(receipt, []byte(with), 0600))
	tools[2].With = nil
	save()
	check([]string{"--dry-run", "python-tool"}, 1, "additional uv requirement extra")
	tools[0].Version = "2.0.1"
	tools[1].Commands = []string{"another-bin"}
	tools[2].With = map[string]string{"extra": "4.5.7"}
	save()
	check([]string{"--dry-run", "@demo/tool"}, 1, "1.2.3", "2.0.1", "Keeping")
	for _, args := range [][]string{{"--dry-run"}, nil} {
		check(args, 1, "@demo/tool", "1.2.3", "2.0.1", "rust-bin", "another-bin", "extra", "4.5.6", "4.5.7", "Unresolved: 3")
	}
	must(os.Remove(filepath.Join(h.fakeBin, "npm")))
	tools[0].Version = "1.2.3"
	save()
	check([]string{"--dry-run", "@demo/tool"}, 1, "verify")
	must(os.Remove(record))
	check(nil, 0, "No provider commands")
}

func TestStagedArchivesFollowDestinationChoices(t *testing.T) {
	h := newMugHarness(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	paths, err := pathsForUser()
	must(err)
	must(ensureUserDirs(paths))
	root := filepath.Join(h.home, recoveryFolder)
	must(os.Mkdir(root, 0700))
	media := transferMedia{ArchiveOnly: []string{"one", "two"}}
	for _, file := range []string{"one.dmg", "two.zip", "ordinary.dmg", "setup.pkg"} {
		data := []byte("saved contents of " + file)
		must(os.WriteFile(filepath.Join(root, file), data, 0600))
		media.Archives = append(media.Archives, transferArchive{File: file, Bytes: int64(len(data)), Hash: digestBytes(data)})
	}
	data, err := json.Marshal(transferManifest{Version: transferVersion, Platform: "darwin-arm64", Media: media})
	must(err)
	must(publishTransferFile(filepath.Join(paths.StateDir, verifiedTransfer), data))
	// A transferred copy has no bundle ID. Its name must remain usable
	// even when another app also matches by its first word.
	cfg, err := parseConfig([]byte("[app_store]\n\"org.example.workshop\" = \"One Workshop\"\n"))
	must(err)
	raw, err := media.verifiedConfig(cfg)
	must(err)
	must(writeConfig(paths, nil, raw))
	check := func(want string, count int) {
		t.Helper()
		paths.config, err = readConfig(paths)
		must(err)
		var next transferMedia
		must(next.collectStaged(paths, nil))
		if len(next.Archives) != count || strings.Join(next.ArchiveOnly, ",") != want {
			t.Fatalf("wrong files or restore selection: %+v", next)
		}
		stage := filepath.Join(t.TempDir(), "next")
		must(next.write(paths, stage))
		for _, a := range next.Archives {
			saved, err := os.ReadFile(filepath.Join(stage, a.File))
			if err != nil || a.Hash != digestBytes(saved) {
				t.Fatalf("incorrect re-export of %s: %v", a.File, err)
			}
		}
	}
	check("one,two", 2)
	// An unrelated transfer entry cannot authorize a normal archive or
	// prevent a good entry from showing its saved status.
	stale, err := paths.config.edit("transfer_apps", "ordinary", `ordinary = "archive"`)
	must(err)
	must(writeConfig(paths, raw, stale.raw))
	if code, out, se := h.invoke(t, h.home, "list", "one", "ordinary"); code != 0 || !strings.Contains(out, "Saved (version unknown)") || !strings.Contains(out, "Check copy") {
		t.Fatalf("mixed verified and stale choices: %d %s %s", code, out, se)
	}
	if _, _, err := stagedCopies(paths, []string{"one", "ordinary"}); err == nil {
		t.Fatal("accepted an unverified choice")
	}
	must(writeConfig(paths, stale.raw, raw))
	for _, cmd := range [][]string{{"list", "one"}, {"doctor", "one"}, {"app", "recovery", "one"}, {"app", "list", "-v"}} {
		if code, out, se := h.invoke(t, h.home, cmd...); code != 0 || !strings.Contains(out, "Archive only") {
			t.Fatalf("cannot inspect staged archive %v: %d %s %s", cmd, code, out, se)
		} else if cmd[0] != "app" && strings.Contains(out, "One Workshop") {
			t.Fatalf("also matched an unrelated app: %s", out)
		} else if (cmd[0] == "list" || cmd[1] == "list") && !strings.Contains(out, "Saved (version unknown)") {
			t.Fatalf("missing archive status: %s", out)
		}
	}
	if code, out, se := h.invoke(t, h.home, "app", "restore", "one"); code != 0 || !strings.Contains(out, "mug sync --restore-apps one --dry-run") {
		t.Fatalf("restore guidance: %d %s %s", code, out, se)
	}
	must(changeStagedRecovery(paths, "two", "include", false, false))
	check("one,two", 2)
	must(changeStagedRecovery(paths, "two", "include", true, false))
	check("one", 2)
	for _, name := range []string{"one", "two"} {
		if _, err := paths.config.registerApp("apps", name, name+` = "dmg"`); err == nil {
			t.Fatalf("ordinary registration replaced a transferred app: %s", name)
		}
		if err := (&transferMedia{}).collectStaged(paths, map[string]appChange{name: {}}); err == nil {
			t.Fatalf("export silently skipped a conflicting copy: %s", name)
		}
	}
	if code, out, se := h.invoke(t, h.home, "doctor", "two"); code != 0 || !strings.Contains(out, "Included in bulk restore") {
		t.Fatalf("included transfer: %d %s %s", code, out, se)
	}
	must(os.Remove(filepath.Join(root, "one.dmg")))
	if code, out, se := h.invoke(t, h.home, "list", "one"); code != 0 || !strings.Contains(out, "Check copy") {
		t.Fatalf("missing file shown as saved: %d %s %s", code, out, se)
	}
	if err := (&transferMedia{}).collectStaged(paths, nil); err == nil || !strings.Contains(err.Error(), "mug app recovery one forget") {
		t.Fatalf("missing archive not explained: %v", err)
	}
	if code, out, se := h.invoke(t, h.home, "app", "recovery", "one", "forget", "--apply"); code != 0 {
		t.Fatalf("cannot forget a missing archive: %d %s %s", code, out, se)
	}
	check("", 1)
	if paths.config.storeApps["org.example.workshop"] != "One Workshop" {
		t.Fatal("forget changed the unrelated app")
	}
	for _, kind := range []string{"recovery", "transferred"} {
		code, out, se := h.invoke(t, h.home, "completion", "--targets", kind)
		if code != 0 || strings.Contains(out, "one\t") || !strings.Contains(out, "two\t") || strings.Contains(out, "Archive only") {
			t.Fatalf("stale %s completion: %d %s %s", kind, code, out, se)
		}
	}
	must(changeStagedRecovery(paths, "two", "forget", true, false))
	check("", 0)
	_, err = paths.config.registerApp("apps", "two", `two = "dmg"`)
	must(err)
	if _, err := os.Stat(filepath.Join(root, "two.zip")); err != nil {
		t.Fatal("forget deleted the original archive", err)
	}
	original, err := parseConfig(raw)
	must(err)
	registered, err := original.recordRestoredApp("apps", "one", `one = "dmg"`)
	must(err)
	if registered.transferApps["one"] != "" || registered.transferApps["two"] != "archive" {
		t.Fatal("a local registration must supersede only its own transferred copy")
	}
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return
	}
	// Simulate the records after successful named restores. A retry must
	// skip both without even opening the now missing first archive.
	registered, err = registered.recordRestoredApp("apps", "two", `two = "dmg"`)
	must(err)
	current, err := readConfigFile(paths)
	must(err)
	must(writeConfig(paths, current, registered.raw))
	for _, args := range [][]string{{"one", "--dry-run"}, {"one", "two"}} {
		code, out, se := h.invoke(t, h.home, append([]string{"sync", "--restore-apps"}, args...)...)
		if code != 0 || !strings.Contains(out, "one (already registered)") || !strings.Contains(out, "failed 0") {
			t.Fatalf("retry %v: %d %s %s", args, code, out, se)
		}
	}
}

func TestTransferPreservesSeparateNamesForIdenticalArchives(t *testing.T) {
	f := filepath.Join(t.TempDir(), "both.dmg")
	if err := os.WriteFile(f, []byte("one archive"), 0600); err != nil {
		t.Fatal(err)
	}
	old := storePathPattern
	t.Cleanup(func() { storePathPattern = old })
	storePathPattern = regexp.MustCompile("^" + regexp.QuoteMeta(f) + "$")
	m := transferMedia{ArchiveOnly: []string{"second"}}
	for _, name := range []string{"first", "second"} {
		if err := m.addArchive(name, name, f, digestBytes([]byte("one archive")), true); err != nil {
			t.Fatal(err)
		}
	}
	if len(m.Archives) != 2 || m.validateRequests() != nil {
		t.Fatal("lost an app sharing a source file")
	}
	if err := m.addArchive("first", "first", f, strings.Repeat("b", 64), false); err == nil {
		t.Fatal("accepted conflicting file names")
	}
}

func TestVerifiedFullTransferWithoutMedia(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("Apple Silicon only")
	}
	h := newMugHarness(t)
	dir := t.TempDir()
	state := lockState{Version: lockVersion, Packages: map[string]packageRecord{}}
	lock, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	config, err := transferConfig(state, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(transferManifest{Version: transferVersion, Platform: "darwin-arm64", LockHash: digestBytes(lock), ConfigHash: digestBytes(config)})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"config.toml": config, "transfer.json": manifest, "nixmug.lock": lock} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if code, _, e := h.invoke(t, h.home, "sync", "--from", dir, "--verify", digestBytes(manifest)); code != 0 {
		t.Fatal(e)
	}
	if code, out, e := h.invoke(t, h.home, "sync", "--restore-apps", "--dry-run"); code != 0 || !strings.Contains(out, "No eligible apps") {
		t.Fatalf("%s%s", out, e)
	}
	if _, err := os.Lstat(filepath.Join(h.home, recoveryFolder)); !os.IsNotExist(err) {
		t.Fatal("created an empty recovery folder")
	}
}
