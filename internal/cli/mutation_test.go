package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
		{"remove", "--dry-run", "ripgrep"}, {"remove", "ripgrep", "--dry-run"},
		{"remove", "ripgrep", "--bad"}, {"remove", "../bad", "ripgrep"},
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
	for _, cmd := range strings.Fields("add app backup config doctor export hook import install list migrate pkg remove rollback run service setup store sync update upgrade version --project") {
		code, out, err := h.invoke(t, dir, "help", cmd)
		if code != 0 || err != "" || out == "" {
			t.Errorf("help %s: %d %q %s", cmd, code, out, err)
		}
	}
}
