package macapp

import (
	"os"
	"path/filepath"
	"testing"
)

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
