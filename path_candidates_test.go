package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPathCandidatesPreserveOrderAndIdentifySameFiles(t *testing.T) {
	root := t.TempDir()
	dirs := map[string]string{}
	for _, name := range []string{"nonexec", "symlink", "hardlink", "different", "broken", "cycle", "relative"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		dirs[name] = dir
	}

	target := filepath.Join(root, "target", "rg")
	if err := os.Mkdir(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirs["nonexec"], "rg"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dirs["symlink"], "rg")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, filepath.Join(dirs["hardlink"], "rg")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirs["different"], "rg"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "missing"), filepath.Join(dirs["broken"], "rg")); err != nil {
		t.Fatal(err)
	}
	cycle := filepath.Join(dirs["cycle"], "rg")
	if err := os.Symlink(cycle, cycle); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirs["relative"], "rg"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "rg"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	previousDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(previousDir) })
	path := strings.Join([]string{
		dirs["nonexec"], dirs["symlink"], dirs["hardlink"], dirs["symlink"], dirs["different"],
		dirs["broken"], dirs["cycle"], "relative", "",
	}, string(os.PathListSeparator))
	t.Setenv("PATH", path)

	candidates := pathCandidates("rg")
	if len(candidates) != 9 {
		t.Fatalf("got %d candidates, want 9: %#v", len(candidates), candidates)
	}
	if candidates[0].state != pathCandidateNonExecutable {
		t.Fatalf("first candidate state = %v, want non-executable", candidates[0].state)
	}
	if !candidates[1].selected || candidates[1].state != pathCandidateExecutable {
		t.Fatalf("second candidate should be the selected executable: %#v", candidates[1])
	}
	if candidates[2].sameAs != 1 || candidates[3].sameAs != 1 {
		t.Fatalf("hard link identity = %d, want candidate index 1", candidates[2].sameAs)
	}
	if candidates[4].sameAs != -1 || candidates[4].selected {
		t.Fatalf("separate executable was incorrectly grouped or selected: %#v", candidates[4])
	}
	if candidates[5].state != pathCandidateUnknown || candidates[6].state != pathCandidateUnknown {
		t.Fatalf("broken and cyclic symlinks must be unknown: %#v, %#v", candidates[5], candidates[6])
	}
	if candidates[7].path != filepath.Join("relative", "rg") || candidates[8].path != "rg" {
		t.Fatalf("relative or empty PATH entry was not preserved: %q, %q", candidates[7].path, candidates[8].path)
	}
	if candidates[8].selected {
		t.Fatal("candidate in empty PATH entry was selected after an earlier executable")
	}
}
