//go:build darwin && cgo

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfigResaveOrdersListRestoreAndPrune(t *testing.T) {
	h := newMugHarness(t)
	dir := filepath.Join(h.home, ".config", "nix")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		code, out, diagnostic := h.invoke(t, h.home, append([]string{"backup"}, args...)...)
		if code != 0 {
			t.Fatalf("%v: %s%s", args, out, diagnostic)
		}
		return out + diagnostic
	}
	save := func(value string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "example.nix"), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		fields := strings.Fields(run("create", "-v"))
		return fields[len(fields)-1]
	}
	a, b := save("A"), save("B")
	// Simulate a clock moving back before the third save.
	future := time.Now().Add(time.Minute)
	manifest := filepath.Join(filepath.Dir(h.stateFile), "backups", "generations", "config", b+".json")
	if err := os.Chtimes(manifest, future, future); err != nil {
		t.Fatal(err)
	}
	if a == b || save("A") != a {
		t.Fatal("expected two distinct IDs and reuse of A")
	}
	lines := strings.Split(strings.TrimSpace(run("list", "-v")), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], a) || !strings.Contains(lines[1], b) {
		t.Fatalf("unexpected history: %v", lines)
	}
	check := func(name, want string, extra ...string) {
		t.Helper()
		dest := filepath.Join(h.home, name)
		run(append([]string{"restore", "config", "--to", dest}, extra...)...)
		got, err := os.ReadFile(filepath.Join(dest, ".config", "nix", "example.nix"))
		if err != nil || string(got) != want {
			t.Fatalf("restore: %q, %v", got, err)
		}
	}
	check("default", "A")
	check("explicit", "B", "--generation", b)
	if out := run("prune", "--keep", "1", "-v"); !strings.Contains(out, b) || strings.Contains(out, a) {
		t.Fatal(out)
	}
	run("prune", "--keep", "1", "--apply")
	check("after", "A")
	run("verify", "config")
}

func TestConfigReviewSeparatesDriftFromCorruption(t *testing.T) {
	h := newMugHarness(t)
	dir := filepath.Join(h.home, ".config", "nix")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	write("one.nix", "A")
	write("two.nix", "B")
	id, err := saveConfigBackup(paths)
	if err != nil {
		t.Fatal(err)
	}
	write("one.nix", "C")
	write("three.nix", "D")
	if err := os.Remove(filepath.Join(dir, "two.nix")); err != nil {
		t.Fatal(err)
	}
	var report healthReport
	report.inspectConfigBackup(paths)
	const summary = "Unsaved configuration changes: 3 (1 new, 1 changed, 1 removed)"
	if len(report.Issues) > 0 || len(report.Review) != 1 || !strings.Contains(report.Review[0], summary) {
		t.Fatalf("%+v", report)
	}
	code, out, diagnostic := h.invoke(t, h.home, "backup", "verify", "config", "-v")
	if code != 1 || !strings.Contains(out, "verified: 1 of 1") || !strings.Contains(diagnostic, summary) || !strings.Contains(diagnostic, "two.nix") {
		t.Fatalf("%d %s%s", code, out, diagnostic)
	}
	manifest := filepath.Join(backupStore(paths).Dir, "generations", "config", id+".json")
	if err := os.WriteFile(manifest, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, diagnostic = h.invoke(t, h.home, "backup", "verify")
	if code != 1 || !strings.Contains(out, "verified: 0 of 1") || strings.Contains(diagnostic, "Unsaved") {
		t.Fatalf("%d %s%s", code, out, diagnostic)
	}
}

func TestBackupModeNotice(t *testing.T) {
	h := newMugHarness(t)
	h.home, _ = filepath.EvalSymlinks(h.home)
	t.Setenv("HOME", h.home)
	dir := filepath.Join(h.home, ".config", "nix")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{"shared": 0660, "private": 0600} {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, mode); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(h.home, "restored")
	for _, args := range [][]string{{"backup", "create"}, {"backup", "verify", "config"}, {"backup", "restore", "config", "--to", dst}} {
		code, out, err := h.invoke(t, h.home, args...)
		if code != 0 || !strings.Contains(out, "shared  current 0660 · restored copy 0640") || strings.Contains(out, "nix/private") {
			t.Fatalf("%v: %s %s", args, out, err)
		}
	}
	for name, mode := range map[string]os.FileMode{"shared": 0640, "private": 0600} {
		file, err := os.Stat(filepath.Join(dst, ".config/nix", name))
		if err != nil || file.Mode().Perm() != mode {
			t.Fatalf("restored %s: %v %v", name, file, err)
		}
	}
}

func TestVerifyBackupsWithInvalidLiveConfig(t *testing.T) {
	h := newMugHarness(t)
	if code, _, err := h.invoke(t, h.home, "config", "init"); code != 0 {
		t.Fatal(err)
	}
	dir := filepath.Join(h.home, ".config", "nix")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", filepath.Join(dir, "linked.nix")); err != nil {
		t.Fatal(err)
	}
	if code, out, err := h.invoke(t, h.home, "backup", "create"); code != 0 || !strings.Contains(out, "linked.nix") {
		t.Fatalf("%d %s%s", code, out, err)
	}
	if err := os.WriteFile(filepath.Join(h.home, ".config", "nixmug", "config.toml"), []byte("[broken"), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, err := h.invoke(t, h.home, "backup", "verify", "config")
	if code != 1 || !strings.Contains(out, "verified: 1 of 1") || !strings.Contains(err, "cannot compare live files") {
		t.Fatalf("%d %s%s", code, out, err)
	}
}
