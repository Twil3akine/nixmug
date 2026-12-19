package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestScriptSelectionAndTransfer(t *testing.T) {
	h := newMugHarness(t)
	home, err := filepath.EvalSymlinks(h.home)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	put := func(path string, data []byte) {
		t.Helper()
		must(os.MkdirAll(filepath.Dir(path), 0700))
		must(os.WriteFile(path, data, 0600))
	}
	label := "org.example.poll"
	entry := filepath.Join(home, "scripts", "poll.py")
	hook := filepath.Join(home, "helper.py")
	put(entry, []byte("print('poll')"))
	put(hook, []byte("# hook"))
	put(filepath.Join(home, "scripts", "secret.py"), []byte("PRIVATE"))
	put(filepath.Join(home, ".config/nixmug/config.toml"), []byte("[packages]\n"))
	attrs := map[string]any{"Label": label, "ProgramArguments": []string{systemPython, entry}, "RunAtLoad": true, "StartInterval": 60, "StandardErrorPath": "/tmp/omitted.log"}
	raw, err := json.Marshal(attrs)
	must(err)
	put(filepath.Join(home, "Library/LaunchAgents", label+".plist"), raw)
	run := func(code int, args ...string) string {
		t.Helper()
		got, out, stderr := h.invoke(t, home, args...)
		if got != code {
			t.Fatalf("%v: %d %s %s", args, got, out, stderr)
		}
		return out + stderr
	}
	// The harness builds the CLI below a temporary store, never /nix/store.
	oldPattern := storePathPattern
	t.Cleanup(func() { storePathPattern = oldPattern })
	storePathPattern = regexp.MustCompile("^" + regexp.QuoteMeta(h.store) + "/ripgrep-" + revOne + "$")
	installRipgrep(t, h, home)
	args := []string{"service", "import", label, "--script", "--hook", hook, "--require", "rg"}
	run(0, args...)
	paths, err := configuredPaths()
	must(err)
	if len(paths.config.services) != 0 {
		t.Fatal("preview wrote config")
	}
	run(0, append(args, "--apply")...)
	paths, err = configuredPaths()
	must(err)
	collect := func(include bool) transferMedia {
		var m transferMedia
		state, err := loadState(paths)
		must(err)
		m.collectServices(paths, state, paths.config.services, include)
		must(m.validateRequests())
		return m
	}
	if len(collect(false).Services) != 0 {
		t.Fatal("implicit export")
	}
	media := collect(true)
	data, err := json.Marshal(media)
	must(err)
	if len(media.Services) != 1 || bytes.Contains(data, []byte(home)) || bytes.Contains(data, []byte("omitted")) {
		t.Fatalf("unexpected export: %s", data)
	}
	job := media.Services[0]
	if len(job.Script.Files) != 2 || job.Script.Interval != 60 || !job.RunAtLoad || string(job.Script.Files[1].Data) != "# hook" {
		t.Fatal("lost schedule or hook")
	}
	dest := filepath.Join(home, "other")
	must(os.Mkdir(dest, 0700))
	plist, err := job.plist(userPaths{Home: dest})
	must(err)
	if !bytes.Contains(plist, []byte(filepath.Join(dest, "scripts/poll.py"))) {
		t.Fatal("original home retained")
	}
	must(job.Script.checkDestination(dest))
	put(filepath.Join(dest, "helper.py"), []byte("existing"))
	if job.Script.checkDestination(dest) == nil {
		t.Fatal("would replace existing hook")
	}

	run(1, "service", "import", label, "--script", "--require", "missing-tool")
	put(entry, nil)
	if text := run(1, args...); !strings.Contains(text, "Python files") || strings.Contains(text, "mug doctor") {
		t.Fatal(text)
	}
	put(entry, []byte("print('poll')"))
	must(os.Chmod(filepath.Dir(entry), 0775))
	run(1, args...)
	if len(collect(true).Services) > 0 {
		t.Fatal("accepted unsafe parent")
	}
	must(os.Chmod(filepath.Dir(entry), 0700))
	must(os.Chmod(entry, 0660))
	run(1, args...)
	must(os.Chmod(entry, 0600))
	put(hook, []byte("# changed"))
	if text := run(0, "service", "list"); !strings.Contains(text, "changed") || !strings.Contains(text, "--script") {
		t.Fatal(text)
	}
	if items := serviceInventory(paths, paths.config); len(items) != 1 || !items[0].Changed || !strings.Contains(items[0].Next, "--script") {
		t.Fatal(items)
	}
	if len(collect(true).Services) != 0 || !strings.Contains(run(1, "service", "start", label), "changed") {
		t.Fatal("accepted changed hook")
	}
	must(os.Remove(hook))
	if len(collect(true).Services) != 0 {
		t.Fatal("accepted missing hook")
	}
	must(os.Symlink(entry, hook))
	run(1, args...)
	run(0, "service", "import", label, "--apply")
	paths, err = configuredPaths()
	must(err)
	if len(paths.config.serviceInputs) != 0 {
		t.Fatal("could not revoke selection")
	}

	newHome := filepath.Join(home, "target")
	must(os.MkdirAll(filepath.Join(newHome, "Library"), 0700))
	put(filepath.Join(newHome, ".config/nixmug/config.toml"), []byte("[packages]\n"))
	verified, err := json.Marshal(transferManifest{Version: transferVersion, Platform: "darwin-arm64", Media: media})
	must(err)
	put(filepath.Join(newHome, ".local/share/nixmug", verifiedTransfer), verified)
	t.Setenv("HOME", newHome)
	run(1, "service", "restore", label)
	installRipgrep(t, h, newHome)
	parent := filepath.Join(newHome, "scripts")
	must(os.Mkdir(parent, 0700))
	must(os.Chmod(parent, 0775))
	run(1, "service", "restore", label)
	must(os.Chmod(parent, 0700))
	run(0, "service", "restore", label)
	if c, o, e := invokeMigrationWithInput(t, h, "yes\n", "service", "restore", label, "--apply"); c != 0 {
		t.Fatalf("restore: %s%s", o, e)
	}
	run(1, "service", "restore", label)
	paths, err = configuredPaths()
	must(err)
	if next := collect(true); len(next.Services) != 1 || next.Services[0].Script.hash() != job.Script.hash() {
		t.Fatalf("re-export failed: %v", next.Tasks)
	}
	must(os.Remove(filepath.Join(paths.BinDir, "rg")))
	if text := run(0, "service", "list"); !strings.Contains(text, "--require rg") || !strings.Contains(text, "changed") {
		t.Fatal(text)
	}
	if len(collect(true).Services) != 0 {
		t.Fatal("exported service with missing command")
	}
	job.Script.Files[0].Path = "../other.py"
	if media.validateRequests() == nil {
		t.Fatal("accepted traversal")
	}
}

