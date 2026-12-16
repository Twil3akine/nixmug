package macapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallerAppMatchRequiresSameLocationAndNoNewerReceipt(t *testing.T) {
	const id, location = "org.example.app", "Applications/Example.app"
	rec := Installer{Team: "ABCDEFGHIJ", SHA256: strings.Repeat("a", 64), Receipts: map[string]string{id: "1.2"}}
	if rec.matchesReceipt(id, "1.1", location) {
		t.Fatal("regular import accepted a stale receipt")
	}
	rec.App, rec.CDHash = "Example.app", strings.Repeat("b", 40)
	if !rec.matchesReceipt(id, "1.1", location) || rec.matchesReceipt(id, "1.3", location) ||
		rec.matchesReceipt(id, "unknown", location) || rec.matchesReceipt(id, "1.1", "Applications/Other.app") {
		t.Fatal("incorrect receipt match for a self-updated app")
	}
	rec.Receipts["org.example.driver"] = "1.2"
	if rec.matchesReceipt(id, "1.1", location) {
		t.Fatal("accepted a multi-component package")
	}
}

func TestReadInstallerComponents(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"org.example.app", "org.example.driver"} {
		sub := filepath.Join(dir, id+".pkg")
		if err := os.Mkdir(sub, 0700); err != nil {
			t.Fatal(err)
		}
		data := `<pkg-info identifier="` + id + `" version="1.2" install-location="/Applications"><bundle path="./Example.app" id="org.example.app" CFBundleVersion="4" CFBundleShortVersionString="1.2"/></pkg-info>`
		if err := os.WriteFile(filepath.Join(sub, "PackageInfo"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	parts, err := readComponents(dir)
	if err != nil || len(parts) != 2 || len(parts[0].Bundles) != 1 || parts[0].Bundles[0].Build != "4" {
		t.Fatalf("unexpected components: %+v, %v", parts, err)
	}
	if err := os.Link(filepath.Join(dir, "org.example.app.pkg", "PackageInfo"), filepath.Join(dir, "PackageInfo")); err != nil {
		t.Fatal(err)
	}
	if _, err := readComponents(dir); err == nil {
		t.Fatal("duplicate receipt accepted")
	}
}
