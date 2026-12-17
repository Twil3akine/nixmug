package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncRequiresVerifiedRecoveryWhenLockIsLost(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	installRipgrep(t, h, dir)
	if code, _, err := h.invoke(t, dir, "config", "init"); code != 0 {
		t.Fatal(err)
	}
	if err := os.Rename(h.stateFile, h.stateFile+".saved"); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(h.publicBin, "rg")
	target, err := os.Readlink(public)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"sync", "--dry-run"}, {"sync"}, {"config", "check"}} {
		if code, _, stderr := h.invoke(t, dir, args...); code == 0 || !strings.Contains(stderr, "sync --recover") {
			t.Fatalf("missing recovery hint for %v: %s", args, stderr)
		}
	}
	// Fake builds live outside /nix/store, so these links cannot prove ownership.
	if code, _, _ := h.invoke(t, dir, "sync", "--recover", "--apply"); code == 0 {
		t.Fatal("trusted a non-store target")
	}
	if _, err := os.Lstat(h.stateFile); !os.IsNotExist(err) {
		t.Fatal("created a lock without evidence")
	}
	if after, err := os.Readlink(public); err != nil || after != target {
		t.Fatal("changed an unverified link")
	}
}

func TestSyncChecksNewAliasConflictsBeforeBuilding(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	if code, _, err := h.invoke(t, dir, "config", "init"); code != 0 {
		t.Fatal(err)
	}
	paths, _ := pathsForUser()
	if err := os.WriteFile(configPath(paths), []byte("[aliases]\nnode22 = \"nodejs@22\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.publicBin, "node22"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"sync", "--dry-run"}, {"sync"}} {
		if code, _, stderr := h.invoke(t, dir, args...); code == 0 || !strings.Contains(stderr, "node22 already exists") {
			t.Fatalf("conflict missed for %v: %s", args, stderr)
		}
	}
	if log, _ := os.ReadFile(h.logFile); strings.Contains(string(log), "build ") {
		t.Fatal("built a conflicting package")
	}
}