func TestServicePreviewWithoutConfigAndMissingProgram(t *testing.T) {
	h := newMugHarness(t)
	home, err := filepath.EvalSymlinks(h.home)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	run := func(want int, args ...string) string {
		t.Helper()
		code, out, stderr := h.invoke(t, home, args...)
		if code != want {
			t.Fatalf("%v: got %d: %s %s", args, code, out, stderr)
		}
		return out + stderr
	}
	run(0, "service", "list")
	run(0, "pkg", "fetch", "--all")
	const label = "org.example.non-running"
	agents := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(agents, 0700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(home, "runner")
	for file, content := range map[string]string{
		exe:                                   "#!/bin/sh\nexit 1\n",
		filepath.Join(agents, label+".plist"): `{"Label":"` + label + `","Program":"` + exe + `"}`,
	} {
		if err := os.WriteFile(file, []byte(content), 0700); err != nil {
			t.Fatal(err)
		}
	}
	run(0, "service", "import", label)
	if out := run(1, "service", "import", label, "--apply"); !strings.Contains(out, "mug config init") {
		t.Fatal(out)
	}
	run(0, "config", "init")
	run(0, "service", "import", label, "--apply")
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	if out := run(0, "service", "list"); !strings.Contains(out, "Program missing") {
		t.Fatal(out)
	}
	run(0, "service", "stop", label)
	run(1, "service", "start", label)
	run(1, "service", "restart", label)
}
