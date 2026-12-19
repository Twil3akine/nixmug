package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestVerbosityLeavesRunArgumentsAlone(t *testing.T) {
	for _, args := range [][]string{
		{"run", "tool", "-v", "--verbose"},
		{"--project", ".", "run", "tool", "--verbose", "-v"},
		{"run", "tool", "--", "-v"},
	} {
		got, verbose, err := verbosityOptions(append([]string{"-v"}, args...))
		if !verbose || err != nil || !slices.Equal(got, args) {
			t.Fatalf("argument forwarding: %v, %v, %v", got, verbose, err)
		}
	}
}

func TestInvalidArgumentsNeverApplyValidSubset(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	installRipgrep(t, h, dir)
	if code, _, err := h.invoke(t, dir, "config", "init"); code != 0 {
		t.Fatal(err)
	}
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	data := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	cfg := filepath.Join(h.home, ".config", "nixmug", "config.toml")
	lock, config, calls := data(h.stateFile), data(cfg), data(h.logFile)
	for _, args := range [][]string{
		{"remove", "--dry-run", "ripgrep", "--dry-run"},
		{"remove", "ripgrep", "-v", "--bad"}, {"remove", "ripgrep", "-v", "--verbose"},
		{"add", "fd", "--as", "-v", "new"}, {"remove", "ripgrep", "--bad"}, {"remove", "../bad", "ripgrep"},
		{"remove", "ripgrep", "missing"}, {"upgrade", "ripgrep", "missing"},
		{"upgrade", "ripgrep", "-x"}, {"install", "fd", "--bad"},
		{"upgrade", "--all", "ripgrep"}, {"upgrade", "ripgrep", "--all"},
		{"install", "--dry-run", "fd"}, {"add", "fd", "--bad"},
	} {
		if code, _, err := h.invoke(t, dir, args...); code == 0 || err == "" {
			t.Fatalf("accepted %v", args)
		}
	}
	for _, args := range [][]string{
		{"remove", "--dry-run", "ripgrep"}, {"remove", "rg", "--dry-run"},
		{"remove", "--help", "ripgrep"}, {"remove", "ripgrep", "-h"}, {"help", "remove"},
		{"install", "fd", "--help"}, {"upgrade", "-h", "ripgrep"}, {"add", "fd", "-h"},
		{"--project", dir, "remove", "ripgrep", "--help"},
	} {
		if code, out, err := h.invoke(t, dir, args...); code != 0 || out == "" || err != "" {
			t.Fatalf("help %v: %d %s %s", args, code, out, err)
		}
	}
	if data(h.stateFile) != lock || data(cfg) != config || data(h.logFile) != calls {
		t.Fatal("help or rejected arguments changed state, modified config or ran Nix")
	}
	if _, err := filepath.EvalSymlinks(filepath.Join(h.publicBin, "rg")); err != nil {
		t.Fatal(err)
	}
	if code, out, err := h.invoke(t, dir, "run", "ripgrep", "--help"); code != 0 || !strings.Contains(out, "ripgrep 14.") {
		t.Fatalf("run intercepted program arguments: %d %s %s", code, out, err)
	}
}

func TestCommandHelpDoesNotNeedAHome(t *testing.T) {
	h := newMugHarness(t)
	h.setenv(t, "HOME", "")
	dir := t.TempDir()
	for _, cmd := range strings.Fields("add app backup completion config doctor export hook import install list migrate pkg remove rollback run search service setup store sync update upgrade version --project") {
		code, out, err := h.invoke(t, dir, "help", cmd)
		if code != 0 || err != "" || out == "" {
			t.Errorf("help %s: %d %q %s", cmd, code, out, err)
		}
	}
}

