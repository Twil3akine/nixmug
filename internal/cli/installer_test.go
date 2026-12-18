package cli

import (
	"reflect"
	"strings"
	"testing"

	"nixmug/internal/macapp"
)

func TestInstallerRecordsKeepAllReceipts(t *testing.T) {
	cfg, err := parseConfig([]byte("[packages]\nfish = \"*\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	const name = "org.example.tool"
	rec := macapp.Installer{Team: "ABCDEFGHIJ", SHA256: strings.Repeat("1", 64), Receipts: map[string]string{name: "1.0", "org.example.driver": "2.1"}}
	rec.Source = "https://example.com/tool-{version}.pkg"
	line := installerLine(name, rec)
	next, err := cfg.edit("installers", name, line)
	if err != nil || !reflect.DeepEqual(next.installers[name], rec) || !reflect.DeepEqual(cfg.packages, next.packages) {
		t.Fatalf("record did not round trip: %v", err)
	}
	for _, invalid := range []string{
		strings.Replace(line, "org.example.driver", "-option", 1),
		strings.Replace(line, rec.SHA256, "../installer.pkg", 1),
		line + "\n" + strings.Replace(line, name, "org.example.driver", 1),
	} {
		if _, err := parseConfig([]byte("[installers]\n" + invalid)); err == nil {
			t.Fatal("invalid or duplicate record was accepted")
		}
	}
}

func TestInstallerSignedAppConfig(t *testing.T) {
	const name = "org.example.app"
	rec := macapp.Installer{Team: "ABCDEFGHIJ", SHA256: strings.Repeat("1", 64), Receipts: map[string]string{name: "1.2"}, App: "Example.app", CDHash: strings.Repeat("a", 40)}
	raw := "[installers]\n" + installerLine(name, rec)
	cfg, err := parseConfig([]byte(raw))
	if err != nil || !reflect.DeepEqual(cfg.installers[name], rec) {
		t.Fatalf("signed app match did not round trip: %v", err)
	}
	for _, bad := range []string{
		strings.Replace(raw, name, "org.example.unknown", 1),
		strings.Replace(raw, rec.App, "../Other.app", 1),
		strings.Replace(raw, rec.CDHash, "invalid", 1),
		strings.Replace(raw, "cdhash =", "extra =", 1),
	} {
		if _, err := parseConfig([]byte(bad)); err == nil {
			t.Fatal("invalid signed app match was accepted")
		}
	}
}

func TestInstallerHistoryPreservesOneEarlierRelease(t *testing.T) {
	const id = "org.example.app"
	old := macapp.Installer{Team: "ABCDEFGHIJ", SHA256: strings.Repeat("1", 64), Receipts: map[string]string{id: "1.0"}, App: "Example.app", CDHash: strings.Repeat("a", 40)}
	next := macapp.Installer{Team: old.Team, SHA256: strings.Repeat("2", 64), Receipts: map[string]string{id: "1.1"}, App: old.App, CDHash: strings.Repeat("b", 40), Previous: &old}
	cfg, err := parseConfig([]byte("[installers]\n" + installerLine(id, old)))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err = cfg.edit("installers", id, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err = cfg.edit("installers", id, installerLine(id, next))
	if err != nil || !reflect.DeepEqual(cfg.installers[id], next) || !installerReferenced(cfg.installers, old.SHA256) {
		t.Fatalf("previous recovery record lost: %v", err)
	}
	for _, change := range []func(*macapp.Installer){
		func(r *macapp.Installer) { r.Team = "ZYXWVUTSRQ" },
		func(r *macapp.Installer) { r.App = "Another.app" },
		func(r *macapp.Installer) { r.Receipts = map[string]string{id: "0.9"} },
		func(r *macapp.Installer) { r.Receipts = map[string]string{id: "1.0"} },
		func(r *macapp.Installer) { r.Receipts = map[string]string{id: "1.1", "org.example.other": "1"} },
		func(r *macapp.Installer) { r.Previous = &next },
	} {
		bad := next
		change(&bad)
		if _, err := parseConfig([]byte("[installers]\n" + installerLine(id, bad))); err == nil {
			t.Fatal("incompatible installer history accepted")
		}
	}
}
