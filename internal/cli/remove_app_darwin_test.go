//go:build darwin && cgo

package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppByDisplayNameAndLocalRestore(t *testing.T) {
	tmp, e := filepath.EvalSymlinks(os.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("TMPDIR", tmp)
	h := newMugHarness(t)
	dir := t.TempDir()
	h.setenv(t, "PATH", h.fakeBin+":/usr/bin:/bin")
	app := filepath.Join(h.home, "Applications", "FixtureDemo Tool (Beta).app")
	contents := filepath.Join(app, "Contents")
	if err := os.MkdirAll(filepath.Join(contents, "MacOS"), 0755); err != nil {
		t.Fatal(err)
	}
	meta := []byte(`<?xml version="1.0"?><plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>org.example.nixmug-fixturedemo</string>
<key>CFBundleShortVersionString</key><string>1.2.3</string>
<key>CFBundleVersion</key><string>4</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleExecutable</key><string>fixturedemo</string>
</dict></plist>`)
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), meta, 0644); err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contents, "MacOS", "fixturedemo"), binary, 0755); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", app).CombinedOutput(); err != nil {
		t.Fatalf("sign fixture %v %s", err, output)
	}
	original := moveAppToTrash
	t.Cleanup(func() { moveAppToTrash = original })
	moveAppToTrash = func(path string) error { return errors.New("simulated failure") }
	run := func(ok bool, args ...string) string {
		t.Helper()
		code, out, e := h.invoke(t, dir, args...)
		if (code == 0) != ok {
			t.Fatalf("%v returned %d: %s %s", args, code, out, e)
		}
		return out + e
	}
	run(true, "add", app, "--apply")
	for _, args := range [][]string{{"list", "fixturedemo"}, {"app", "list"}, {"list", "fixturedemo-tool-beta"}} {
		if out := run(true, args...); !strings.Contains(out, "1.2.3") || !strings.Contains(out, "Local copy") {
			t.Fatal(out)
		}
	}
	if out := run(true, "app", "list", "-v"); !strings.Contains(out, "Managed apps (1)") || !strings.Contains(out, "Local copy") || strings.Contains(out, "Archive checks (") {
		t.Fatalf("local app counted incorrectly: %s", out)
	}
	dest := filepath.Join(dir, "restored")
	run(true, "app", "restore", "fixturedemo", "--to", dest)
	run(false, "app", "restore", "fixturedemo", "--to", dest)
	run(true, "remove", "--dry-run", "fixturedemo")
	run(false, "remove", "fixturedemo", "missing")
	run(false, "remove", "fixturedemo")
	run(true, "list", "fixturedemo")
	run(true, "add", "fixturedemo")
	run(false, "remove", "fixturedemo")
	trash := filepath.Join(dir, "trash.app")
	moveAppToTrash = func(path string) error {
		if path != app {
			t.Fatal(path)
		}
		return os.Rename(path, trash)
	}
	run(true, "remove", "--app", "fixturedemo")
	run(false, "app", "list", "fixturedemo")
	if _, err := os.Stat(trash); err != nil || h.lock(t)["fixturedemo"] == "" {
		t.Fatalf("wrong target: %v", err)
	}
	run(true, "backup", "verify", "fixturedemo-tool-beta")
}
