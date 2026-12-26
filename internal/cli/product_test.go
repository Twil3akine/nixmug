package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/macapp"
)

func TestZenLocalRecoveryComparesOnlyNumericBetaReleases(t *testing.T) {
	const zen = "app.zen-browser.zen"
	for _, tc := range []struct {
		id, old, next string
		want          bool
	}{
		{zen, "1.26b", "1.28b", true},
		{zen, "1.9b", "1.10b", true},
		{zen, "1.28b", "1.26b", false},
		{zen, "1.26b", "1.28", false},
		{zen, "1.26b", "1.28a", false},
		{zen, "1.26b", "1.28bb", false},
		{"org.example.other", "1.26b", "1.28b", false},
		{"org.example.other", "1.26", "1.28", true},
	} {
		ch := appChange{bundleID: tc.id, oldVersion: tc.old, oldBuild: "100"}
		next := inventoryPlist{ID: tc.id, Version: tc.next, Build: "101"}
		if ch.isUpgrade(next) != tc.want {
			t.Errorf("%s: %s to %s, want upgrade=%t", tc.id, tc.old, tc.next, tc.want)
		}
	}
	ch := appChange{bundleID: zen, oldVersion: "1.26b", record: &macapp.Record{}}
	if ch.isUpgrade(inventoryPlist{ID: zen, Version: "1.28b"}) {
		t.Fatal("applied the local beta rule to a publisher archive")
	}
}

func TestProductLookupKeepsRolesAndChecksIdentity(t *testing.T) {
	const receipt = "org.example.pkg"
	pkg := installerRecord(userPaths{StateDir: "/state"}, receipt, macapp.Installer{
		App: "Studio.app", Receipts: map[string]string{receipt: "2.0"},
	})
	pkg.BundleID, pkg.Installed = "org.example.studio", "2.1"
	pkg.Changed, pkg.Status, pkg.refreshCandidate = true, "changed", true
	items := []inventoryItem{
		{Name: "studio", Kind: "cli", Version: "1"},
		{Name: "studio-gui", Kind: "app", Path: pkg.Application, BundleID: pkg.BundleID, Version: pkg.Installed},
		pkg,
		{Name: "other", Kind: "app", Path: "/Other/Studio.app", BundleID: "org.other.studio"},
		{Name: "replaced", Kind: "app", Path: pkg.Application, BundleID: "org.example.other"},
	}
	linkInstallerAliases(items)
	byID, missing := selectInventory(items, []string{receipt})
	if len(missing) != 0 || len(byID) != 2 || byID[0].Name != "studio-gui" || byID[1].Path != pkg.Path ||
		items[2].matchesName("other") || items[2].matchesName("replaced") {
		t.Fatalf("wrong identity or installer location: %+v", byID)
	}
	byName, _ := selectInventory(items[:3], []string{"studio"})
	if len(byName) != 3 || byName[2].Version != "2.0" || byName[2].Installed != "2.1" {
		t.Fatalf("unexpected product records: %+v", byName)
	}
	var out bytes.Buffer
	printInventory(&out, inventoryReport{Items: byName}, true)
	for _, want := range []string{"Studio PKG", "installed 2.1", "mug sync --refresh-apps --dry-run"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %s", want, out.String())
		}
	}
	bare := installerRecord(userPaths{}, "org.example.studio.install", macapp.Installer{})
	if bare.matchesName("studio") || bare.Application != "" || bare.matchesName("") {
		t.Fatal("a receipt alone is not an app identity")
	}
}

func TestExtensionDifferenceIsNotARecoveryUpdate(t *testing.T) {
	app := inventoryItem{Name: "studio", Kind: "app", Version: "2.1", Status: "current", Extensions: []macapp.ExtensionCheck{
		{State: "different", Bundled: "1.0", Build: "11", Registered: "1.0", RegisteredBuild: "11", ProcessVersion: "1.0", ProcessBuild: "10"},
	}}
	items := []inventoryItem{app}
	var h healthReport
	h.inspectInventory(items, nil, false)
	var out bytes.Buffer
	printInventory(&out, inventoryReport{Items: items}, false)
	if len(h.Review) != 1 || len(h.Issues) != 0 || !strings.Contains(h.Review[0], "1.0 (10)") ||
		!strings.Contains(out.String(), "Versions differ") || !strings.Contains(out.String(), "Differences from records: 0") {
		t.Fatalf("%+v\n%s", h, out.String())
	}
}

