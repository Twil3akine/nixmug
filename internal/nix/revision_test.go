package nix

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/testfixture"
)

func TestLatestRevisionForRefUsesOnlyRequestedPublicBranch(t *testing.T) {
	revTwo, revThree := strings.Repeat("2", 40), strings.Repeat("3", 40)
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
	testfixture.WriteExecutable(t, filepath.Join(bin, "nix"), script)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	t.Setenv("HOME", root)
	got, err := LatestRevisionForRef("master")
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
	if _, err := LatestRevisionForRef("nixos-unstable"); err == nil {
		t.Fatal("unsupported branch was accepted")
	}
}

func TestMasterLookupFailureNeverQueriesAnotherBranch(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(root, "calls")
	testfixture.WriteExecutable(t, filepath.Join(bin, "nix"), `#!/bin/sh
printf 'nix %s\n' "$*" >> '`+log+`'
printf '%s\n' 'error: master is unavailable' >&2
exit 9
`)
	testfixture.WriteExecutable(t, filepath.Join(bin, "git"), `#!/bin/sh
printf 'git %s\n' "$*" >> '`+log+`'
exit 9
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	t.Setenv("HOME", root)
	if _, err := LatestRevisionForRef("master"); err == nil {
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
		if !ValidRef(ref) {
			t.Errorf("validNixpkgsRef(%q) = false", ref)
		}
	}
	for _, ref := range []string{"nixos-unstable", "github:NixOS/nixpkgs/master", "../../master"} {
		if ValidRef(ref) {
			t.Errorf("validNixpkgsRef(%q) = true", ref)
		}
	}
}

func TestGitRateLimitFallbackKeepsMasterBranch(t *testing.T) {
	revThree := strings.Repeat("3", 40)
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
	testfixture.WriteExecutable(t, filepath.Join(bin, "git"), script)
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
