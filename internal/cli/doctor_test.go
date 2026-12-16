package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/console"
)

func TestMugDoctorShowsAllCandidatesReadOnlyWithoutState(t *testing.T) {
	h := newMugHarness(t)
	root := t.TempDir()
	first := filepath.Join(root, "first")
	second := filepath.Join(root, "second")
	third := filepath.Join(root, "third")
	for _, dir := range []string{first, second, third} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(root, "executed")
	target := filepath.Join(first, "codex")
	if err := os.WriteFile(target, []byte("#!/bin/sh\ntouch "+console.ShellQuote(marker)+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(second, "codex")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(third, "codex"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.setenv(t, "PATH", strings.Join([]string{first, second, third}, string(os.PathListSeparator)))

	code, stdout, stderr := h.invoke(t, t.TempDir(), "doctor", "codex")
	if code != 0 {
		t.Fatalf("doctor failed (%d): %s", code, stderr)
	}
	for _, want := range []string{
		"NixMug record: none (command is not registered)",
		"PATH candidate #1 (selected): " + target,
		"PATH candidate #2 (later on PATH): " + filepath.Join(second, "codex"),
		"actual path: same executable (#1)",
		"PATH candidate #3 (later on PATH): " + filepath.Join(third, "codex"),
		"Source: unknown",
		"alias: unknown (no NixMug record for this command)",
		"version: unknown",
		"Conflict: multiple distinct executables are available on PATH",
		"Next step: ls -l",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("doctor output omitted %q:\n%s", want, stdout)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("doctor executed target command: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(h.stateFile)); !os.IsNotExist(err) {
		t.Fatalf("doctor created state directory: %v", err)
	}
	if _, err := os.Stat(h.logFile); !os.IsNotExist(err) {
		t.Fatalf("doctor invoked Nix: %v", err)
	}
}

func TestMugDoctorReportsExternalVersionAgainstNixMugRecord(t *testing.T) {
	h := newMugHarness(t)
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureUserDirs(paths); err != nil {
		t.Fatal(err)
	}

	output := filepath.Join(h.store, "nix-store", "hash-codex-0.9.0")
	managedExecutable := filepath.Join(output, "bin", "codex")
	writeAttributionExecutable(t, managedExecutable)
	root := "codex-" + revOne
	if err := os.Symlink(output, filepath.Join(paths.StateDir, root)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(managedExecutable, filepath.Join(paths.BinDir, "codex")); err != nil {
		t.Fatal(err)
	}
	state := lockState{Version: lockVersion, Packages: map[string]packageRecord{
		"codex": {Revision: revOne, Root: root, Output: output, Commands: []string{"codex"}},
	}}
	if err := saveState(paths, state); err != nil {
		t.Fatal(err)
	}

	globalPrefix := filepath.Join(t.TempDir(), "npm-prefix")
	globalBin := filepath.Join(globalPrefix, "bin")
	packageRoot := filepath.Join(globalPrefix, "lib", "node_modules", "codex")
	externalExecutable := filepath.Join(packageRoot, "dist", "cli.js")
	marker := filepath.Join(t.TempDir(), "executed")
	if err := os.MkdirAll(filepath.Dir(externalExecutable), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(externalExecutable, []byte("#!/bin/sh\ntouch "+console.ShellQuote(marker)+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packageRoot, "package.json"), []byte(`{"name":"codex","version":"2.3.4","bin":{"codex":"./dist/cli.js"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(globalBin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(externalExecutable, filepath.Join(globalBin, "codex")); err != nil {
		t.Fatal(err)
	}
	h.setenv(t, "PATH", strings.Join([]string{globalBin, paths.BinDir}, string(os.PathListSeparator)))

	code, stdout, stderr := h.invoke(t, t.TempDir(), "doctor", "codex")
	if code != 0 {
		t.Fatalf("doctor failed (%d): %s", code, stderr)
	}
	for _, want := range []string{
		"NixMug record: codex (revision " + revOne + " / alias: unknown)",
		"PATH candidate #1 (selected): " + filepath.Join(globalBin, "codex"),
		"Source: npm / package: codex / alias: unknown (no alias information in the record) / version: 2.3.4",
		"Next step: npm ls -g --depth=0 'codex'",
		"PATH candidate #2 (later on PATH): " + filepath.Join(paths.BinDir, "codex"),
		"Source: NixMug / package: codex / alias: unknown (no alias information in the record) / version: 0.9.0",
		"Mismatch: NixMug record codex does not match the selected PATH candidate",
		`printf '%s\n' "$PATH"`,
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("doctor output omitted %q:\n%s", want, stdout)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("doctor executed external candidate: %v", err)
	}
}

func TestMugDoctorValidatesArguments(t *testing.T) {
	h := newMugHarness(t)
	for _, args := range [][]string{{"doctor"}, {"doctor", "bad;command"}, {"doctor", "codex", "extra"}} {
		code, stdout, stderr := h.invoke(t, t.TempDir(), args...)
		if code != 2 || !strings.Contains(stderr, "doctor requires one valid command name") {
			t.Fatalf("runCLI(%q) = %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
	}
}
