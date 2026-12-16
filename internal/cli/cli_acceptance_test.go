package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	revOne   = "1111111111111111111111111111111111111111"
	revTwo   = "2222222222222222222222222222222222222222"
	revThree = "3333333333333333333333333333333333333333"
)

type mugHarness struct {
	home       string
	stateFile  string
	publicBin  string
	fakeBin    string
	store      string
	logFile    string
	oldEnv     map[string]string
	oldEnvSet  map[string]bool
	oldWorking string
}

func newMugHarness(t *testing.T) *mugHarness {
	t.Helper()
	root := t.TempDir()
	h := &mugHarness{
		home:      filepath.Join(root, "home"),
		stateFile: filepath.Join(root, "home", ".local", "share", "nixmug", "nixmug.lock"),
		publicBin: filepath.Join(root, "home", ".local", "bin"),
		fakeBin:   filepath.Join(root, "fake-bin"),
		store:     filepath.Join(root, "store"),
		logFile:   filepath.Join(root, "fake-nix.log"),
		oldEnv:    make(map[string]string),
		oldEnvSet: make(map[string]bool),
	}
	for _, key := range []string{"HOME", "PATH", "NIXMUG_TEST_REV", "NIXMUG_FAIL_REV", "NIXMUG_FAIL_PACKAGE", "NIXMUG_TEST_MAIN_PROGRAM", "NIXMUG_TEST_NODE_VERSION", "NIXMUG_TEST_OLD_NODE_VERSION", "NIXMUG_TEST_STORE", "NIXMUG_FAKE_NIX_LOG"} {
		value, ok := os.LookupEnv(key)
		h.oldEnv[key] = value
		h.oldEnvSet[key] = ok
	}
	h.oldWorking, _ = os.Getwd()
	t.Cleanup(func() {
		_ = os.Chdir(h.oldWorking)
		for key, value := range h.oldEnv {
			if h.oldEnvSet[key] {
				_ = os.Setenv(key, value)
			} else {
				_ = os.Unsetenv(key)
			}
		}
	})
	for _, dir := range []string{h.home, h.fakeBin, h.store} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(h.fakeBin, "nix"), []byte(fakeNixScript), 0o700); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"HOME":                         h.home,
		"PATH":                         h.fakeBin,
		"NIXMUG_TEST_REV":              revOne,
		"NIXMUG_FAIL_REV":              "",
		"NIXMUG_FAIL_PACKAGE":          "",
		"NIXMUG_TEST_MAIN_PROGRAM":     "",
		"NIXMUG_TEST_NODE_VERSION":     "",
		"NIXMUG_TEST_OLD_NODE_VERSION": "",
		"NIXMUG_TEST_STORE":            h.store,
		"NIXMUG_FAKE_NIX_LOG":          h.logFile,
	} {
		if err := os.Setenv(key, value); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func TestMugUnspecifiedUpgradeRejectsOlderStableVersion(t *testing.T) {
	h := newMugHarness(t)
	dir, _ := newProjectDirs(t)
	h.setenv(t, "NIXMUG_TEST_OLD_NODE_VERSION", "23.5.0")
	if code, _, stderr := h.invoke(t, dir, "install", "nodejs"); code != 0 {
		t.Fatalf("install nodejs failed: %s", stderr)
	}
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	h.setenv(t, "NIXMUG_TEST_NODE_VERSION", "20.5.0")
	if code, _, stderr := h.invoke(t, dir, "upgrade", "nodejs"); code == 0 || !strings.Contains(stderr, "Only an explicit rollback can restore an earlier version") {
		t.Fatalf("downgrade was not rejected: code=%d stderr=%s", code, stderr)
	}
	if got := h.lock(t)["nodejs"]; got != revOne {
		t.Fatalf("rejected downgrade changed revision to %q", got)
	}
}

func (h *mugHarness) setenv(t *testing.T, key, value string) {
	t.Helper()
	if err := os.Setenv(key, value); err != nil {
		t.Fatal(err)
	}
}

func (h *mugHarness) invoke(t *testing.T, cwd string, args ...string) (int, string, string) {
	t.Helper()
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}
	stdout, err := os.CreateTemp(t.TempDir(), "stdout-")
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := os.CreateTemp(t.TempDir(), "stderr-")
	if err != nil {
		t.Fatal(err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = stdout, stderr
	code := Run(args)
	os.Stdout, os.Stderr = oldOut, oldErr
	if _, err := stdout.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := stderr.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	outBytes, err := os.ReadFile(stdout.Name())
	if err != nil {
		t.Fatal(err)
	}
	errBytes, err := os.ReadFile(stderr.Name())
	if err != nil {
		t.Fatal(err)
	}
	_ = stdout.Close()
	_ = stderr.Close()
	return code, string(outBytes), string(errBytes)
}

func (h *mugHarness) runRG(t *testing.T, cwd, path string) (string, error) {
	t.Helper()
	return h.runShell(t, cwd, path, "rg --version")
}

func (h *mugHarness) runShell(t *testing.T, cwd, path, script string) (string, error) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Dir = cwd
	cmd.Env = []string{"HOME=" + h.home, "PATH=" + path}
	output, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(output)), err
}

