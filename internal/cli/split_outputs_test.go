package cli

import (
	"os"
	"path/filepath"
	"testing"

	"nixmug/internal/testfixture"
)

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