func TestDoctorReportsUnverifiedExtensionsAndPendingChanges(t *testing.T) {
	for _, tc := range []struct {
		check          macapp.ExtensionCheck
		issues, review int
		message        string
	}{
		{macapp.ExtensionCheck{State: "unknown"}, 1, 0, "Unable to verify"},
		{macapp.ExtensionCheck{State: "unknown", Bundled: "1"}, 0, 1, "registration unknown"},
		{macapp.ExtensionCheck{State: "pending", Pending: true, Bundled: "1"}, 0, 1, "activation pending"},
		{macapp.ExtensionCheck{State: "different", Unregistered: true, Bundled: "2", ProcessVersion: "1"}, 0, 1, "no active registration"},
	} {
		items := []inventoryItem{{Name: "Studio", Kind: "app", Status: "current", Extensions: []macapp.ExtensionCheck{tc.check}}}
		var h healthReport
		h.inspectInventory(items, nil, false)
		var output bytes.Buffer
		printInventory(&output, inventoryReport{Online: true, Items: items}, false)
		if len(h.Issues) != tc.issues || len(h.Review) != tc.review || !strings.Contains(output.String(), tc.message) ||
			tc.check.State == "unknown" && !strings.Contains(output.String(), "Unknown or missing: 1") {
			t.Errorf("%+v\n%s", h, output.String())
		}
	}
}

func TestManagedAppDiagnosticsAndCompletion(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	cfg := filepath.Join(h.home, ".config", "nixmug", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0700); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"[invalid", "[app_store]\n\"org.example.nixmug.fixture\" = \"Example Studio\"\n"} {
		if err := os.WriteFile(cfg, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		code, out, msg := h.invoke(t, dir, "doctor", "Example Studio")
		if code != 1 || strings.Contains(msg, "doctor requires") || strings.Contains(out, "registered") {
			t.Fatalf("doctor: %d %s %s", code, out, msg)
		}
	}
	if code, out, err := h.invoke(t, dir, "completion", "--targets", "archives"); code != 0 || out != "" {
		t.Fatalf("archives: %d %s %s", code, out, err)
	}
	if code, out, err := h.invoke(t, dir, "completion", "--targets", "apps"); code != 0 || !strings.Contains(out, "Example Studio") {
		t.Fatalf("apps: %d %s %s", code, out, err)
	}
}

func TestRestoreHintsResolveOneApp(t *testing.T) {
	apps := []managedApp{
		{title: "Studio", appChange: appChange{name: "studio", bundleID: "org.example.Studio"}},
		{title: "Studio Preview", appChange: appChange{name: "studio-preview", bundleID: "org.example.StudioPreview"}},
	}
	for _, a := range apps {
		key := a.lookupKey(apps)
		target, err := appChoice(matchingApps(apps, key), key)
		if err != nil || target.bundleID != a.bundleID {
			t.Fatalf("hint %q did not select %s: %v", key, a.title, err)
		}
	}
}

func TestConfigCheckAcceptsNewArchivesFromOriginalRegistrations(t *testing.T) {
	h := newMugHarness(t)
	paths, _ := pathsForUser()
	if err := writeConfig(paths, nil, []byte("[apps]\nstudio = \"catalog\"\neditor = \"cask\"\n")); err != nil {
		t.Fatal(err)
	}
	apps := map[string]macapp.Record{}
	for _, name := range []string{"studio", "editor"} {
		rec := macapp.Record{
			Name: name, BundleName: name + ".app", BundleID: "org.example." + name, Version: "2", BundleVersion: "2",
			DMGSHA256: strings.Repeat("a", 64), DMGSize: 10, StorePath: "/nix/store/saved-" + name,
			InstalledPath: filepath.Join(paths.Home, "Applications", "NixMug", name+".app"),
			SourceKind:    "electron-update", SourceURL: "https://downloads.example.org/release.dmg",
		}
		if name == "studio" {
			rec.SourceCatalog = "personal"
		} else {
			rec.SourceToken = name
		}
		apps[name] = rec
	}
	data, err := json.Marshal(map[string]any{"version": 1, "apps": apps})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(paths.StateDir, "apps")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "apps.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if code, out, msg := h.invoke(t, t.TempDir(), "config", "check"); code != 0 {
		t.Fatalf("config check: %d %s %s", code, out, msg)
	}
}
