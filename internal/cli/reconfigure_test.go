package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncReconfigureAndRollback(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	installRipgrep(t, h, dir)
	paths, _ := pathsForUser()
	if err := initConfig(paths); err != nil {
		t.Fatal(err)
	}
	path := configPath(paths)
	const wanted = "[packages]\n  ripgrep = { version = \"14.1.1\", channel = \"master\" } # keep\n"
	if err := os.WriteFile(path, []byte(wanted), 0600); err != nil {
		t.Fatal(err)
	}
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	h.setenv(t, "NIXMUG_TEST_MAIN_PROGRAM", "rg")
	if code, out, e := h.invoke(t, dir, "sync", "--dry-run"); code != 0 || !strings.Contains(out, "Change") || h.lock(t)["ripgrep"] != revOne {
		t.Fatalf("preview: %s %s", out, e)
	}
	h.setenv(t, "NIXMUG_FAIL_REV", revTwo)
	if code, _, _ := h.invoke(t, dir, "sync"); code == 0 || h.lock(t)["ripgrep"] != revOne {
		t.Fatal("replaced the old command after a failed build")
	}
	if rg, err := h.runRG(t, dir, h.publicBin+string(os.PathListSeparator)+h.fakeBin); err != nil || rg != "ripgrep 14.1.0" {
		t.Fatalf("previous command unavailable: %q %v", rg, err)
	}
	h.setenv(t, "NIXMUG_FAIL_REV", "")
	for i, args := range [][]string{{"sync"}, {"rollback", "ripgrep"}, {"rollback", "ripgrep"}} {
		if code, _, e := h.invoke(t, dir, args...); code != 0 {
			t.Fatalf("%v: %s", args, e)
		}
		state, _ := loadState(paths)
		cfg, err := readConfig(paths)
		rec := state.Packages["ripgrep"]
		if rec.Revision != []string{revTwo, revOne, revTwo}[i] {
			t.Fatalf("wrong revision after %v: %q", args, rec.Revision)
		}
		if err != nil || cfg.checkRecord("ripgrep", rec) != nil || rec.Previous == nil || !strings.Contains(string(cfg.raw), " # keep") {
			t.Fatalf("config and lock disagree: %v %+v", err, rec)
		}
		if rec.Revision == revTwo && (rec.VersionSpec != "@14.1.1" || rec.NixpkgsRef != "master") {
			t.Fatal("lost exact version or channel")
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != wanted || h.lock(t)["ripgrep"] != revTwo {
		t.Fatalf("did not restore the requested version: %s %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(h.publicBin, "rg")); err != nil {
		t.Fatal(err)
	}
}

func TestAssignmentCommentKeepsOnlyActualComments(t *testing.T) {
	const line = `tool = { flake = "github:example/repo#tool" }  # keep #1`
	if got := assignmentComment(line); got != "  # keep #1" {
		t.Fatalf("wrong comment: %q", got)
	}
}

func TestSyncRepairsUndeclaredLinksAndCountsOnlyValidChanges(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	installRipgrep(t, h, dir)
	paths, _ := pathsForUser()
	if err := initConfig(paths); err != nil {
		t.Fatal(err)
	}
	writeConfig := func(text string) {
		t.Helper()
		if err := os.WriteFile(configPath(paths), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig("[packages]\n")
	link := filepath.Join(h.publicBin, "rg")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if code, out, e := h.invoke(t, dir, "sync", "--dry-run"); code != 0 || !strings.Contains(out, "1 repairs") {
		t.Fatalf("preview: %s %s", out, e)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatal("preview repaired the link")
	}
	if code, _, e := h.invoke(t, dir, "sync"); code != 0 {
		t.Fatal(e)
	}
	if _, err := os.Stat(link); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(configPath(paths)); err != nil || string(b) != "[packages]\n" {
		t.Fatal("changed the declaration")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(link, []byte("other program"), 0700); err != nil {
		t.Fatal(err)
	}
	writeConfig("[packages]\nripgrep = { channel = \"master\" }\n")
	if code, out, e := h.invoke(t, dir, "sync", "--dry-run"); code == 0 || !strings.Contains(out, "0 changes. Unresolved: 1") || strings.Contains(out, "  Change ") {
		t.Fatalf("counted a blocked change: %s %s", out, e)
	}
}
