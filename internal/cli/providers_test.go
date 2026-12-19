package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func installDemoNPM(t *testing.T, h *mugHarness) string {
	t.Helper()
	_, _ = addNPMPrefix(t, h.home, "@demo/tool", "demo", "1.2.3")
	// The fixture uses absolute symlinks, so publish one within the selected prefix.
	prefix := filepath.Join(h.home, ".npm-global")
	if err := os.Rename(filepath.Join(h.home, "prefix"), prefix); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(prefix, "bin", "demo")
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../lib/node_modules/@demo/tool/dist/cli.js", bin); err != nil {
		t.Fatal(err)
	}
	return prefix
}

func TestProviderPreviewAndConsent(t *testing.T) {
	h := newMugHarness(t)
	paths, _ := pathsForUser()
	prefix := installDemoNPM(t, h)
	if err := writeConfig(paths, nil, []byte("[providers]\nnpm = [\"@demo/tool\"]\n")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.fakeBin, "npm"), []byte("#!/bin/sh\nprintf '%s' \"$*\" > \"$HOME/ran\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args    []string
		input   string
		success bool
	}{
		{[]string{"upgrade", "--external", "--dry-run"}, "yes\n", true},
		{[]string{"upgrade", "--external", "@demo/tool"}, "no\n", true},
		{[]string{"upgrade", "--external", "unknown"}, "yes\n", false},
		{[]string{"sync", "--external", "--dry-run"}, "yes\n", true},
		{[]string{"sync", "--dry-run", "--external"}, "yes\n", false},
		{[]string{"upgrade", "--dry-run", "--external"}, "yes\n", false},
	} {
		code, out, err := invokeMigrationWithInput(t, h, tc.input, tc.args...)
		if (code == 0) != tc.success {
			t.Fatalf("%v: %d %s %s", tc.args, code, out, err)
		}
		if tc.args[0] == "upgrade" && tc.args[1] == "--dry-run" && !strings.Contains(err, "mug upgrade --external --dry-run") {
			t.Fatalf("wrong preview guidance: %s", err)
		}
		if _, err := os.Stat(filepath.Join(h.home, "ran")); !os.IsNotExist(err) {
			t.Fatalf("provider ran for %v", tc.args)
		}
	}
	code, _, stderr := invokeMigrationWithInput(t, h, "yes\n", "upgrade", "--external", "@demo/tool")
	data, err := os.ReadFile(filepath.Join(h.home, "ran"))
	if code != 0 || err != nil || string(data) != "update --global --prefix "+prefix+" -- @demo/tool" {
		t.Fatalf("%d: %s %s %v", code, stderr, data, err)
	}
}

func TestProviderTargetsMustBeUnambiguous(t *testing.T) {
	for _, line := range []string{
		"cask = [\"--force\"]", "npm = [\"file:/tmp/tool\"]", "uv = [\"-e\"]",
		"cask = [\"vendor/tap/foo\", \"foo\"]", "cargo = [\"foo\"]\n[packages]\nfoo = \"*\"",
	} {
		if _, err := parseConfig([]byte("[providers]\n" + line)); err == nil {
			t.Fatalf("accepted %s", line)
		}
	}
	h := newMugHarness(t)
	paths, _ := pathsForUser()
	items := []inventoryItem{{Name: "example", Source: "cargo", Path: filepath.Join(h.home, ".cargo/bin/example")}}
	if _, err := (providerTarget{"cargo", "example"}).command(paths, items, false); err == nil || !strings.Contains(err.Error(), "crates.io") {
		t.Fatalf("accepted a local package: %v", err)
	}
}

func TestMissingNativeToolsDoNotBlockNixSync(t *testing.T) {
	h := newMugHarness(t)
	paths, _ := pathsForUser()
	data := []byte("[packages]\nripgrep = \"*\"\n[apps]\nnotes = \"import\"\n[providers]\nuv = [\"missing\"]\n")
	if err := writeConfig(paths, nil, data); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := h.invoke(t, t.TempDir(), "sync")
	if code == 0 || !strings.Contains(stderr, "notes") || !strings.Contains(stderr, "missing") || h.lock(t)["ripgrep"] != revOne {
		t.Fatalf("expected CLI sync with incomplete local records: %d %s %s", code, out, stderr)
	}
}

func TestProviderCaskRequiresOneVerifiableApp(t *testing.T) {
	target := providerTarget{"cask", "example"}
	item := inventoryItem{Source: "homebrew-cask", Name: "example", brewPrefix: "/opt/homebrew", tap: "homebrew/cask", Kind: "package"}
	if _, err := target.command(userPaths{}, []inventoryItem{item}, false); err != errCaskManual {
		t.Fatalf("unverified Cask was not held: %v", err)
	}
	item.brewPrefix = "/usr/local"
	if _, err := target.command(userPaths{}, []inventoryItem{item}, true); err == nil {
		t.Fatal("accepted another Homebrew prefix")
	}
	if _, err := (providerTarget{"cask", "vendor/tap/example"}).command(userPaths{}, nil, true); err != errRestoreManual {
		t.Fatalf("third-party restore was not held: %v", err)
	}
}
