package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLatestRevisionForRefUsesOnlyRequestedPublicBranch(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(root, "nix.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >> '` + log + `'
case "$*" in
  *github:NixOS/nixpkgs/master*) printf '%s\n' '{"locked":{"rev":"` + revThree + `"}}' ;;
  *github:NixOS/nixpkgs/nixpkgs-unstable*) printf '%s\n' '{"locked":{"rev":"` + revTwo + `"}}' ;;
  *) exit 7 ;;
esac
`
	writeExecutable(t, filepath.Join(bin, "nix"), script)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	t.Setenv("HOME", root)
	got, err := latestRevisionForRef("master")
	if err != nil || got != revThree {
		t.Fatalf("latestRevisionForRef(master) = %q, %v", got, err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "github:NixOS/nixpkgs/master") || strings.Contains(string(data), "nixpkgs-unstable") {
		t.Fatalf("requested branch was not isolated: %s", data)
	}
	if _, err := latestRevisionForRef("nixos-unstable"); err == nil {
		t.Fatal("unsupported branch was accepted")
	}
}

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
	writeExecutable(t, filepath.Join(h.fakeBin, "nix"), wrapper)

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

func TestMasterLookupFailureNeverQueriesAnotherBranch(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(root, "calls")
	writeExecutable(t, filepath.Join(bin, "nix"), `#!/bin/sh
printf 'nix %s\n' "$*" >> '`+log+`'
printf '%s\n' 'error: master is unavailable' >&2
exit 9
`)
	writeExecutable(t, filepath.Join(bin, "git"), `#!/bin/sh
printf 'git %s\n' "$*" >> '`+log+`'
exit 9
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	t.Setenv("HOME", root)
	if _, err := latestRevisionForRef("master"); err == nil {
		t.Fatal("failed master lookup reported success")
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	calls := string(data)
	if !strings.Contains(calls, "github:NixOS/nixpkgs/master") || strings.Contains(calls, "nixpkgs-unstable") || strings.Contains(calls, "git ") {
		t.Fatalf("failed master lookup fell back or queried another branch: %s", calls)
	}
}

func TestNixpkgsRefValidationAcceptsLegacyAndKnownBranches(t *testing.T) {
	for _, ref := range []string{"", "nixpkgs-unstable", "master"} {
		if !validNixpkgsRef(ref) {
			t.Errorf("validNixpkgsRef(%q) = false", ref)
		}
	}
	for _, ref := range []string{"nixos-unstable", "github:NixOS/nixpkgs/master", "../../master"} {
		if validNixpkgsRef(ref) {
			t.Errorf("validNixpkgsRef(%q) = true", ref)
		}
	}
}

func TestGitRateLimitFallbackKeepsMasterBranch(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(root, "git.log")
	script := `#!/bin/sh
printf '%s\n' "$*" > '` + log + `'
printf '%s\t%s\n' '` + revThree + `' 'refs/heads/master'
`
	writeExecutable(t, filepath.Join(bin, "git"), script)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	got, err := latestRevisionFromGitForRef("master")
	if err != nil || got != revThree {
		t.Fatalf("latestRevisionFromGitForRef(master) = %q, %v", got, err)
	}
	args, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(args), "refs/heads/master") || strings.Contains(string(args), "nixpkgs-unstable") {
		t.Fatalf("git fallback used wrong branch: %s, %v", args, err)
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
