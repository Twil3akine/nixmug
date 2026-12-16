package macapp

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInventoryInspectionDoesNotCreateAnAppLock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir, _, _, err := appStatePaths()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if records, warnings := InventoryRecords(); len(records) != 0 || len(warnings) != 0 {
		t.Fatalf("unexpected empty inventory: %v, %v", records, warnings)
	}
	if _, release, err := LockRecords(); err == nil {
		release()
		t.Fatal("inspection accepted a missing lock")
	}
	if _, err := os.Lstat(filepath.Join(dir, "lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no lock after inspection, got %v", err)
	}
}

func TestLockRecordsReleasesOnErrorAndProtectsSnapshot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir, _, _, err := appStatePaths()
	if err != nil {
		t.Fatal(err)
	}
	checkWriter := func() {
		t.Helper()
		unlock, err := lockApps(dir)
		if err != nil {
			t.Fatal(err)
		}
		unlock()
	}
	checkWriter()
	path := filepath.Join(dir, "apps.json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, release, err := LockRecords(); err == nil {
		release()
		t.Fatal("inspection accepted a corrupt record")
	}
	checkWriter()
	if err := os.WriteFile(path, []byte(`{"version":1,"apps":{"demo":{"name":"demo"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	records, release, err := LockRecords()
	if err != nil {
		t.Fatal(err)
	}
	if records["demo"].Name != "demo" {
		t.Errorf("unexpected snapshot: %v", records)
	}
	if unlock, err := lockApps(dir); err == nil {
		unlock()
		t.Error("writer acquired an exclusive lock during inspection")
	}
	release()
	checkWriter()
}
