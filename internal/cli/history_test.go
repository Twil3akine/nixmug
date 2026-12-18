package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/macapp"
)

func TestCLIGenerations(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	installRipgrep(t, h, dir)
	run := func(args ...string) string {
		t.Helper()
		code, out, msg := h.invoke(t, dir, args...)
		if code != 0 {
			t.Fatalf("%v: %s %s", args, out, msg)
		}
		return out
	}
	for _, rev := range []string{revTwo, revThree} {
		h.setenv(t, "NIXMUG_TEST_REV", rev)
		run("upgrade", "rg")
	}
	if out := run("list", "rg", "-v"); !strings.Contains(out, "--generation 2") {
		t.Fatal(out)
	}
	if code, _, _ := h.invoke(t, dir, "rollback", "rg", "--generation", "3"); code != 2 {
		t.Fatalf("invalid generation: %d", code)
	}
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	before, err := loadState(paths)
	if err != nil {
		t.Fatal(err)
	}
	roots := projectRoots(before)
	if len(roots) != 3 {
		t.Fatalf("expected three roots: %v", roots)
	}
	run("rollback", "rg", "--generation", "2")
	state, err := loadState(paths)
	rec := state.Packages["ripgrep"]
	if err != nil || rec.Revision != revOne || rec.Previous == nil || rec.Previous.Revision != revThree || rec.Previous.Previous == nil || rec.Previous.Previous.Revision != revTwo {
		t.Fatalf("restore lost a generation: %+v %v", rec, err)
	}
	run("rollback", "rg")
	if got, err := h.runRG(t, dir, h.publicBin+string(os.PathListSeparator)+h.fakeBin); err != nil || got != "ripgrep 14.1.2" {
		t.Fatalf("%q %v", got, err)
	}
	run("rollback", "rg")
	run("upgrade", "rg")
	state, err = loadState(paths)
	rec = state.Packages["ripgrep"]
	if err != nil || rec.Revision != revThree || rec.Previous == nil || rec.Previous.Previous == nil || rec.Previous.Previous.Revision != revTwo {
		t.Fatalf("re-upgrade lost the intermediate version: %+v %v", rec, err)
	}
	for root, output := range projectRoots(state) {
		roots[root] = output
	}
	run("remove", "rg")
	for root := range roots {
		if _, err := os.Lstat(filepath.Join(paths.StateDir, root)); !os.IsNotExist(err) {
			t.Fatalf("root not released: %s", root)
		}
	}
}

func TestRefreshOnUpgradeIsUserOptIn(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	data := []byte("[settings]\nrefresh_apps_on_upgrade = true\n")
	if _, err := parseScopedConfig(data, true); err == nil {
		t.Fatal("project enabled a user-wide change")
	}
	if _, err := parseConfig([]byte("[settings]\nrefresh_apps_on_upgrade = \"true\"")); err == nil {
		t.Fatal("non-boolean setting accepted")
	}
	const mark = "Checking app recovery records"
	if code, out, msg := h.invoke(t, dir, "upgrade"); code != 0 || strings.Contains(out, mark) {
		t.Fatalf("%d %s %s", code, out, msg)
	}
	paths, _ := pathsForUser()
	if err := os.MkdirAll(filepath.Dir(configPath(paths)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath(paths), data, 0600); err != nil {
		t.Fatal(err)
	}
	if code, out, msg := h.invoke(t, dir, "upgrade", "--all"); code != 0 || !strings.Contains(out, mark) {
		t.Fatalf("%d %s %s", code, out, msg)
	}
	if code, out, _ := h.invoke(t, dir, "upgrade", "absent"); code == 0 || strings.Contains(out, mark) {
		t.Fatal("unexpected refresh after a failed or targeted upgrade")
	}
}

func TestInstallerGenerationsAreBounded(t *testing.T) {
	const id = "org.example.tool"
	rec := func(v string, p *macapp.Installer) *macapp.Installer {
		return &macapp.Installer{SHA256: strings.Repeat(v, 64), Team: "ABCDEFGHIJ", Receipts: map[string]string{id: v + ".0"}, Previous: p}
	}
	r := rec("3", rec("2", rec("1", nil)))
	parse := func(p *macapp.Installer) (*userConfig, error) {
		return parseConfig([]byte("[installers]\n" + installerLine(id, *p)))
	}
	cfg, err := parse(r)
	if err != nil || !installerReferenced(cfg.installers, strings.Repeat("1", 64)) {
		t.Fatalf("missing oldest recovery root %v", err)
	}
	if _, err := parse(rec("4", r)); err == nil {
		t.Fatal("unbounded history accepted")
	}
	r.Previous.Previous.Team = "ZYXWVUTSRQ"
	if _, err := parse(r); err == nil {
		t.Fatal("different signer in oldest entry")
	}
}
