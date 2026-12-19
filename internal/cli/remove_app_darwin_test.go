//go:build darwin && cgo

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/backup"
	"nixmug/internal/macapp"
)

func localAppFixture(t *testing.T) (*mugHarness, string, string, func(bool, ...string) string) {
	t.Helper()
	tmp, e := filepath.EvalSymlinks(os.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("TMPDIR", tmp)
	h := newMugHarness(t)
	dir := t.TempDir()
	h.setenv(t, "PATH", h.fakeBin+":/usr/bin:/bin")
	app := filepath.Join(h.home, "Applications", "FixtureDemo Tool (Beta).app")
	contents := filepath.Join(app, "Contents")
	if err := os.MkdirAll(filepath.Join(contents, "MacOS"), 0755); err != nil {
		t.Fatal(err)
	}
	meta := []byte(`<?xml version="1.0"?><plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>org.example.nixmug-fixturedemo</string>
<key>CFBundleShortVersionString</key><string>1.2.3</string>
<key>CFBundleVersion</key><string>4</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleExecutable</key><string>fixturedemo</string>
</dict></plist>`)
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), meta, 0644); err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contents, "MacOS", "fixturedemo"), binary, 0755); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", app).CombinedOutput(); err != nil {
		t.Fatalf("sign fixture %v %s", err, output)
	}
	run := func(ok bool, args ...string) string {
		t.Helper()
		code, out, e := h.invoke(t, dir, args...)
		if (code == 0) != ok {
			t.Fatalf("%v returned %d: %s %s", args, code, out, e)
		}
		return out + e
	}
	return h, dir, app, run
}

func TestAppByDisplayNameAndLocalRestore(t *testing.T) {
	h, dir, app, run := localAppFixture(t)
	original := moveAppToTrash
	t.Cleanup(func() { moveAppToTrash = original })
	moveAppToTrash = func(path string) error { return errors.New("simulated failure") }
	run(true, "add", app, "--apply")
	for _, args := range [][]string{{"list", "fixturedemo"}, {"app", "list"}, {"list", "fixturedemo-tool-beta"}} {
		if out := run(true, args...); !strings.Contains(out, "1.2.3") || !strings.Contains(out, "Local copy") {
			t.Fatal(out)
		}
	}
	if out := run(true, "app", "list", "-v"); !strings.Contains(out, "Managed apps (1)") || !strings.Contains(out, "Local copy") || strings.Contains(out, "Archive checks (") {
		t.Fatalf("local app counted incorrectly: %s", out)
	}
	dest := filepath.Join(dir, "restored")
	run(true, "app", "restore", "fixturedemo", "--to", dest)
	run(false, "app", "restore", "fixturedemo", "--to", dest)
	run(true, "remove", "--dry-run", "fixturedemo")
	run(false, "remove", "fixturedemo", "missing")
	run(false, "remove", "fixturedemo")
	run(true, "list", "fixturedemo")
	run(true, "add", "fixturedemo")
	run(false, "remove", "fixturedemo")
	trash := filepath.Join(dir, "trash.app")
	moveAppToTrash = func(path string) error {
		if path != app {
			t.Fatal(path)
		}
		return os.Rename(path, trash)
	}
	run(true, "remove", "--app", "fixturedemo")
	run(false, "app", "list", "fixturedemo")
	if _, err := os.Stat(trash); err != nil || h.lock(t)["fixturedemo"] == "" {
		t.Fatalf("wrong target: %v", err)
	}
	run(true, "backup", "verify", "fixturedemo-tool-beta")
}

