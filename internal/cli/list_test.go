package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/testfixture"
)

func TestListSummaryAndFocusedDetails(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	if code, out, err := h.invoke(t, dir, "list"); code != 0 || err != "" || out != "No packages are installed\n" {
		t.Fatalf("empty list: %d %q %q", code, out, err)
	}
	installRipgrep(t, h, dir)
	if code, _, err := h.invoke(t, dir, "install", "nodejs@22", "--as", "node22"); code != 0 {
		t.Fatal(err)
	}
	h.setenv(t, "PATH", h.publicBin)
	code, out, err := h.invoke(t, dir, "list", "rg", "node22", "ripgrep")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || err != "" || len(lines) != 5 || strings.Contains(out, revOne) || strings.Contains(out, h.home) || strings.Contains(out, "PATH") {
		t.Fatalf("unexpected summary: %d %q %q", code, out, err)
	}
	for i, want := range []string{"PACKAGE VERSION COMMANDS", "nodejs@22 22.24.0 node22", "ripgrep unknown rg"} {
		if got := strings.Join(strings.Fields(lines[i]), " "); got != want {
			t.Errorf("row %d = %q, want %q", i, got, want)
		}
	}
	if !strings.Contains(lines[4], "Packages: 2  Commands: 2") {
		t.Errorf("incorrect summary counts: %q", lines[4])
	}
	for _, flag := range []string{"--verbose", "-v"} {
		code, out, err = h.invoke(t, dir, "list", flag, "rg")
		if code != 0 || err != "" || !strings.Contains(out, revOne) || !strings.Contains(out, "~/.local/bin") || !strings.Contains(out, "mug doctor rg") || strings.Contains(out, "node22") {
			t.Fatalf("focused %s: %d %q %q", flag, code, out, err)
		}
	}
	code, out, err = h.invoke(t, dir, "list", "node22", "absent")
	if code != 1 || !strings.Contains(out, "node22") || !strings.Contains(err, "absent") {
		t.Fatalf("partial match: %d %q %q", code, out, err)
	}
	for _, args := range [][]string{{"list", "--bad"}, {"list", "-v", "--verbose"}, {"list", "bad/name"}} {
		if code, _, err := h.invoke(t, dir, args...); code != 2 || err == "" {
			t.Fatalf("invalid arguments accepted: %v", args)
		}
	}
}

func TestListOnlyWarnsWhenTheManagedExecutableIsNotSelected(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	installRipgrep(t, h, dir)
	other := t.TempDir()
	otherLink := filepath.Join(other, "rg")
	managed := filepath.Join(h.publicBin, "rg")
	if err := os.Symlink(managed, otherLink); err != nil {
		t.Fatal(err)
	}
	check := func(first, second string, warn bool) {
		t.Helper()
		h.setenv(t, "PATH", first+string(os.PathListSeparator)+second)
		code, out, err := h.invoke(t, dir, "list")
		if code != 0 || err != "" || strings.Contains(out, "mug doctor rg") != warn || strings.Contains(out, "PATH mismatch") != warn {
			t.Fatalf("want warning %v, got %d %q %q", warn, code, out, err)
		}
		for _, args := range [][]string{{"list", "-v", "rg"}, {"doctor", "rg", "-v"}} {
			code, out, err := h.invoke(t, dir, args...)
			if code != 0 || err != "" || strings.Contains(strings.ToLower(out), "mismatch") != warn {
				t.Fatalf("%v: want warning %v, got %d %q %q", args, warn, code, out, err)
			}
		}
	}
	check(h.publicBin, other, false)
	check(other, h.publicBin, false)
	if err := os.Remove(otherLink); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "ran")
	testfixture.WriteExecutable(t, otherLink, "#!/bin/sh\n: > ran\n")
	check(other, h.publicBin, true)
	check(h.publicBin, other, false)
	if err := os.Remove(managed); err != nil {
		t.Fatal(err)
	}
	check(h.publicBin, h.fakeBin, true)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("list ran the executable")
	}
}

