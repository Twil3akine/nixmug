package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func addNPMPrefix(t *testing.T, root, packageName, command, version string) (string, string) {
	t.Helper()
	prefix := filepath.Join(root, "prefix")
	binDir := filepath.Join(prefix, "bin")
	packageRoot := filepath.Join(prefix, "lib", "node_modules")
	for _, part := range strings.Split(packageName, "/") {
		packageRoot = filepath.Join(packageRoot, part)
	}
	executable := filepath.Join(packageRoot, "dist", "cli.js")
	writeAttributionExecutable(t, executable)
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"` + packageName + `","version":"` + version + `","bin":{"` + command + `":"./dist/cli.js"}}`
	if err := os.WriteFile(filepath.Join(packageRoot, "package.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(binDir, command)
	if err := os.Symlink(executable, bin); err != nil {
		t.Fatal(err)
	}
	return bin, executable
}

func TestMigratePreviewSelectsOneNPMPrefixWithoutChanges(t *testing.T) {
	h := newMugHarness(t)
	first, _ := addNPMPrefix(t, filepath.Join(t.TempDir(), "first"), "@openai/codex", "codex", "0.177.4")
	second, _ := addNPMPrefix(t, filepath.Join(t.TempDir(), "second"), "@openai/codex", "codex", "0.177.3")
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(first), filepath.Dir(second), h.fakeBin}, string(os.PathListSeparator)))

	code, stdout, stderr := h.invoke(t, t.TempDir(), "migrate", "codex", "--from", first)
	if code != 0 {
		t.Fatalf("migrate preview failed (%d): %s", code, stderr)
	}
	for _, want := range []string{
		"Nix 属性: codex",
		"npm候補 #1 (選択候補): " + first,
		"package: @openai/codex / version: 0.177.4",
		"npm候補 #2 (移行後も残す候補): " + second,
		"package: @openai/codex / version: 0.177.3",
		"PATH上で選ばれる予定: " + filepath.Join(h.publicBin, "codex"),
		"npm package と設定は残し",
		"--apply（#7 で実行機能を追加予定）",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("preview omitted %q:\n%s", want, stdout)
		}
	}
	if _, err := os.Lstat(h.stateFile); !os.IsNotExist(err) {
		t.Fatalf("preview changed state: %v", err)
	}
	if _, err := os.Stat(h.logFile); !os.IsNotExist(err) {
		t.Fatalf("preview invoked Nix: %v", err)
	}
	if _, err := os.Lstat(first); err != nil {
		t.Fatalf("preview changed selected npm link: %v", err)
	}
}

func TestMigratePreviewRequiresChoiceWhenMultipleNPMCopies(t *testing.T) {
	h := newMugHarness(t)
	first, _ := addNPMPrefix(t, filepath.Join(t.TempDir(), "first"), "@openai/codex", "codex", "0.177.4")
	second, _ := addNPMPrefix(t, filepath.Join(t.TempDir(), "second"), "@openai/codex", "codex", "0.177.3")
	h.setenv(t, "PATH", strings.Join([]string{filepath.Dir(first), filepath.Dir(second)}, string(os.PathListSeparator)))
	code, stdout, stderr := h.invoke(t, t.TempDir(), "migrate", "codex")
	if code != 0 || stderr != "" {
		t.Fatalf("preview failed (%d): %s", code, stderr)
	}
	if !strings.Contains(stdout, "移行対象: 未選択です") || !strings.Contains(stdout, first) || !strings.Contains(stdout, second) {
		t.Fatalf("preview did not show both copies and require a choice:\n%s", stdout)
	}
	if _, err := os.Lstat(h.stateFile); !os.IsNotExist(err) {
		t.Fatalf("preview changed state: %v", err)
	}
}

func TestMigratePreviewInfersNPMAttributeAndShowsPathShadow(t *testing.T) {
	h := newMugHarness(t)
	npmBin, _ := addNPMPrefix(t, t.TempDir(), "hello", "hello", "1.2.3")
	shadow := filepath.Join(t.TempDir(), "codex")
	writeAttributionExecutable(t, shadow)
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, filepath.Dir(npmBin)}, string(os.PathListSeparator)))
	code, stdout, stderr := h.invoke(t, t.TempDir(), "migrate", "hello")
	if code != 0 {
		t.Fatalf("migrate preview failed (%d): %s", code, stderr)
	}
	if !strings.Contains(stdout, "Nix 属性: hello") || !strings.Contains(stdout, "PATH上で選ばれる予定: "+filepath.Join(h.publicBin, "hello")) {
		t.Fatalf("preview did not infer the attribute and PATH winner:\n%s", stdout)
	}
}

func TestMigratePreviewRejectsInvalidArguments(t *testing.T) {
	h := newMugHarness(t)
	for _, args := range [][]string{
		{"migrate"},
		{"migrate", "codex", "--from", "relative/codex"},
		{"migrate", "codex", "--from", "/tmp/other"},
		{"migrate", "codex", "--to", "bad/name"},
		{"migrate", "codex", "--apply"},
	} {
		code, _, stderr := h.invoke(t, t.TempDir(), args...)
		if code != 2 || stderr == "" {
			t.Fatalf("runCLI(%q) = %d, stderr %q", args, code, stderr)
		}
	}
}
