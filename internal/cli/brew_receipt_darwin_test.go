//go:build darwin && cgo

package cli

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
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

func TestFontTransferKeepsInstalledFileAndCanRecoverIt(t *testing.T) {
	h := newMugHarness(t)
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureUserDirs(paths); err != nil {
		t.Fatal(err)
	}
	raw := []byte("[providers]\ncask = [\"font-example\"]\n")
	if err := writeConfig(paths, nil, raw); err != nil {
		t.Fatal(err)
	}
	paths.config, err = readConfig(paths)
	if err != nil {
		t.Fatal(err)
	}
	next, err := paths.config.withoutCask("font-example")
	if err != nil {
		t.Fatal(err)
	}
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := fixtureCask(t, prefix, "font-example", `[{"font":["Sample.ttf"]}]`)
	rel := "Library/Fonts/Sample.ttf"
	file := filepath.Join(h.home, rel)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("font"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, filepath.Join(dir, "1.0", "Sample.ttf")); err != nil {
		t.Fatal(err)
	}
	plan, err := readBrewCask(prefix, "font-example")
	if err != nil {
		t.Fatal(err)
	}
	a, err := brewAssets(prefix, plan)
	if err != nil || len(a) != 1 {
		t.Fatal(err)
	}
	if err := archiveWithAssets(paths, prefix, plan, next, a, nil); err != nil {
		t.Fatal(err)
	}
	cfg, err := readConfig(paths)
	if err != nil {
		t.Fatal(err)
	}
	s := backupStore(paths)
	g, err := s.Load("font-example", cfg.recovery["font-example"])
	if err != nil || len(g.Items) != 1 || g.Items[0].Path != rel || g.Items[0].Match(file) != nil || s.Verify(g) != nil {
		t.Fatal("no usable font recovery", err)
	}
}

func TestRecoverBrewAfterRegistrationMove(t *testing.T) {
	newMugHarness(t)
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
	root := fixtureCask(t, prefix, "demo", `[{"app":["Demo.app"]}]`)
	if err := os.Symlink("/Applications/Demo.app", filepath.Join(root, "1.0", "Demo.app")); err != nil {
		t.Fatal(err)
	}
	plan, err := readBrewCask(prefix, "demo")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(prefix, "demo-interrupted")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := makeBrewJournal(paths, prefix, dir, plan, next, nil); err != nil {
		t.Fatal(err)
	}
	if err := writeConfig(paths, raw, next.raw); err != nil {
		t.Fatal(err)
	}
	paths.config = next
	if err := os.Rename(root, filepath.Join(dir, "demo")); err != nil {
		t.Fatal(err)
	}
	if err := recoverBrewWithConsent(paths, prefix, dir, false, nil); err != nil {
		t.Fatal(err)
	}
	for _, answer := range []string{"no\n", ""} {
		if err := recoverBrewWithConsent(paths, prefix, dir, true, bufio.NewReader(strings.NewReader(answer))); err == nil {
			t.Fatal("recovered without confirmation")
		}
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatal("preview made a change")
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := resumeBrewRollback(paths, prefix, dir, true); err == nil {
		t.Fatal("replaced a new registration")
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := recoverBrewWithConsent(paths, prefix, dir, true, bufio.NewReader(strings.NewReader("yes\n"))); err != nil {
		t.Fatal(err)
	}
	if after, err := readBrewCask(prefix, "demo"); err != nil || after != plan {
		t.Fatal("registration not restored")
	}
	if cfg, err := readConfig(paths); err != nil || string(cfg.raw) != string(raw) {
		t.Fatal("config not restored")
	}
}
