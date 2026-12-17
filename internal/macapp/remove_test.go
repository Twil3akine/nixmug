package macapp

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveRecordedAppPreservesDataAndRollsBackFailedMove(t *testing.T) {
	f := removalFixture(t)
	if err := RemoveRecord(f.current, nil); err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("Trash unavailable")
	if err := RemoveRecord(f.current, func() error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("failed Trash move: %v", err)
	}
	for _, r := range []Record{f.current, f.previous} {
		if target, err := os.Readlink(filepath.Join(f.roots, r.Name+"-"+r.DMGSHA256)); err != nil || target != r.StorePath {
			t.Fatalf("lost root %v %v", target, err)
		}
	}
	trash := filepath.Join(t.TempDir(), f.current.BundleName)
	if err := RemoveRecord(f.current, func() error { return os.Rename(f.target, trash) }); err != nil {
		t.Fatal(err)
	}
	state, err := readAppState(f.statePath)
	if err != nil || len(state.Apps) != 0 {
		t.Fatalf("state: %v %v", state, err)
	}
	entries, err := os.ReadDir(f.roots)
	if err != nil || len(entries) > 0 {
		t.Fatalf("root cleanup: %v %v", entries, err)
	}
	if readVersion(t, trash) != f.current.Version {
		t.Fatal("unexpected app in Trash")
	}
}

func TestRemoveRecordRefusesDifferentContents(t *testing.T) {
	f := removalFixture(t)
	if err := os.WriteFile(filepath.Join(f.target, "version.txt"), []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveRecord(f.current, func() error { t.Fatal("moved a different app"); return nil }); err == nil {
		t.Fatal("unexpected success")
	}
}

func removalFixture(t *testing.T) restoreFixture {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	f := setupRestoreFixture(t)
	state, err := readAppState(f.statePath)
	if err != nil {
		t.Fatal(err)
	}
	f.current = state.Apps[f.current.Name]
	return f
}