func TestPublisherArchiveBlocksConflictingLocalCopies(t *testing.T) {
	h, dir, app, run := localAppFixture(t)
	const name = "fixturedemo-tool-beta"
	path := filepath.Join(h.home, ".local/share/nixmug/apps/apps.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	rec := macapp.Record{
		Name: name, BundleName: filepath.Base(app), BundleID: "org.example.nixmug-fixturedemo",
		InstalledPath: filepath.Join(h.home, "Applications/NixMug", filepath.Base(app)),
		Version:       "1.2.3", BundleVersion: "1.2.3", BundleBuild: "4", SourceURL: "https://example.org/app.dmg",
		DMGSHA256: strings.Repeat("a", 64), DMGSize: 1, StorePath: "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-fixturedemo.dmg",
	}
	data, err := json.Marshal(map[string]any{"version": 1, "apps": map[string]macapp.Record{}, "archived": map[string]macapp.Record{name: rec}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	run(true, "config", "init")
	paths, _ := pathsForUser()
	before, err := readConfig(paths)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", app}, {"add", app, "--apply"}, {"app", "snapshot", "alias", app, "--apply"}} {
		if out := run(false, args...); !strings.Contains(out, "mug app recovery "+name) {
			t.Fatal(out)
		}
	}
	in, err := backup.Inspect(app, "Applications/"+filepath.Base(app), "bundle")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stageBrewAssets(paths, "alias", filepath.Join(dir, "stage"), nil, &in, before); err == nil || !strings.Contains(err.Error(), name) {
		t.Fatalf("Homebrew snapshot conflict: %v", err)
	}
	if after, err := readConfigFile(paths); err != nil || string(after) != string(before.raw) {
		t.Fatal("changed config on conflict", err)
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(data) {
		t.Fatal("changed publisher record on conflict", err)
	}
	if out := run(true, "list", name); !strings.Contains(out, "Archive only") {
		t.Fatal(out)
	}
	run(true, "app", "recovery", name, "forget")

	// A publisher app re-archived after transfer lives only in apps.json.
	// A named retry must keep it, including in a batch with a provider tool.
	if err := os.Mkdir(filepath.Join(h.home, recoveryFolder), 0700); err != nil {
		t.Fatal(err)
	}
	media := transferMedia{ArchiveOnly: []string{name, "other"}}
	for _, file := range []string{name + ".dmg", "other.zip"} {
		media.Archives = append(media.Archives, transferArchive{File: file, Hash: rec.DMGSHA256, Bytes: 1})
	}
	manifest, err := json.Marshal(transferManifest{Version: transferVersion, Platform: "darwin-arm64", Media: media})
	if err != nil {
		t.Fatal(err)
	}
	if err := publishTransferFile(filepath.Join(paths.StateDir, verifiedTransfer), manifest); err != nil {
		t.Fatal(err)
	}
	cfg, err := before.edit("providers", "cargo", `cargo = ["other"]`)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeConfig(paths, before.raw, cfg.raw); err != nil {
		t.Fatal(err)
	}
	if out := run(true, "sync", "--restore-apps", name, "other", "--dry-run"); !strings.Contains(out, "kept 2") {
		t.Fatal(out)
	}
}

func TestReturnedArchiveGuidesReactivation(t *testing.T) {
	_, dir, app, run := localAppFixture(t)
	const name = "fixturedemo-tool-beta"
	run(true, "add", app, "--apply")
	removed := filepath.Join(dir, "removed.app")
	if err := os.Rename(app, removed); err != nil {
		t.Fatal(err)
	}
	run(true, "app", "recovery", name, "archive", "--apply")
	if err := os.Rename(removed, app); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"app", "recovery", name}, {"doctor", name, "-v"}} {
		if out := run(true, args...); !strings.Contains(out, "mug app recovery "+name+" include") {
			t.Fatal(out)
		}
	}
	for _, args := range [][]string{{"remove", name, "--dry-run"}, {"app", "snapshot", "alias", app, "--apply"}, {"app", "install", name}} {
		if out := run(false, args...); !strings.Contains(out, "mug app recovery "+name) {
			t.Fatal(out)
		}
	}
	run(false, "app", "recovery", name, "forget", "--apply")
	run(true, "app", "recovery", name, "include")
	run(true, "app", "recovery", name, "include", "--apply")
	if out := run(true, "list", name); !strings.Contains(out, appSameVersion) {
		t.Fatal(out)
	}
}