func TestHelpKeepsWrappedOptionsWithoutExamples(t *testing.T) {
	h := newMugHarness(t)
	for cmd, flags := range map[string][]string{
		"update":  {"--offline", "--registries", "--json"},
		"upgrade": {"--external", "--dry-run"},
		"doctor":  {"-v", "--verbose"},
		"sync":    {"--from", "--verify", "--allow-shadow", "--restore-apps", "--recover"},
	} {
		for _, args := range [][]string{{cmd, "--help"}, {cmd, "-h"}, {"help", cmd}} {
			code, out, e := h.invoke(t, h.home, args...)
			if code != 0 || strings.Contains(out, "ripgrep fd") {
				t.Fatalf("%s: %s%s", cmd, out, e)
			}
			for _, flag := range flags {
				if !strings.Contains(out, flag) {
					t.Errorf("%s missing %s", cmd, flag)
				}
			}
		}
	}
}

func TestPackageAndCommandTargetTheSameRecord(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	h.setenv(t, "PATH", h.publicBin+string(os.PathListSeparator)+h.fakeBin)
	run := func(args ...string) string {
		t.Helper()
		code, out, e := h.invoke(t, dir, args...)
		if code != 0 {
			t.Fatalf("%v: %d %s %s", args, code, out, e)
		}
		return out
	}
	if out := run("add", "ripgrep", "nodejs"); !strings.Contains(out, "→  rg") || !strings.Contains(out, "rg --version") || strings.Contains(out, revOne[:7]) {
		t.Fatal(out)
	}
	if out := run("completion", "--targets", "cli"); !strings.Contains(out, "rg\tripgrep\n") {
		t.Fatal(out)
	}
	if a, b := run("doctor", "rg"), run("doctor", "ripgrep"); a != b {
		t.Fatalf("%s vs %s", a, b)
	}
	if out := run("run", "rg", "--version"); !strings.Contains(out, "ripgrep 14.1.0") {
		t.Fatal(out)
	}
	if code, out, details := h.invoke(t, dir, "-v", "run", "rg", "--version"); code != 0 || !strings.Contains(details, "Package: ripgrep") || !strings.HasPrefix(out, "ripgrep 14.1.0") {
		t.Fatalf("run mixed diagnostics with command output: %d %q %q", code, out, details)
	}
	if out := run("run", "npm", "-h"); !strings.HasPrefix(out, "npm ") {
		t.Fatal(out)
	}
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	run("upgrade", "rg", "ripgrep")
	if h.lock(t)["ripgrep"] != revTwo {
		t.Fatal("wrong upgrade target")
	}
	run("rollback", "rg")
	if h.lock(t)["ripgrep"] != revOne {
		t.Fatal("wrong rollback target")
	}
	if out := run("remove", "rg", "--dry-run", "-v"); !strings.Contains(out, "Nix root") {
		t.Fatal(out)
	}
	if out := run("remove", "rg", "--dry-run"); !strings.Contains(out, "Would remove ripgrep") || strings.Contains(out, "root") || strings.Contains(out, h.home) || h.lock(t)["ripgrep"] != revOne {
		t.Fatal(out)
	}
	run("remove", "rg", "ripgrep")
	if h.lock(t)["ripgrep"] != "" || h.lock(t)["nodejs"] == "" {
		t.Fatal("incorrect removal")
	}
}

func TestPreviewAndBackupQueriesDoNotInitializeUserState(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	for _, args := range [][]string{
		{"backup", "list"}, {"backup", "verify"}, {"backup", "prune", "--keep", "1"},
		{"import", "ripgrep"}, {"migrate", "--brew", "--recover", "demo"},
	} {
		h.invoke(t, dir, args...)
		if _, err := os.Lstat(filepath.Join(h.home, ".local")); !os.IsNotExist(err) {
			t.Fatalf("%v initialized user state", args)
		}
	}
	for _, args := range [][]string{{"backup", "create", "--bad"}, {"backup", "prune", "--keep", "0", "--apply"}, {"backup", "restore", "demo", "--to", "--apply"}} {
		if code, _, _ := h.invoke(t, dir, args...); code != 2 {
			t.Errorf("bad arguments: %v exit %d", args, code)
		}
	}
	if _, err := os.Lstat(filepath.Join(h.home, ".local")); !os.IsNotExist(err) {
		t.Fatal("invalid usage created state")
	}
}
