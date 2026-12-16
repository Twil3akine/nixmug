//go:build darwin && cgo

package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestArchiveBrewCaskPreservesAppAndRollsBackOnChangedConfig(t *testing.T) {
	h := newMugHarness(t)
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureUserDirs(paths); err != nil {
		t.Fatal(err)
	}
	raw := []byte("[providers]\ncask = [\"demo\"]\n")
	if err := writeConfig(paths, nil, raw); err != nil {
		t.Fatal(err)
	}
	paths.config, err = readConfig(paths)
	if err != nil {
		t.Fatal(err)
	}
	next, err := paths.config.withoutCask("demo")
	if err != nil {
		t.Fatal(err)
	}
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := fixtureCask(t, prefix, "demo", `[{"app":["Demo.app"]}]`)
	if err := os.Symlink("/Applications/Demo.app", filepath.Join(dir, "1.0", "Demo.app")); err != nil {
		t.Fatal(err)
	}
	plan, err := readBrewCask(prefix, "demo")
	if err != nil {
		t.Fatal(err)
	}
	edited := []byte("# edited\n[providers]\ncask = [\"demo\"]\n")
	if err := writeConfig(paths, raw, edited); err != nil {
		t.Fatal(err)
	}
	if err := archiveBrewCask(paths, prefix, plan, next); err == nil {
		t.Fatal("accepted edited config")
	}
	if got, err := readBrewCask(prefix, "demo"); err != nil || got != plan {
		t.Fatalf("not rolled back: %v", err)
	}
	if err := writeConfig(paths, edited, raw); err != nil {
		t.Fatal(err)
	}
	if err := archiveBrewCask(paths, prefix, plan, next); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatal("old registration is still present")
	}
	links, err := filepath.Glob(filepath.Join(h.home, ".local/share/nixmug/homebrew-backups/demo-*/demo/1.0/Demo.app"))
	if err != nil || len(links) != 1 {
		t.Fatalf("missing backed-up Cask: %v %v", links, err)
	}
	if target, err := os.Readlink(links[0]); err != nil || target != "/Applications/Demo.app" {
		t.Fatal("changed app link")
	}
	if cfg, err := readConfig(paths); err != nil || len(cfg.providers) != 0 {
		t.Fatalf("wrong provider config: %v", err)
	}
}
