package cli

import (
	"bytes"
	"strings"
	"testing"

	"nixmug/internal/macapp"
)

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