func TestVerboseGroupsMatchingCommandsAndSeparatesShadowedHelpers(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	if code, _, err := h.invoke(t, dir, "install", "nodejs"); code != 0 {
		t.Fatal(err)
	}
	other := t.TempDir()
	shadow := t.TempDir()
	for _, cmd := range []string{"node", "npm", "npx"} {
		if err := os.Symlink(filepath.Join(h.publicBin, cmd), filepath.Join(other, cmd)); err != nil {
			t.Fatal(err)
		}
	}
	h.setenv(t, "PATH", strings.Join([]string{shadow, h.publicBin, other}, string(os.PathListSeparator)))
	list := func() string {
		t.Helper()
		code, out, err := h.invoke(t, dir, "list", "-v", "node")
		if code != 0 || err != "" || strings.Contains(out, h.store) || strings.Contains(out, h.home) {
			t.Fatalf("verbose list: %d %q %q", code, out, err)
		}
		return strings.Join(strings.Fields(out), " ")
	}
	out := list()
	if !strings.Contains(out, "Commands node, npm, npx") || strings.Count(out, "Active") != 1 ||
		strings.Count(out, "Same as 1") != 1 || strings.Contains(out, "mismatch") {
		t.Fatalf("identical PATH entries not grouped: %s", out)
	}
	testfixture.WriteExecutable(t, filepath.Join(shadow, "npm"), "#!/bin/sh\nexit 1\n")
	out = list()
	for _, want := range []string{"Commands node, npx", "Commands npm", "1 Active unknown unknown " + shadow, "2 Other", "3 Same as 2", "mug doctor npm"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
	if strings.Count(out, "PATH mismatch") != 1 || strings.Count(out, "Active") != 2 {
		t.Fatalf("unexpected candidate groups: %s", out)
	}
	if err := os.Remove(filepath.Join(shadow, "npm")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(other, "npx")); err != nil {
		t.Fatal(err)
	}
	if out := list(); !strings.Contains(out, "Commands node, npm #") || !strings.Contains(out, "Commands npx #") || strings.Contains(out, "mismatch") {
		t.Fatalf("different fallback paths were hidden: %s", out)
	}
}

func TestVerbosePreservesAliasAndNonExecutableCandidates(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	if code, _, err := h.invoke(t, dir, "install", "nodejs@22", "--as", "node22"); code != 0 {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "node22"), []byte("not a command"), 0600); err != nil {
		t.Fatal(err)
	}
	h.setenv(t, "PATH", other+string(os.PathListSeparator)+h.publicBin)
	code, out, err := h.invoke(t, dir, "list", "-v", "node22")
	if code != 0 || err != "" || strings.Contains(out, "mismatch") {
		t.Fatalf("verbose list: %d %q %q", code, out, err)
	}
	for _, want := range []string{"node22 22.24.0", "Package nodejs@22 (Nix attribute nodejs_22)", "1 Not executable", "2 Active 22.24.0 NixMug"} {
		if !strings.Contains(strings.Join(strings.Fields(out), " "), want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
}

func TestListSummarizesCommandsAndUsesRecordedVersions(t *testing.T) {
	r := packageRecord{Output: "/nix/store/" + strings.Repeat("a", 32) + "-7zz-26.06", Commands: []string{"7zz"}}
	if r.displayVersion() != "26.06" || commandSummary("_7zz", r) != "7zz" {
		t.Fatal("lost the Nix output version or executable name")
	}
	r.ResolvedVersion = "26.6.1"
	if r.displayVersion() != "26.6.1" {
		t.Fatal("the output name overrode the recorded version")
	}
	r.Commands = []string{"one", "two", "three", "four"}
	if got := commandSummary("tools", r); got != "4 commands" {
		t.Errorf("command count = %q", got)
	}
	r.MainProgram = "two"
	if got := commandSummary("one", r); got != "two +3" {
		t.Errorf("main program = %q", got)
	}
}
