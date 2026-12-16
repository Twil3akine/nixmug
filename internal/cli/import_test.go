package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestImportRequiresEveryCommandToMatchWithoutReplacingLinks(t *testing.T) {
	tmp := t.TempDir()
	paths := userPaths{BinDir: filepath.Join(tmp, "publish")}
	base, profile := filepath.Join(tmp, "bin"), filepath.Join(tmp, "profile")
	for _, dir := range []string{base, profile, paths.BinDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", paths.BinDir+string(os.PathListSeparator)+profile)
	commands := []string{"foo", "bar"}
	for _, cmd := range commands {
		target := filepath.Join(base, cmd)
		if err := os.WriteFile(target, []byte("example"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(profile, cmd)); err != nil {
			t.Fatal(err)
		}
	}
	check := func() error { return verifyImportCommands(paths, lockState{}, tmp, commands) }
	if err := check(); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "foo"), filepath.Join(paths.BinDir, "foo")); err != nil {
		t.Fatal(err)
	}
	if check() == nil {
		t.Fatal("accepted a link outside NixMug ownership")
	}
	if err := os.Remove(filepath.Join(paths.BinDir, "foo")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(profile, "bar")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "bar"), []byte("example"), 0700); err != nil {
		t.Fatal(err)
	}
	if check() == nil {
		t.Fatal("accepted a different executable with the same contents")
	}
}