func (h *mugHarness) lock(t *testing.T) map[string]string {
	t.Helper()
	data, err := os.ReadFile(h.stateFile)
	if err != nil {
		t.Fatalf("shared lock not readable: %v", err)
	}
	var state struct {
		Packages map[string]struct {
			Revision string `json:"revision"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatalf("invalid shared lock: %v", err)
	}
	packages := make(map[string]string, len(state.Packages))
	for name, record := range state.Packages {
		packages[name] = record.Revision
	}
	return packages
}

func newProjectDirs(t *testing.T) (string, string) {
	t.Helper()
	firstDir := filepath.Join(t.TempDir(), "project-a")
	secondDir := filepath.Join(t.TempDir(), "project-b")
	for _, dir := range []string{firstDir, secondDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return firstDir, secondDir
}

func installRipgrep(t *testing.T, h *mugHarness, dir string) {
	t.Helper()
	code, _, stderr := h.invoke(t, dir, "install", "ripgrep")
	if code != 0 {
		t.Fatalf("install ripgrep failed (%d): %s", code, stderr)
	}
}

func TestMugInstallRipgrepRunsInAnotherDirectory(t *testing.T) {
	h := newMugHarness(t)
	firstDir, secondDir := newProjectDirs(t)
	legacy := []byte("leave this old project lock alone\n")
	if err := os.WriteFile(filepath.Join(firstDir, "nixbrew.lock"), legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	installRipgrep(t, h, firstDir)
	if got := h.lock(t)["ripgrep"]; got != revOne {
		t.Fatalf("lock revision = %q, want %q", got, revOne)
	}
	if log, err := os.ReadFile(h.logFile); err != nil || strings.Contains(string(log), "eval ") {
		t.Fatalf("unversioned install should not run Nix version eval: %q, %v", log, err)
	}
	if got, err := h.runRG(t, secondDir, h.publicBin+string(os.PathListSeparator)+h.fakeBin); err != nil || got != "ripgrep 14.1.0" {
		t.Fatalf("rg from a fresh shell in another directory = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(firstDir, "nixbrew.lock")); err != nil || string(got) != string(legacy) {
		t.Fatalf("legacy project lock changed: %q, %v", got, err)
	}
	assertFakeNixOnly(t, h)
}

func TestMugUpgradeFailurePreservesCommandAndSyncRepairsLink(t *testing.T) {
	h := newMugHarness(t)
	firstDir, secondDir := newProjectDirs(t)
	installRipgrep(t, h, firstDir)
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	code, _, stderr := h.invoke(t, secondDir, "upgrade", "ripgrep")
	if code != 0 {
		t.Fatalf("upgrade ripgrep failed (%d): %s", code, stderr)
	}
	if got := h.lock(t)["ripgrep"]; got != revTwo {
		t.Fatalf("upgraded lock revision = %q, want %q", got, revTwo)
	}
	var history struct {
		Packages map[string]struct {
			Previous *struct {
				Revision string `json:"revision"`
				Root     string `json:"root"`
			} `json:"previous"`
		} `json:"packages"`
	}
	lockData, err := os.ReadFile(h.stateFile)
	if err != nil || json.Unmarshal(lockData, &history) != nil || history.Packages["ripgrep"].Previous == nil || history.Packages["ripgrep"].Previous.Revision != revOne {
		t.Fatalf("upgrade did not retain previous revision: %s, %v", lockData, err)
	}
	previousRoot := history.Packages["ripgrep"].Previous.Root
	if _, err := os.Lstat(filepath.Join(filepath.Dir(h.stateFile), previousRoot)); err != nil {
		t.Fatalf("previous GC root was not retained: %v", err)
	}
	if got, err := h.runRG(t, firstDir, h.publicBin+string(os.PathListSeparator)+h.fakeBin); err != nil || got != "ripgrep 14.1.1" {
		t.Fatalf("upgraded rg = %q, %v", got, err)
	}

	h.setenv(t, "NIXMUG_TEST_REV", revThree)
	h.setenv(t, "NIXMUG_FAIL_REV", revThree)
	code, _, _ = h.invoke(t, firstDir, "upgrade", "ripgrep")
	if code == 0 {
		t.Fatal("failed build unexpectedly returned success")
	}
	if got := h.lock(t)["ripgrep"]; got != revTwo {
		t.Fatalf("failed upgrade changed lock to %q, want retained %q", got, revTwo)
	}
	lockData, err = os.ReadFile(h.stateFile)
	var afterFailure struct {
		Packages map[string]struct {
			Previous *struct {
				Revision string `json:"revision"`
			} `json:"previous"`
		} `json:"packages"`
	}
	if err != nil || json.Unmarshal(lockData, &afterFailure) != nil || afterFailure.Packages["ripgrep"].Previous == nil || afterFailure.Packages["ripgrep"].Previous.Revision != revOne {
		t.Fatalf("failed upgrade changed history: %s, %v", lockData, err)
	}
	if got, err := h.runRG(t, secondDir, h.publicBin+string(os.PathListSeparator)+h.fakeBin); err != nil || got != "ripgrep 14.1.1" {
		t.Fatalf("failed upgrade replaced working rg = %q, %v", got, err)
	}

	// Simulate a missing executable under the still-owned public symlink while
	// keeping the GC root itself valid for nix build.
	if err := os.Remove(filepath.Join(h.store, "ripgrep-"+revTwo, "bin", "rg")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(h.publicBin, "rg")); err != nil {
		t.Fatalf("managed symlink disappeared before sync: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.publicBin, "rg")); !os.IsNotExist(err) {
		t.Fatalf("test did not create a broken managed symlink: %v", err)
	}
	h.setenv(t, "NIXMUG_FAIL_REV", "")
	code, _, stderr = h.invoke(t, secondDir, "sync")
	if code != 0 {
		t.Fatalf("sync failed to restore missing command (%d): %s", code, stderr)
	}
	if got, err := h.runRG(t, firstDir, h.publicBin+string(os.PathListSeparator)+h.fakeBin); err != nil || got != "ripgrep 14.1.1" {
		t.Fatalf("sync-restored rg = %q, %v", got, err)
	}
	lockData, err = os.ReadFile(h.stateFile)
	var afterSync struct {
		Packages map[string]struct {
			Previous *struct {
				Revision string `json:"revision"`
			} `json:"previous"`
		} `json:"packages"`
	}
	if err != nil || json.Unmarshal(lockData, &afterSync) != nil || afterSync.Packages["ripgrep"].Previous == nil || afterSync.Packages["ripgrep"].Previous.Revision != revOne {
		t.Fatalf("sync changed history: %s, %v", lockData, err)
	}
	assertFakeNixOnly(t, h)
}

func TestMugRollbackUsesRecordedVersionAndSwapsHistory(t *testing.T) {
	h := newMugHarness(t)
	dir, _ := newProjectDirs(t)
	installRipgrep(t, h, dir)
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	if code, _, stderr := h.invoke(t, dir, "upgrade", "ripgrep"); code != 0 {
		t.Fatalf("upgrade failed: %s", stderr)
	}
	if code, _, stderr := h.invoke(t, dir, "rollback", "ripgrep"); code != 0 {
		t.Fatalf("rollback failed: %s", stderr)
	}
	if got, err := h.runRG(t, dir, h.publicBin+string(os.PathListSeparator)+h.fakeBin); err != nil || got != "ripgrep 14.1.0" {
		t.Fatalf("rollback command = %q, %v", got, err)
	}
	if got := h.lock(t)["ripgrep"]; got != revOne {
		t.Fatalf("rollback revision = %q, want %q", got, revOne)
	}
	// A second rollback toggles back to the version held before the first one.
	if code, _, stderr := h.invoke(t, dir, "rollback", "ripgrep"); code != 0 {
		t.Fatalf("second rollback failed: %s", stderr)
	}
	if got := h.lock(t)["ripgrep"]; got != revTwo {
		t.Fatalf("second rollback revision = %q, want %q", got, revTwo)
	}
	var state struct {
		Packages map[string]struct {
			Previous *struct {
				Revision string `json:"revision"`
				Root     string `json:"root"`
				Output   string `json:"output"`
			} `json:"previous"`
		} `json:"packages"`
	}
	data, err := os.ReadFile(h.stateFile)
	if err != nil || json.Unmarshal(data, &state) != nil {
		t.Fatalf("read lock before rebuild rollback: %v", err)
	}
	prev := state.Packages["ripgrep"].Previous
	if err := os.Remove(filepath.Join(filepath.Dir(h.stateFile), prev.Root)); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := h.invoke(t, dir, "rollback", "ripgrep"); code != 0 {
		t.Fatalf("rollback could not rebuild recorded revision: %s", stderr)
	}
	if got := h.lock(t)["ripgrep"]; got != revOne {
		t.Fatalf("rebuilt rollback revision = %q, want %q", got, revOne)
	}

	// When the retained root is missing and that exact revision cannot build,
	// rollback must leave the current record and command usable.
	data, err = os.ReadFile(h.stateFile)
	if err != nil || json.Unmarshal(data, &state) != nil {
		t.Fatalf("read lock: %v", err)
	}
	prev = state.Packages["ripgrep"].Previous
	if err := os.Remove(filepath.Join(filepath.Dir(h.stateFile), prev.Root)); err != nil {
		t.Fatal(err)
	}
	h.setenv(t, "NIXMUG_FAIL_REV", prev.Revision)
	if code, _, _ := h.invoke(t, dir, "rollback", "ripgrep"); code == 0 {
		t.Fatal("rollback unexpectedly succeeded with unavailable recorded revision")
	}
	if got := h.lock(t)["ripgrep"]; got != revOne {
		t.Fatalf("failed rollback changed current revision to %q", got)
	}
	if got, err := h.runRG(t, dir, h.publicBin+string(os.PathListSeparator)+h.fakeBin); err != nil || got != "ripgrep 14.1.0" {
		t.Fatalf("failed rollback damaged command = %q, %v", got, err)
	}
}

func TestMugRemoveRevealsExternalCommand(t *testing.T) {
	h := newMugHarness(t)
	firstDir, secondDir := newProjectDirs(t)
	installRipgrep(t, h, firstDir)
	externalBin := filepath.Join(t.TempDir(), "external-bin")
	if err := os.MkdirAll(externalBin, 0o700); err != nil {
		t.Fatal(err)
	}
	externalRG := filepath.Join(externalBin, "rg")
	if err := os.WriteFile(externalRG, []byte("#!/bin/sh\necho external-rg\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := h.invoke(t, firstDir, "remove", "ripgrep")
	if code != 0 {
		t.Fatalf("remove ripgrep failed (%d): %s", code, stderr)
	}
	if _, err := os.Lstat(filepath.Join(h.publicBin, "rg")); !os.IsNotExist(err) {
		t.Fatalf("managed command still exists after remove: %v", err)
	}
	if got, err := h.runRG(t, secondDir, h.publicBin+string(os.PathListSeparator)+externalBin); err != nil || got != "external-rg" {
		t.Fatalf("external rg was not preserved after remove: %q, %v", got, err)
	}
	if got := h.lock(t); len(got) != 0 {
		t.Fatalf("removed package remains in shared lock: %#v", got)
	}
	if _, err := os.Stat(externalRG); err != nil {
		t.Fatalf("remove touched external command: %v", err)
	}
	assertFakeNixOnly(t, h)
}

func TestMugRejectsCommandCollisionsWithoutChangingThem(t *testing.T) {
	t.Run("preexisting file", func(t *testing.T) {
		h := newMugHarness(t)
		if err := os.MkdirAll(h.publicBin, 0o700); err != nil {
			t.Fatal(err)
		}
		command := filepath.Join(h.publicBin, "rg")
		original := []byte("user-owned command\n")
		if err := os.WriteFile(command, original, 0o700); err != nil {
			t.Fatal(err)
		}
		code, _, _ := h.invoke(t, t.TempDir(), "install", "ripgrep")
		if code == 0 {
			t.Fatal("install accepted a preexisting command")
		}
		if got, err := os.ReadFile(command); err != nil || string(got) != string(original) {
			t.Fatalf("preexisting command changed: %q, %v", got, err)
		}
		if _, err := os.Stat(h.stateFile); !os.IsNotExist(err) {
			t.Fatalf("collision unexpectedly registered package: %v", err)
		}
		assertFakeNixOnly(t, h)
	})

	t.Run("unowned broken symlink", func(t *testing.T) {
		h := newMugHarness(t)
		if err := os.MkdirAll(h.publicBin, 0o700); err != nil {
			t.Fatal(err)
		}
		command := filepath.Join(h.publicBin, "rg")
		if err := os.Symlink(filepath.Join(t.TempDir(), "missing-target"), command); err != nil {
			t.Fatal(err)
		}
		code, _, _ := h.invoke(t, t.TempDir(), "install", "ripgrep")
		if code == 0 {
			t.Fatal("install accepted an unowned broken symlink")
		}
		if target, err := os.Readlink(command); err != nil || !strings.HasSuffix(target, "missing-target") {
			t.Fatalf("broken symlink changed: %q, %v", target, err)
		}
		assertFakeNixOnly(t, h)
	})

	t.Run("same command on another PATH entry", func(t *testing.T) {
		h := newMugHarness(t)
		externalBin := filepath.Join(t.TempDir(), "external-bin")
		if err := os.MkdirAll(externalBin, 0o700); err != nil {
			t.Fatal(err)
		}
		command := filepath.Join(externalBin, "rg")
		if err := os.WriteFile(command, []byte("#!/bin/sh\necho external-rg\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		h.setenv(t, "PATH", externalBin+string(os.PathListSeparator)+h.fakeBin)
		code, _, _ := h.invoke(t, t.TempDir(), "install", "ripgrep")
		if code == 0 {
			t.Fatal("install accepted a command earlier on PATH")
		}
		if got, err := h.runRG(t, t.TempDir(), externalBin+string(os.PathListSeparator)+h.publicBin); err != nil || got != "external-rg" {
			t.Fatalf("PATH priority changed: %q, %v", got, err)
		}
		if _, err := os.Stat(h.stateFile); !os.IsNotExist(err) {
			t.Fatalf("PATH collision unexpectedly registered package: %v", err)
		}
		assertFakeNixOnly(t, h)
	})

	t.Run("remove preserves externally replaced public link", func(t *testing.T) {
		h := newMugHarness(t)
		dir := t.TempDir()
		installRipgrep(t, h, dir)
		externalRG := filepath.Join(t.TempDir(), "rg")
		if err := os.WriteFile(externalRG, []byte("#!/bin/sh\necho external-rg\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		publicRG := filepath.Join(h.publicBin, "rg")
		if err := os.Remove(publicRG); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(externalRG, publicRG); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := h.invoke(t, dir, "remove", "ripgrep")
		if code != 0 {
			t.Fatalf("remove after external replacement failed (%d): %s", code, stderr)
		}
		if target, err := os.Readlink(publicRG); err != nil || target != externalRG {
			t.Fatalf("remove changed the external public link: %q, %v", target, err)
		}
		if got, err := h.runRG(t, dir, h.publicBin); err != nil || got != "external-rg" {
			t.Fatalf("external replacement stopped working: %q, %v", got, err)
		}
		if got := h.lock(t); len(got) != 0 {
			t.Fatalf("removed package remains in shared lock: %#v", got)
		}
		assertFakeNixOnly(t, h)
	})

	t.Run("two packages publish the same command", func(t *testing.T) {
		h := newMugHarness(t)
		dir := t.TempDir()
		code, _, stderr := h.invoke(t, dir, "install", "ripgrep")
		if code != 0 {
			t.Fatalf("initial install failed (%d): %s", code, stderr)
		}
		code, _, _ = h.invoke(t, dir, "install", "rgcopy")
		if code == 0 {
			t.Fatal("second package was allowed to take an owned command")
		}
		if got, err := h.runRG(t, dir, h.publicBin); err != nil || got != "ripgrep 14.1.0" {
			t.Fatalf("original command changed after collision: %q, %v", got, err)
		}
		if got := h.lock(t); len(got) != 1 || got["ripgrep"] != revOne {
			t.Fatalf("state changed after collision: %#v", got)
		}
		assertFakeNixOnly(t, h)
	})

	t.Run("later command conflict publishes none of the package", func(t *testing.T) {
		h := newMugHarness(t)
		dir := t.TempDir()
		externalBin := filepath.Join(t.TempDir(), "external-bin")
		if err := os.MkdirAll(externalBin, 0o700); err != nil {
			t.Fatal(err)
		}
		externalRG := filepath.Join(externalBin, "rg")
		if err := os.WriteFile(externalRG, []byte("#!/bin/sh\necho external-rg\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		h.setenv(t, "PATH", externalBin+string(os.PathListSeparator)+h.fakeBin)
		code, _, _ := h.invoke(t, dir, "install", "multicmd")
		if code == 0 {
			t.Fatal("package with a later command conflict was installed")
		}
		for _, command := range []string{"aaa", "rg"} {
			if _, err := os.Lstat(filepath.Join(h.publicBin, command)); !os.IsNotExist(err) {
				t.Fatalf("partial package command %q was published: %v", command, err)
			}
		}
		if _, err := os.Stat(h.stateFile); !os.IsNotExist(err) {
			t.Fatalf("package with a command conflict was recorded: %v", err)
		}
		if got, err := h.runRG(t, dir, externalBin+string(os.PathListSeparator)+h.publicBin); err != nil || got != "external-rg" {
			t.Fatalf("external command changed: %q, %v", got, err)
		}
		assertFakeNixOnly(t, h)
	})
}

func TestMugUpgradeContinuesAfterPartialFailureAndCanRetry(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	code, _, stderr := h.invoke(t, dir, "install", "alpha", "beta")
	if code != 0 {
		t.Fatalf("initial install failed (%d): %s", code, stderr)
	}
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	h.setenv(t, "NIXMUG_FAIL_REV", revTwo)
	h.setenv(t, "NIXMUG_FAIL_PACKAGE", "beta")
	code, failedOut, failedErr := h.invoke(t, dir, "upgrade", "alpha", "beta")
	if code == 0 {
		t.Fatal("partial upgrade failure unexpectedly returned success")
	}
	if got := h.lock(t); got["alpha"] != revTwo || got["beta"] != revOne {
		t.Fatalf("failed upgrade did not retain both old lock entries: %#v", got)
	}
	if got, err := h.runShell(t, dir, h.publicBin, "alpha"); err != nil || got != "alpha 14.1.1" {
		t.Fatalf("successful package was not updated: %q, %v", got, err)
	}
	if got, err := h.runShell(t, dir, h.publicBin, "beta"); err != nil || got != "beta 14.1.0" {
		t.Fatalf("failed package did not remain usable at its old version: %q, %v", got, err)
	}
	if !strings.Contains(failedOut+"\n"+failedErr, "alpha") || !strings.Contains(failedOut+"\n"+failedErr, "beta") {
		t.Fatalf("partial result omitted package names: stdout=%q stderr=%q", failedOut, failedErr)
	}
	result := failedOut + "\n" + failedErr
	if !strings.Contains(result, "upgrade beta") || strings.Contains(result, "upgrade alpha beta") {
		t.Fatalf("retry guidance must target only the failed package: stdout=%q stderr=%q", failedOut, failedErr)
	}

	h.setenv(t, "NIXMUG_FAIL_REV", "")
	h.setenv(t, "NIXMUG_FAIL_PACKAGE", "")
	code, _, stderr = h.invoke(t, dir, "upgrade", "alpha", "beta")
	if code != 0 {
		t.Fatalf("retry failed (%d): %s", code, stderr)
	}
	if got := h.lock(t); got["alpha"] != revTwo || got["beta"] != revTwo {
		t.Fatalf("retry did not update all lock entries: %#v", got)
	}
	assertFakeNixOnly(t, h)
}

func assertFakeNixOnly(t *testing.T, h *mugHarness) {
	t.Helper()
	data, err := os.ReadFile(h.logFile)
	if err != nil {
		t.Fatalf("fake nix was not invoked: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if !strings.HasPrefix(line, "flake metadata ") && !strings.HasPrefix(line, "build ") && !strings.HasPrefix(line, "eval ") && !strings.HasPrefix(line, "run ") {
			t.Fatalf("unexpected nix command: %s", line)
		}
	}
}

const fakeNixScript = `#!/bin/sh
printf '%s\n' "$*" >> "$NIXMUG_FAKE_NIX_LOG"
case "$1" in
  eval)
    ref=${3#*nixpkgs/}
    rev=${ref%%#*}
    field=${ref##*.}
    attrpart=${ref#*legacyPackages.aarch64-darwin.}
    case "$attrpart" in *.*) attr=${attrpart%%.*} ;; *) attr=$attrpart ;; esac
    if [ "$field" = mainProgram ] && [ -n "${NIXMUG_TEST_MAIN_PROGRAM:-}" ]; then
      printf '"%s"\n' "$NIXMUG_TEST_MAIN_PROGRAM"
      exit 0
    fi
    if [ "$field" = version ] && { [ "$attr" = nodejs_22 ] || [ "$attr" = nodejs ]; }; then
      if [ "$rev" = "1111111111111111111111111111111111111111" ] && [ -n "${NIXMUG_TEST_OLD_NODE_VERSION:-}" ]; then
        printf '"%s"\n' "$NIXMUG_TEST_OLD_NODE_VERSION"
        exit 0
      fi
      if [ -n "${NIXMUG_TEST_NODE_VERSION:-}" ]; then
        printf '"%s"\n' "$NIXMUG_TEST_NODE_VERSION"
        exit 0
      fi
    fi
    # These fixture packages share the versions emitted by the build case.
    case "$attr:$field" in alpha:version|beta:version|codex:version) attr=ripgrep ;; esac
    case "$rev:$attr:$field" in
      1111111111111111111111111111111111111111:ripgrep:version) printf '"14.1.0"\n' ;;
      2222222222222222222222222222222222222222:ripgrep:version) printf '"14.1.1"\n' ;;
      3333333333333333333333333333333333333333:ripgrep:version) printf '"14.1.2"\n' ;;
      8a9a1e6369d83265d9a21dc62ced894b3e08edb4:nodejs_22:version) printf '"22.1.0"\n' ;;
      8a9a1e6369d83265d9a21dc62ced894b3e08edb4:nodejs_22:mainProgram) printf '"node"\n' ;;
      72a34294124e3cd4456561593ca31c92dfe2faa2:nodejs_22:version) printf '"22.24.0"\n' ;;
      72a34294124e3cd4456561593ca31c92dfe2faa2:nodejs_22:mainProgram) printf '"node"\n' ;;
      50ab793786d9de88ee30ec4e4c24fb4236fc2674:ripgrep:version) printf '"14.1.1"\n' ;;
      50ab793786d9de88ee30ec4e4c24fb4236fc2674:ripgrep:mainProgram) printf '"rg"\n' ;;
      50ab793786d9de88ee30ec4e4c24fb4236fc2674:hello:version) printf '"2.12.1"\n' ;;
      50ab793786d9de88ee30ec4e4c24fb4236fc2674:hello:mainProgram) printf '"hello"\n' ;;
      *:nodejs_22:version) printf '"22.24.0"\n' ;;
      *:nodejs_22:mainProgram) printf '"node"\n' ;;
      *:nodejs:version) printf '"22.24.0"\n' ;;
      *:nodejs:mainProgram) printf '"node"\n' ;;
      *:ripgrep_14:version) printf '"14.1.0"\n' ;;
      *:ripgrep_14:mainProgram) printf '"rg"\n' ;;
      *:ripgrep:version) printf '"14.1.0"\n' ;;
      *:ripgrep:mainProgram) printf '"rg"\n' ;;
      *) printf 'error: attribute not found\n' >&2; exit 1 ;;
    esac
    ;;
  flake)
    printf '{"locked":{"rev":"%s"}}\n' "$NIXMUG_TEST_REV"
    ;;
  run)
    spec=$2
    shift 3
    revpart=${spec#*nixpkgs/}
    rev=${revpart%%#*}
    pkg=${spec##*#}
    command=$pkg
    [ "$pkg" = nodejs_22 ] && command=node
    [ "$pkg" = ripgrep ] && command=rg
    exec "$NIXMUG_TEST_STORE/$pkg-$rev/bin/$command" "$@"
    ;;
  build)
    shift
    out=
    spec=
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --out-link) shift; out=$1 ;;
        *) spec=$1 ;;
      esac
      shift
    done
    revpart=${spec#*nixpkgs/}
    rev=${revpart%%#*}
    pkg=${spec##*#}
    if [ "$rev" = "${NIXMUG_FAIL_REV:-}" ] && { [ -z "${NIXMUG_FAIL_PACKAGE:-}" ] || [ "$pkg" = "$NIXMUG_FAIL_PACKAGE" ]; }; then
      exit 29
    fi
    [ -n "$out" ] && [ -n "$pkg" ] || exit 30
    root="$NIXMUG_TEST_STORE/$pkg-$rev"
    /bin/mkdir -p "$root/bin" || exit 31
    case "$rev" in
      1111111111111111111111111111111111111111) version=14.1.0 ;;
      2222222222222222222222222222222222222222) version=14.1.1 ;;
      3333333333333333333333333333333333333333) version=14.1.2 ;;
      8a9a1e6369d83265d9a21dc62ced894b3e08edb4) version=22.1.0 ;;
      72a34294124e3cd4456561593ca31c92dfe2faa2) version=22.24.0 ;;
      *) version=$rev ;;
    esac
    if [ "$pkg" = nodejs_22 ] || [ "$pkg" = nodejs ]; then
      [ "$rev" = 8a9a1e6369d83265d9a21dc62ced894b3e08edb4 ] && version=22.1.0
      [ "$rev" = 72a34294124e3cd4456561593ca31c92dfe2faa2 ] && version=22.24.0
      [ "$rev" = 1111111111111111111111111111111111111111 ] && version=22.24.0
      [ "$rev" = 2222222222222222222222222222222222222222 ] && version=22.24.0
      [ -n "${NIXMUG_TEST_NODE_VERSION:-}" ] && version=$NIXMUG_TEST_NODE_VERSION
    fi
    command=$pkg
    [ "$pkg" = ripgrep ] && command=rg
    [ "$pkg" = rgcopy ] && command=rg
    if [ "$pkg" = multicmd ]; then
      printf '#!/bin/sh\necho "aaa %s"\n' "$version" > "$root/bin/aaa"
      printf '#!/bin/sh\necho "ripgrep %s"\n' "$version" > "$root/bin/rg"
      /bin/chmod 755 "$root/bin/aaa" "$root/bin/rg" || exit 32
    elif [ "$command" = rg ]; then
      printf '#!/bin/sh\necho "ripgrep %s"\n' "$version" > "$root/bin/$command"
      /bin/chmod 755 "$root/bin/$command" || exit 32
    elif [ "$pkg" = nodejs_22 ] || [ "$pkg" = nodejs ]; then
      for command in node npm npx; do
        printf '#!/bin/sh\necho "%s %s"\n' "$command" "$version" > "$root/bin/$command"
        /bin/chmod 755 "$root/bin/$command" || exit 32
      done
    else
      printf '#!/bin/sh\necho "%s %s"\n' "$pkg" "$version" > "$root/bin/$command"
      /bin/chmod 755 "$root/bin/$command" || exit 32
    fi
    /bin/mkdir -p "${out%/*}" || exit 33
    /bin/rm -f "$out" || exit 34
    /bin/ln -s "$root" "$out" || exit 35
    ;;
  *) exit 36 ;;
esac
`