func TestMissingAppRecoveryChoicesAndTransfer(t *testing.T) {
	h, dir, app, run := localAppFixture(t)
	run(true, "add", app, "--apply")
	if err := os.Rename(app, filepath.Join(dir, "moved.app")); err != nil {
		t.Fatal(err)
	}
	const name = "fixturedemo-tool-beta"
	cfg := filepath.Join(h.home, ".config/nixmug/config.toml")
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := read(cfg)
	if out := run(false, "remove", "fixturedemo", "--dry-run"); !strings.Contains(out, "mug app recovery") {
		t.Fatal(out)
	}
	if out := run(true, "export", "--dry-run"); !strings.Contains(out, appMissing) || !strings.Contains(out, "restore candidate") || !strings.Contains(out, "--restore-apps NAME") {
		t.Fatal(out)
	}
	run(true, "app", "recovery", "fixturedemo", "archive")
	run(false, "app", "recovery", "fixturedemo", "forget", "--dry-run", "--apply")
	if read(cfg) != before {
		t.Fatal("preview changed the configuration")
	}
	run(true, "app", "recovery", "fixturedemo", "archive", "--apply")
	for _, args := range [][]string{{"list", "fixturedemo"}, {"app", "list"}, {"doctor", "fixturedemo"}} {
		if out := run(true, args...); !strings.Contains(out, "Archive only") || strings.Contains(out, "mug add") {
			t.Fatal(out)
		}
	}
	run(true, "sync", "--dry-run")
	run(true, "backup", "verify", name)
	dest := filepath.Join(dir, "portable")
	if out := run(true, "export", dest); !strings.Contains(out, "Archive only") {
		t.Fatal(out)
	}
	t.Run("same name different app", func(t *testing.T) {
		other, tmp, path, cmd := localAppFixture(t)
		cmd(true, "sync", "--from", dest, "--verify", digestBytes([]byte(read(filepath.Join(dest, "transfer.json")))))
		plist := filepath.Join(path, "Contents", "Info.plist")
		data := strings.Replace(read(plist), "org.example.nixmug-fixturedemo", "org.example.unrelated", 1)
		if err := os.WriteFile(plist, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", path).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		config := filepath.Join(other.home, ".config/nixmug/config.toml")
		before := read(config)
		for _, args := range [][]string{
			{"add", path}, {"add", path, "--apply"},
			{"app", "snapshot", strings.ToUpper(name), path, "--apply"},
			{"add", path, "--from", "catalog:" + name}, {"add", path, "--from", "cask:" + name, "--apply"},
			{"app", "install", name},
		} {
			out := cmd(false, args...)
			if !strings.Contains(out, "already exists") || !strings.Contains(out, "mug app recovery "+name) || read(config) != before {
				t.Fatalf("conflicting registration %v: %s", args, out)
			}
		}
		cmd(true, "app", "snapshot", "other", path, "--apply")
		next := filepath.Join(tmp, "both")
		cmd(true, "export", next)
		var m transferManifest
		if err := json.Unmarshal([]byte(read(filepath.Join(next, "transfer.json"))), &m); err != nil {
			t.Fatal(err)
		}
		if len(m.Media.Copies) != 2 || strings.Join(m.Media.ArchiveOnly, ",") != name {
			t.Fatal("expected both apps and the original archive choice")
		}
		for _, g := range m.Media.Copies {
			if err := g.Items[0].Match(filepath.Join(next, recoveryFolder, g.Name, g.Items[0].Path)); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("destination", func(t *testing.T) {
		other := newMugHarness(t)
		other.setenv(t, "PATH", other.fakeBin+":/usr/bin:/bin")
		digest := digestBytes([]byte(read(filepath.Join(dest, "transfer.json"))))
		if code, out, se := other.invoke(t, dir, "sync", "--from", dest, "--verify", digest); code != 0 || !strings.Contains(out, "Archive only") {
			t.Fatalf("staging: %d %s %s", code, out, se)
		}
		for _, args := range [][]string{{"app", "list"}, {"list", name}, {"doctor", name}, {"app", "recovery", name}} {
			if code, out, se := other.invoke(t, dir, args...); code != 0 || !strings.Contains(out, "Archive only") || !strings.Contains(out, name) || strings.Contains(out, "mug add ") {
				t.Fatalf("transferred %v: %d %s %s", args, code, out, se)
			} else if (args[0] == "list" || args[1] == "list") && !strings.Contains(out, "1.2.3") {
				t.Fatalf("missing transferred version: %s", out)
			}
		}
		for _, args := range [][]string{{"sync", "--restore-apps", "--dry-run"}, {"sync", "--restore-apps"}} {
			if code, out, se := other.invoke(t, dir, args...); code != 0 || !strings.Contains(out, "No eligible apps") || !strings.Contains(out, name) {
				t.Fatalf("bulk: %d %s %s", code, out, se)
			}
		}
		paths, _ := pathsForUser()
		m, err := verifiedRecovery(paths)
		if err != nil {
			t.Fatal(err)
		}
		selected, err := m.applications(filepath.Join(other.home, recoveryFolder), name)
		if err != nil || selected[name].bundle == nil {
			t.Fatalf("cannot select retained app: %v %v", selected, err)
		}
		if _, err := os.Stat(filepath.Join(other.home, "Applications/NixMug", filepath.Base(app))); !os.IsNotExist(err) {
			t.Fatal("bulk restore installed an archived app")
		}
		second := filepath.Join(dir, "second")
		for _, target := range []string{"--dry-run", second} {
			if code, out, se := other.invoke(t, dir, "export", target); code != 0 || !strings.Contains(out, "Archive only  "+name) {
				t.Fatalf("re-export: %d %s %s", code, out, se)
			}
		}
		t.Run("next move", func(t *testing.T) {
			third := newMugHarness(t)
			third.setenv(t, "PATH", third.fakeBin+":/usr/bin:/bin")
			digest := digestBytes([]byte(read(filepath.Join(second, "transfer.json"))))
			if code, out, se := third.invoke(t, dir, "sync", "--from", second, "--verify", digest); code != 0 {
				t.Fatal(out, se)
			}
			if code, out, se := third.invoke(t, dir, "sync", "--restore-apps"); code != 0 || !strings.Contains(out, "No eligible apps") || !strings.Contains(out, name) {
				t.Fatal(out, se)
			}
			copy := filepath.Join(third.home, recoveryFolder, name, selected[name].bundle.Path)
			if err := selected[name].bundle.Match(copy); err != nil {
				t.Fatal(err)
			}
		})
		if err := os.Remove(filepath.Join(selected[name].source, "Contents/MacOS/fixturedemo")); err != nil {
			t.Fatal(err)
		}
		if code, out, se := other.invoke(t, dir, "doctor", name); code == 0 || !strings.Contains(se, "mug app recovery "+name+" forget") {
			t.Fatalf("damaged transfer: %d %s %s", code, out, se)
		}
		bad := filepath.Join(dir, "bad")
		for _, target := range []string{"--dry-run", bad} {
			if code, out, se := other.invoke(t, dir, "export", target); code == 0 || !strings.Contains(se, "mug app recovery "+name+" forget") {
				t.Fatalf("damaged copy: %d %s %s", code, out, se)
			}
		}
		if _, err := os.Stat(bad); !os.IsNotExist(err) {
			t.Fatal("published an incomplete export")
		}
		if code, out, se := other.invoke(t, dir, "app", "recovery", name, "forget", "--apply"); code != 0 {
			t.Fatal(out, se)
		}
		if code, out, se := other.invoke(t, dir, "sync", "--restore-apps", name, "--dry-run"); code == 0 || !strings.Contains(se, "no transferred app") {
			t.Fatalf("forgotten copy selected: %d %s %s", code, out, se)
		}
		if code, out, se := other.invoke(t, dir, "export", "--dry-run"); code != 0 || !strings.Contains(out, "0 groups, 0 apps") {
			t.Fatalf("forgotten copy: %d %s %s", code, out, se)
		}
	})
	run(true, "app", "recovery", name, "include", "--apply")
	if out := run(true, "export", "--dry-run"); !strings.Contains(out, "restore candidate") {
		t.Fatal(out)
	}
	run(true, "app", "recovery", name, "forget", "--apply")
	run(false, "app", "list", name)
	if out := run(true, "export", "--dry-run"); strings.Contains(out, name) || !strings.Contains(out, "0 groups, 0 apps") {
		t.Fatal(out)
	}
	run(true, "backup", "verify", name)
}

func TestArchivedAppIntegrityAndVersionHints(t *testing.T) {
	_, dir, app, run := localAppFixture(t)
	run(true, "add", app, "--apply")
	run(false, "app", "recovery", "fixturedemo", "forget", "--apply")
	info := filepath.Join(app, "Contents", "Info.plist")
	data, err := os.ReadFile(info)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ from, to, want string }{
		{"1.2.3", "1.2.4", appDifferentVersion},
		{">4<", ">5<", appDifferentBuild},
		{"org.example", "org.unexpected", appDifferentID},
		{"<plist", "<broken", appUnreadable},
	} {
		if err := os.WriteFile(info, []byte(strings.Replace(string(data), c.from, c.to, 1)), 0644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"list", "fixturedemo"}, {"app", "list"}} {
			out := run(true, args...)
			if !strings.Contains(out, c.want) || strings.Contains(out, "mug add ") != (c.want == appDifferentBuild || c.want == appDifferentVersion) {
				t.Fatal(out)
			}
		}
		if out := run(true, "export", "--dry-run"); (c.want == appDifferentID || c.want == appUnreadable) && !strings.Contains(out, c.want) {
			t.Fatal(out)
		}
	}
	if err := os.Rename(app, filepath.Join(dir, "removed.app")); err != nil {
		t.Fatal(err)
	}
	run(true, "app", "recovery", "fixturedemo", "archive", "--apply")
	paths, _ := pathsForUser()
	paths.config, err = readConfig(paths)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := appChanges(paths)
	if err != nil {
		t.Fatal(err)
	}
	saved := changes["fixturedemo-tool-beta"].savedPath
	if saved == "" || !strings.HasPrefix(saved, paths.Home+"/") {
		t.Fatal("missing test copy")
	}
	if err := os.Remove(filepath.Join(saved, "Contents/MacOS/fixturedemo")); err != nil {
		t.Fatal(err)
	}
	if len(archiveProblems(paths, paths.config)) != 1 {
		t.Fatal("archive corruption went undetected")
	}
	run(false, "doctor", "fixturedemo")
	run(false, "sync", "--dry-run")
	run(false, "app", "recovery", "fixturedemo", "include", "--apply")
}

func TestRemovalProtectsReplacedStandaloneLauncher(t *testing.T) {
	localAppFixture(t)
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureUserDirs(paths); err != nil {
		t.Fatal(err)
	}
	const bundle = "/Applications/NixMugFixture.app"
	input, err := backup.Inspect(bundle+"/Contents/MacOS/demo", ".local/bin/demo", "link")
	if err != nil {
		t.Fatal(err)
	}
	id, err := backupStore(paths).Save("launcher", []backup.Input{input})
	if err != nil {
		t.Fatal(err)
	}
	paths.config = &userConfig{recovery: map[string]string{"launcher": id}}
	link := filepath.Join(paths.BinDir, "demo")
	if err := os.Symlink("/bin/true", link); err != nil {
		t.Fatal(err)
	}
	app := managedApp{appChange: appChange{path: bundle, name: "demo"}, section: "apps"}
	if _, _, err := app.removalRecovery(paths); err == nil || !strings.Contains(err.Error(), "cannot verify the recorded command link") {
		t.Fatalf("unexpected removal plan error: %v", err)
	}
	if target, err := os.Readlink(link); err != nil || target != "/bin/true" {
		t.Fatalf("replaced launcher changed: %q %v", target, err)
	}
}

func TestMissingAppDiagnosisKeepsIndependentWarnings(t *testing.T) {
	_, _, app, _ := localAppFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	paths, err := pathsForUser()
	must(err)
	must(ensureUserDirs(paths))
	store := backupStore(paths)
	bundle, err := backup.Inspect(app, "Applications/"+filepath.Base(app), "bundle")
	must(err)
	id, err := store.Save("long-internal-name", []backup.Input{bundle})
	must(err)
	target := "/" + bundle.Path + "/Contents/MacOS/fixturedemo"
	link, err := backup.Inspect(target, ".local/bin/demo", "link")
	must(err)
	linkID, err := store.Save("launcher", []backup.Input{link})
	must(err)
	paths.config = &userConfig{recovery: map[string]string{"long-internal-name": id, "launcher": linkID}}
	command := filepath.Join(paths.Home, link.Path)
	must(os.Symlink(target, command))
	inspect := func() []string {
		t.Helper()
		var report inventoryReport
		items := collectRecovery(context.Background(), paths, paths.config, &report, nil)
		missingAppHints(paths, items)
		var health healthReport
		health.inspectInventory(items, paths.config, false)
		if len(health.Issues) != 1 || !strings.Contains(health.Issues[0], "mug app recovery fixturedemo-tool-beta") || len(health.Review) != 0 {
			t.Fatalf("missing app reported incorrectly: %+v", health)
		}
		return report.Warnings
	}
	if warnings := inspect(); len(warnings) != 0 {
		t.Fatalf("duplicate diagnosis: %v", warnings)
	}
	must(os.Remove(command))
	must(os.WriteFile(command, []byte("replacement"), 0600))
	saved, err := store.BundlePath(bundle.Item)
	must(err)
	must(os.Remove(filepath.Join(saved, "Contents/MacOS/fixturedemo")))
	warnings := strings.Join(inspect(), "\n")
	if !strings.Contains(warnings, "backup verify launcher") || !strings.Contains(warnings, "backup verify long-internal-name") {
		t.Fatalf("lost a separate problem: %s", warnings)
	}
}
