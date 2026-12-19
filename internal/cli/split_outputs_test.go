package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/testfixture"
)

func TestReinstallKeepsRecordedRollback(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	installRipgrep(t, h, dir)
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	if code, _, err := h.invoke(t, dir, "upgrade", "ripgrep"); code != 0 {
		t.Fatal(err)
	}
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	state, err := loadState(paths)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(packageRootForRecord(paths, state.Packages["ripgrep"])); err != nil {
		t.Fatal(err)
	}
	if code, _, err := h.invoke(t, dir, "install", "ripgrep"); code != 0 {
		t.Fatal(err)
	}
	if code, _, err := h.invoke(t, dir, "rollback", "ripgrep"); code != 0 || h.lock(t)["ripgrep"] != revOne {
		t.Fatalf("lost rollback history on reinstall: %s", err)
	}
}

func TestRollbackRebuildsTheActualOutputRoot(t *testing.T) {
	for _, mode := range []string{"split", "link failure", "split link failure"} {
		t.Run(mode, func(t *testing.T) {
			h := newMugHarness(t)
			dir := t.TempDir()
			if strings.HasPrefix(mode, "split") {
				script := strings.Replace(fakeNixScript, `/bin/ln -s "$root" "$out"`, `/bin/ln -s "$root" "$out-bin"`, 1)
				testfixture.WriteExecutable(t, filepath.Join(h.fakeBin, "nix"), script)
			}
			installRipgrep(t, h, dir)
			h.setenv(t, "NIXMUG_TEST_REV", revTwo)
			if code, _, err := h.invoke(t, dir, "upgrade", "ripgrep"); code != 0 {
				t.Fatal(err)
			}
			paths, err := pathsForUser()
			if err != nil {
				t.Fatal(err)
			}
			state, err := loadState(paths)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(paths.StateDir, state.Packages["ripgrep"].Previous.Root)); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(h.publicBin, "rg")
			if strings.HasSuffix(mode, "failure") {
				if err := os.Remove(link); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(link, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
				if code, _, _ := h.invoke(t, dir, "rollback", "ripgrep"); code == 0 || h.lock(t)["ripgrep"] != revTwo {
					t.Fatal("rollback replaced a foreign file or changed the lock")
				}
				if roots, err := filepath.Glob(filepath.Join(paths.StateDir, "ripgrep-"+revOne+"*")); err != nil || len(roots) != 0 {
					t.Fatalf("rollback leaked roots: %v, %v", roots, err)
				}
				if got, err := os.ReadFile(link); err != nil || string(got) != "keep" {
					t.Fatalf("foreign command modified: %q %v", got, err)
				}
				return
			}
			if code, _, err := h.invoke(t, dir, "rollback", "ripgrep"); code != 0 {
				t.Fatalf("rollback failed: %s", err)
			}
			if got, err := h.runRG(t, dir, h.publicBin+string(os.PathListSeparator)+h.fakeBin); err != nil || got != "ripgrep 14.1.0" {
				t.Fatalf("restored command: %q %v", got, err)
			}
		})
	}
}

// Nix creates result-bin (and result-man) instead of result for some
// command-line packages. The GC root has to stay where Nix registered it.
func TestSplitOutputPackageKeepsTheExecutableRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(home, "fake")
	if err := os.Mkdir(fake, 0700); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(home, "tool-1.0.0-bin")
	if err := os.MkdirAll(filepath.Join(store, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	testfixture.WriteExecutable(t, filepath.Join(store, "bin", "tool"), "#!/bin/sh\nexit 0\n")
	t.Setenv("SPLIT_RESULT", store)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+"/usr/bin:/bin")
	testfixture.WriteExecutable(t, filepath.Join(fake, "nix"), `#!/bin/sh
set -eu
test "$1" = build && test "$2" = --out-link
ln -s /nix/store/01234567890123456789012345678901-tool-1.0.0-man "$3-man"
ln -s "$SPLIT_RESULT" "$3-bin"
`)
	root := "tool-" + revOne
	record, err := buildPackageAtAttribute(paths, "tool", "tool", revOne, root, store)
	if err != nil {
		t.Fatal(err)
	}
	if record.Output != store || record.Root != root+"-bin" || len(record.Commands) != 1 || record.Commands[0] != "tool" {
		t.Fatalf("unexpected record: %+v", record)
	}
	if err := verifyPackageRoot(paths, "tool", record); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(paths.StateDir, root+"-man")); !os.IsNotExist(err) {
		t.Fatal("orphan man output")
	}
	if _, err := buildPackageAtAttribute(paths, "tool", "tool", revOne, root, ""); err == nil {
		t.Fatal("would clobber an existing sibling")
	}
	if err := verifyPackageRoot(paths, "tool", record); err != nil {
		t.Fatal(err)
	}
	if err := forgetRoot(paths, record.Root, record.Output); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(paths.StateDir, root+"-man")
	if err := os.WriteFile(foreign, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := buildPackageAtAttribute(paths, "tool", "tool", revOne, root, ""); err == nil {
		t.Fatal("would overwrite an existing man output")
	}
	if b, err := os.ReadFile(foreign); err != nil || string(b) != "existing" {
		t.Fatal("foreign file touched")
	}
}

func TestBuildWithBothOutAndBinReleasesUnselectedRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"fake", "out/bin", "bin/bin"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"out", "bin"} {
		testfixture.WriteExecutable(t, filepath.Join(home, d, "bin/tool"), "#!/bin/sh\nexit 0\n")
	}
	testfixture.WriteExecutable(t, filepath.Join(home, "fake/nix"), `#!/bin/sh
set -eu
ln -s "$HOME/out" "$3"
ln -s "$HOME/bin" "$3-bin"
`)
	t.Setenv("PATH", filepath.Join(home, "fake")+":/usr/bin:/bin")
	for _, expected := range []string{"", filepath.Join(home, "bin")} {
		root := "tool-" + revOne
		record, err := buildPackageAtAttribute(paths, "tool", "tool", revOne, root, expected)
		if err != nil {
			t.Fatal(err)
		}
		keep, drop := root, root+"-bin"
		if expected != "" {
			keep, drop = drop, keep
		}
		if record.Root != keep {
			t.Fatal(record.Root)
		}
		if _, err := os.Lstat(filepath.Join(paths.StateDir, drop)); !os.IsNotExist(err) {
			t.Fatal("orphan output", drop)
		}
		if err := forgetRoot(paths, record.Root, record.Output); err != nil {
			t.Fatal(err)
		}
	}
}
