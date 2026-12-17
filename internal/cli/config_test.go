package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNestedNixpkgsPackage(t *testing.T) {
	const name = "python3Packages.huggingface-hub"
	const assignment = `"python3Packages.huggingface-hub" = "*"`
	cfg, err := parseConfig([]byte("[packages]\n" + assignment + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if line := cfg.packages[name].line(defaultChannel); line != assignment {
		t.Fatalf("package did not round trip: %s", line)
	}
	if _, err := cfg.edit("packages", name, ""); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{".foo", "a..b", "a.", "a./b", "a.b#x", "a.b or null", "a.b\""} {
		if validPackageName(invalid) || validNixAttribute(invalid) {
			t.Errorf("unexpected attribute path %q", invalid)
		}
	}
}

func TestConfigTracksSelectedPackagesAndPreservesManualEdits(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	installRipgrep(t, h, dir)
	run := func(args ...string) string {
		t.Helper()
		code, out, err := h.invoke(t, dir, args...)
		if code != 0 {
			t.Fatalf("%v failed: %s %s", args, out, err)
		}
		return out
	}
	run("config", "init")
	path := strings.TrimSpace(run("config", "path"))
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "ripgrep = \"*\"") {
		t.Fatalf("export: %s %v", data, err)
	}
	if code, _, _ := h.invoke(t, dir, "config", "init"); code == 0 {
		t.Fatal("replaced existing config")
	}
	comment := "# This machine uses master for Node.js"
	text := string(data) + "\n" + comment + "\n"
	text = strings.Replace(text, "[aliases]", "[aliases]\nnode22 = { package = \"nodejs@22\", channel = \"master\" }", 1)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	h.setenv(t, "NIXMUG_TEST_MAIN_PROGRAM", "node")
	h.setenv(t, "NIXMUG_TEST_NODE_VERSION", "22.24.0")
	h.setenv(t, "NIXMUG_TEST_OLD_NODE_VERSION", "22.24.0")
	if !strings.Contains(run("sync", "--dry-run"), "node22") || len(h.lock(t)) != 1 {
		t.Fatal("dry run wrote package state or omitted a pending change")
	}
	run("sync")
	paths, _ := pathsForUser()
	state, err := loadState(paths)
	if err != nil || state.Packages["node22"].NixpkgsRef != "master" || state.Packages["node22"].VersionSpec != "@22" {
		t.Fatalf("alias lost channel or constraint: %+v %v", state, err)
	}
	if err := os.Remove(filepath.Join(h.publicBin, "rg")); err != nil {
		t.Fatal(err)
	}
	run("sync")
	if _, err := os.Stat(filepath.Join(h.publicBin, "rg")); err != nil {
		t.Fatal(err)
	}
	run("remove", "ripgrep")
	run("install", "ripgrep")
	run("remove", "node22")
	run("config", "check")
	data, err = os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), comment) || strings.Contains(string(data), "node22") || strings.Count(string(data), "ripgrep") != 1 {
		t.Fatalf("bad edit: %s %v", data, err)
	}
}

func TestConfigRejectsAmbiguityAndConcurrentWrites(t *testing.T) {
	for _, data := range []string{
		"[packages]\nfoo = 24", "[packages]\nfoo = { ref = \"main\" }",
		"[settings]\nchannel = \"main\"", "[packages]\nfoo = \"*\"\n[aliases]\nfoo = \"nodejs@22\"",
		"[apps]\nfoo = \"shell\"", "[aliases]\nmug = \"nodejs@22\"", "[packags]\nfoo = \"*\"",
	} {
		if _, err := parseConfig([]byte(data)); err == nil {
			t.Fatalf("accepted %q", data)
		}
	}
	h := newMugHarness(t)
	dir := t.TempDir()
	installRipgrep(t, h, dir)
	paths, _ := pathsForUser()
	if err := initConfig(paths); err != nil {
		t.Fatal(err)
	}
	cfg, err := readConfig(paths)
	if err != nil {
		t.Fatal(err)
	}
	path := configPath(paths)
	modified := strings.Replace(string(cfg.raw), "ripgrep = \"*\"", "ripgrep = { store = \"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-other\" }", 1)
	if err := os.WriteFile(path, []byte(modified), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeConfig(paths, cfg.raw, []byte("")); err == nil {
		t.Fatal("overwrote an intervening edit")
	}
	if code, _, _ := h.invoke(t, dir, "sync"); code == 0 {
		t.Fatal("changed the package source in place")
	}
	if err := os.WriteFile(path, []byte("[packages]\nripgrep =\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := h.invoke(t, dir, "remove", "ripgrep"); code == 0 || h.lock(t)["ripgrep"] != revOne {
		t.Fatal("removed a tool with invalid configuration")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(h.stateFile, path); err != nil {
		t.Fatal(err)
	}
	if _, err := readConfig(paths); err == nil {
		t.Fatal("followed a configuration symlink")
	}
}

func TestFirstRunGuidanceMatchesConfigurationState(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	if code, out, msg := h.invoke(t, dir, "sync", "--dry-run"); code != 0 || !strings.Contains(out, "mug add ripgrep") || strings.Contains(out, "config init") {
		t.Fatalf("empty preview: %d %q %q", code, out, msg)
	}
	if code, out, msg := h.invoke(t, dir, "sync"); code != 0 || !strings.Contains(out, "mug add ripgrep") {
		t.Fatalf("empty sync: %d %q %q", code, out, msg)
	}
	if code, out, _ := h.invoke(t, dir, "config", "check"); code == 0 || !strings.Contains(out, "mug config init") {
		t.Fatalf("missing config: %d %q", code, out)
	}
	code, _, msg := h.invoke(t, dir, "--project", ".", "doctor")
	if code == 0 || !strings.Contains(msg, "add ripgrep") || strings.Contains(msg, "sync --dry-run") {
		t.Fatalf("empty project: %d %q", code, msg)
	}
	if code, _, msg = h.invoke(t, dir, "add", "nodejs@22", "--as", "node22"); code != 0 {
		t.Fatal(msg)
	}
	if code, out, _ := h.invoke(t, dir, "sync", "--dry-run"); code != 0 || !strings.Contains(out, "mug config init") || strings.Contains(out, "mug add ripgrep") {
		t.Fatalf("preview with registered tools: %d %q", code, out)
	}
	code, _, msg = h.invoke(t, dir, "add", "nodejs@22.1.0", "--as", "node22")
	if code == 0 || !strings.Contains(msg, "mug config init") || strings.Contains(msg, "Retry:") {
		t.Fatalf("no configuration: %d %q", code, msg)
	}
	if code, _, msg = h.invoke(t, dir, "config", "init"); code != 0 {
		t.Fatal(msg)
	}
	if code, _, msg = h.invoke(t, dir, "config", "init"); code == 0 || !strings.Contains(msg, "already exists") ||
		!strings.Contains(msg, "config.toml") || strings.Contains(msg, ".config-") {
		t.Fatalf("already configured: %d %q", code, msg)
	}
}
