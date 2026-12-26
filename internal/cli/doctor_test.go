package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/backup"
	"nixmug/internal/console"
)

func TestForwardedLauncherRequiresRecordedCommand(t *testing.T) {
	home := t.TempDir()
	item := backup.Item{Kind: "link", Path: ".local/bin/orb", Target: "/Applications/Fixture.app/Contents/MacOS/bin/orb"}
	path := filepath.Join(home, item.Path)
	dir := filepath.Join(home, ".fixture", "bin")
	forward := filepath.Join(dir, "orb")
	for _, d := range []string{dir, filepath.Dir(path)} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for link, dest := range map[string]string{path: forward, forward: item.Target} {
		if err := os.Symlink(dest, link); err != nil {
			t.Fatal(err)
		}
	}
	if !forwardedLauncher(home, path, item) || item.Match(path) == nil {
		t.Fatal("expected a forwarded command without direct link ownership")
	}
	if err := checkLocalRecovery(userPaths{Home: home}, backup.Generation{Items: []backup.Item{item}}, true); err == nil {
		t.Fatal("accepted a missing launcher executable")
	}
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	if forwardedLauncher(home, path, item) {
		t.Fatal("accepted a writable forwarding directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(forward); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(item.Target+"ctl", forward); err != nil {
		t.Fatal(err)
	}
	if forwardedLauncher(home, path, item) {
		t.Fatal("accepted a different launcher in the same app")
	}
}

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

	code, stdout, stderr := h.invoke(t, t.TempDir(), "doctor", "codex", "-v")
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
		"alias: unknown",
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

	code, stdout, stderr := h.invoke(t, t.TempDir(), "doctor", "codex", "-v")
	if code != 0 {
		t.Fatalf("doctor failed (%d): %s", code, stderr)
	}
	for _, want := range []string{
		"NixMug record: codex (revision " + revOne + " / alias: none)",
		"PATH candidate #1 (selected): " + filepath.Join(globalBin, "codex"),
		"Source: npm / package: codex / alias: unknown / version: 2.3.4",
		"Next step: npm ls -g --depth=0 'codex'",
		"PATH candidate #2 (later on PATH): " + filepath.Join(paths.BinDir, "codex"),
		"Source: NixMug / package: codex / alias: none / version: 0.9.0",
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
	for _, args := range [][]string{{"doctor", "--invalid"}, {"doctor", "bad;command"}, {"doctor", "codex", "extra"}} {
		code, stdout, stderr := h.invoke(t, t.TempDir(), args...)
		if code != 2 || !strings.Contains(stderr, "doctor requires one valid command name") {
			t.Fatalf("runCLI(%q) = %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
	}
}

func TestDoctorSeparatesAppUpdatesFromRecoveryFailures(t *testing.T) {
	var r healthReport
	r.inspectInventory([]inventoryItem{
		{Kind: "app", Path: "/Apps/A.app", Name: "A", Source: "nixmug-local", Changed: true, Recorded: "1", Version: "2"},
		{Kind: "app", Path: "/Apps/B.app", Name: "B", Source: "nixmug-output", Changed: true, Status: "missing"},
		{Kind: "font", Source: "nixmug-local"},
		{Kind: "app", Path: "/Apps/C.app", Name: "C", Source: "app-store", Managed: true},
	}, nil, false)
	if r.Apps != 2 || r.Snapshots != 1 || r.NixCopies != 1 || r.Store != 1 ||
		len(r.Issues) != 1 || !strings.Contains(r.Issues[0], "B") ||
		len(r.Review) != 1 || !strings.Contains(r.Review[0], "installed 2, recovery 1") || !strings.Contains(r.Review[0], "mug add '/Apps/A.app'") {
		t.Fatalf("mixed up installed apps, records or live changes: %+v", r)
	}
}

func TestDoctorProvidesShortActionableResults(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	code, out, err := h.invoke(t, dir, "doctor", "rg")
	if code != 0 || err != "" || !strings.Contains(out, "mug add ripgrep") || strings.Contains(out, "$PATH") {
		t.Fatalf("missing: %d %q %q", code, out, err)
	}
	installRipgrep(t, h, dir)
	h.setenv(t, "PATH", h.publicBin)
	code, out, err = h.invoke(t, dir, "doctor", "ripgrep")
	if code != 0 || err != "" || !strings.Contains(out, "rg") || !strings.Contains(out, "NixMug") ||
		strings.Contains(out, "candidate") || strings.Contains(out, revOne) || strings.Contains(out, h.home) {
		t.Fatalf("summary: %d %q %q", code, out, err)
	}
}
