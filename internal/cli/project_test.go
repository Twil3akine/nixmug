package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectEnvironmentRequiresLocalApproval(t *testing.T) {
	h := newMugHarness(t)
	dir, other := newProjectDirs(t)
	config := filepath.Join(dir, projectConfig)
	const data = "[env]\nAPP_MODE = 'local $HOME=value'\n"
	if err := os.WriteFile(config, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(cwd string, args ...string) string {
		t.Helper()
		code, out, err := h.invoke(t, cwd, args...)
		if code != 0 {
			t.Fatalf("%v: %s %s", args, out, err)
		}
		return out
	}
	run(other, "--project", dir, "sync", "--dry-run")
	if _, err := os.Stat(filepath.Join(dir, projectLock)); !os.IsNotExist(err) {
		t.Fatal("preview wrote a lock")
	}
	run(other, "--project", dir, "sync")
	if out := run(other, "--project", dir, "run", "--", "/bin/sh", "-c", `printf '%s' "$APP_MODE"`); out != "local $HOME=value" {
		t.Fatal(out)
	}
	if out := run(dir, "hook", "--environment"); out != "" {
		t.Fatal("sync implicitly approved shell activation")
	}
	link := filepath.Join(other, "linked")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	run(other, "--project", link, "trust")
	if out := run(dir, "hook", "--environment"); !strings.Contains(out, "APP_MODE=local $HOME=value\n") {
		t.Fatal(out)
	}
	if out := run(other, "hook", "--environment"); out != "" {
		t.Fatal("leaked project environment")
	}
	if err := os.WriteFile(config, []byte(data+"# edited\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out := run(dir, "hook", "--environment"); out != "" {
		t.Fatal("changed project still trusted")
	}
	run(dir, "--project", ".", "trust")
	run(dir, "--project", ".", "untrust")
	if out := run(dir, "hook", "--environment"); out != "" {
		t.Fatal("untrust failed")
	}
	for _, path := range []string{h.stateFile, h.publicBin, filepath.Join(h.home, ".config/nixmug/config.toml")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("changed user scope: %s", path)
		}
	}
}

func TestProjectFilesRejectUnsafeInputsAndPreserveEdits(t *testing.T) {
	newMugHarness(t)
	dir, _ := newProjectDirs(t)
	for _, s := range []string{"[apps]\n", "[env]\nPATH = '/tmp'", "[env]\nBAD = \"a\\nb\"", "[env]\nPROMPT_COMMAND = 'echo'", "[packages]\nx = { flake = 'github:someone/repo#x' }"} {
		if _, err := parseScopedConfig([]byte(s), true); err == nil {
			t.Fatal(s)
		}
	}
	if _, err := parseConfig([]byte("[env]\nAPP_MODE='test'")); err == nil {
		t.Fatal("accepted project env globally")
	}
	paths, err := projectPaths(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := paths.project
	paths.config, err = p.load()
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, projectLock)
	changed := []byte("another edit")
	if err := os.WriteFile(lock, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.save(paths, lockState{Version: lockVersion, Packages: map[string]packageRecord{}}, paths.config); err == nil {
		t.Fatal("overwrote new lock")
	}
	if got, err := os.ReadFile(lock); err != nil || !bytes.Equal(got, changed) {
		t.Fatal("lost external edit")
	}
	if _, err := os.Stat(filepath.Join(dir, projectConfig)); !os.IsNotExist(err) {
		t.Fatal("left incomplete configuration")
	}
}

func TestProjectSyncHandsOffCommandsAndRevertsOnConcurrentEdit(t *testing.T) {
	newMugHarness(t)
	dir, _ := newProjectDirs(t)
	paths, err := projectPaths(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureUserDirs(paths); err != nil {
		t.Fatal(err)
	}
	old := packageRecord{Revision: revOne, Root: "old-" + revOne, Output: "/nix/store/" + strings.Repeat("a", 32) + "-old", Commands: []string{"tool"}}
	next := packageRecord{Revision: revTwo, Root: "new-" + revTwo, Output: "/nix/store/" + strings.Repeat("b", 32) + "-new", Commands: []string{"tool"}}
	before := lockState{Version: lockVersion, Packages: map[string]packageRecord{"old": old}}
	after := lockState{Version: lockVersion, Packages: map[string]packageRecord{"new": next}}
	if _, err := applyPackageLinks(paths, "old", nil, old, false); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, projectConfig)
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const config = "[packages]\nnew = \"*\"\n"
	write(config)
	paths.config, err = paths.project.load()
	if err != nil {
		t.Fatal(err)
	}
	write(config + "# concurrent edit\n")
	publish := func() error { return publishProject(paths, before, after, []string{"old", "new"}) }
	if err := publish(); err == nil {
		t.Fatal("expected a concurrent edit conflict")
	}
	link := filepath.Join(paths.BinDir, "tool")
	if got, err := os.Readlink(link); err != nil || got != commandTarget(paths, "old", old, "tool") {
		t.Fatalf("lost existing link %q: %v", got, err)
	}
	write(config)
	if err := publish(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(link); err != nil || got != commandTarget(paths, "new", next, "tool") {
		t.Fatalf("wrong command target %q: %v", got, err)
	}
}
