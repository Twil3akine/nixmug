package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/testfixture"
)

func TestUpgradeRollbackAndSyncPreserveMasterRef(t *testing.T) {
	h := newMugHarness(t)
	workDir := t.TempDir()
	installRipgrep(t, h, workDir)
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	state, err := loadState(paths)
	if err != nil {
		t.Fatal(err)
	}
	record := state.Packages["ripgrep"]
	record.NixpkgsRef = "master"
	state.Packages["ripgrep"] = record
	if err := saveState(paths, state); err != nil {
		t.Fatal(err)
	}

	baseNix := filepath.Join(h.fakeBin, "nix-base")
	if err := os.Rename(filepath.Join(h.fakeBin, "nix"), baseNix); err != nil {
		t.Fatal(err)
	}
	branchLog := filepath.Join(t.TempDir(), "branch.log")
	wrapper := `#!/bin/sh
printf '%s\n' "$*" >> '` + branchLog + `'
if [ "$1" = flake ]; then
  case "$*" in
    *github:NixOS/nixpkgs/master*) printf '%s\n' '{"locked":{"rev":"` + revThree + `"}}' ;;
    *github:NixOS/nixpkgs/nixpkgs-unstable*) printf '%s\n' '{"locked":{"rev":"` + revTwo + `"}}' ;;
    *) exit 9 ;;
  esac
else
  exec '` + baseNix + `' "$@"
fi
`
	testfixture.WriteExecutable(t, filepath.Join(h.fakeBin, "nix"), wrapper)

	if code, _, stderr := h.invoke(t, workDir, "upgrade", "ripgrep"); code != 0 {
		t.Fatalf("master upgrade failed (%d): %s", code, stderr)
	}
	state, err = loadState(paths)
	if err != nil {
		t.Fatal(err)
	}
	current := state.Packages["ripgrep"]
	if current.Revision != revThree || current.NixpkgsRef != "master" || current.Previous == nil || current.Previous.NixpkgsRef != "master" {
		t.Fatalf("upgrade did not preserve branch history: %#v", current)
	}
	branchCalls, err := os.ReadFile(branchLog)
	if err != nil || !strings.Contains(string(branchCalls), "github:NixOS/nixpkgs/master") || strings.Contains(string(branchCalls), "nixpkgs-unstable") {
		t.Fatalf("upgrade queried wrong branch: %s, %v", branchCalls, err)
	}

	if code, _, stderr := h.invoke(t, workDir, "rollback", "ripgrep"); code != 0 {
		t.Fatalf("rollback failed (%d): %s", code, stderr)
	}
	state, err = loadState(paths)
	if err != nil {
		t.Fatal(err)
	}
	if restored := state.Packages["ripgrep"]; restored.Revision != revOne || restored.NixpkgsRef != "master" {
		t.Fatalf("rollback lost branch: %#v", restored)
	}

	if code, _, stderr := h.invoke(t, workDir, "sync"); code != 0 {
		t.Fatalf("sync failed (%d): %s", code, stderr)
	}
	state, err = loadState(paths)
	if err != nil {
		t.Fatal(err)
	}
	if synced := state.Packages["ripgrep"]; synced.Revision != revOne || synced.NixpkgsRef != "master" {
		t.Fatalf("sync lost branch: %#v", synced)
	}
}

func TestValidatePackageRecordsAcceptOnlySupportedNixpkgsRefs(t *testing.T) {
	for _, ref := range []string{"", "nixpkgs-unstable", "master"} {
		state := lockState{Version: lockVersion, Packages: map[string]packageRecord{
			"ripgrep": {Revision: revOne, NixpkgsRef: ref, Root: "ripgrep-" + revOne, Output: "/nix/store/ripgrep", Commands: []string{"rg"}},
		}}
		if err := validateState(state); err != nil {
			t.Errorf("valid ref %q rejected: %v", ref, err)
		}
	}
	state := lockState{Version: lockVersion, Packages: map[string]packageRecord{
		"ripgrep": {Revision: revOne, NixpkgsRef: "attacker-branch", Root: "ripgrep-" + revOne, Output: "/nix/store/ripgrep", Commands: []string{"rg"}},
	}}
	if err := validateState(state); err == nil {
		t.Fatal("unrecognized nixpkgs ref was accepted")
	}
}
