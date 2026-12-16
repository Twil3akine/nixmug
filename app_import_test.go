package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveImportSourceUsesUniqueExactBundleNameFromCatalog(t *testing.T) {
	oldFile, oldIndex := appCatalogFile, appCaskIndexFetcher
	t.Cleanup(func() { appCatalogFile, appCaskIndexFetcher = oldFile, oldIndex })
	data, err := json.Marshal([]appDistribution{{Name: "example", BundleName: "Example.app"}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	appCatalogFile = path
	appCaskIndexFetcher = func() (map[string]json.RawMessage, error) {
		t.Fatal("unique catalog entry should avoid broad Cask search")
		return nil, nil
	}
	source, err := resolveImportSource("/Applications/Example.app")
	if err != nil || source != "catalog:example" {
		t.Fatalf("source=%q err=%v", source, err)
	}
}

func TestImportAppRegistersMatchingExternalBundleWithoutWritingIt(t *testing.T) {
	f := setupImportFixture(t)
	oldOS, oldArch, oldHome := appOS, appArch, os.Getenv("HOME")
	oldRun, oldPrepare, oldConfirm, oldInspect, oldPin, oldCandidate, oldWriter := appRunningCode, appImportSourcePreparer, appImportConfirmer, appBundleInspector, appImportPinnedStore, appCandidateInspector, appImportStateWriter
	t.Cleanup(func() {
		appOS, appArch, appRunningCode, appImportSourcePreparer, appImportConfirmer, appBundleInspector, appImportPinnedStore, appCandidateInspector, appImportStateWriter = oldOS, oldArch, oldRun, oldPrepare, oldConfirm, oldInspect, oldPin, oldCandidate, oldWriter
		_ = os.Setenv("HOME", oldHome)
	})
	appOS, appArch = "darwin", "arm64"
	_ = os.Setenv("HOME", t.TempDir())
	appRunningCode = func(string) (runningCode, error) { return runningCode{}, nil }
	appImportSourcePreparer = func(string) (preparedImportSource, error) {
		return preparedImportSource{record: f.record, dmg: "/tmp/fake.dmg", cleanup: func() {}}, nil
	}
	appImportConfirmer = func(string, appRecord) bool { return true }
	appBundleInspector = func(path string, rec appRecord) (string, string, error) {
		if path != f.path {
			return "", "", errors.New("unexpected path")
		}
		return f.record.BundleCDHash, f.record.BundleDigest, nil
	}
	appImportPinnedStore = func(_, _ string, _ appDistribution, _ string) (appRecord, error) {
		rec := f.record
		rec.StorePath = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-import-dmg"
		return rec, nil
	}
	appCandidateInspector = func(string, appRecord) (string, string, error) {
		return f.record.BundleCDHash, f.record.BundleDigest, nil
	}
	if code := importApp(f.path, "cask:example"); code != 0 {
		t.Fatalf("import exit=%d", code)
	}
	statePath := filepath.Join(os.Getenv("HOME"), ".local/share/nixmug/apps/apps.json")
	state, err := readAppState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	got := state.Apps[f.record.Name]
	if got.Placement != "external" || got.InstalledPath != f.path || got.StorePath == "" {
		t.Fatalf("record=%+v", got)
	}
	data, err := os.ReadFile(filepath.Join(f.path, "marker"))
	if err != nil || string(data) != "untouched" {
		t.Fatalf("external app changed: %q, %v", data, err)
	}
}

func TestImportAppRejectsMismatchedExistingBundleBeforePinning(t *testing.T) {
	f := setupImportFixture(t)
	oldOS, oldArch, oldHome := appOS, appArch, os.Getenv("HOME")
	oldRun, oldPrepare, oldConfirm, oldInspect, oldPin := appRunningCode, appImportSourcePreparer, appImportConfirmer, appBundleInspector, appImportPinnedStore
	t.Cleanup(func() {
		appOS, appArch, appRunningCode, appImportSourcePreparer, appImportConfirmer, appBundleInspector, appImportPinnedStore = oldOS, oldArch, oldRun, oldPrepare, oldConfirm, oldInspect, oldPin
		_ = os.Setenv("HOME", oldHome)
	})
	appOS, appArch = "darwin", "arm64"
	_ = os.Setenv("HOME", t.TempDir())
	appRunningCode = func(string) (runningCode, error) { return runningCode{}, nil }
	appImportSourcePreparer = func(string) (preparedImportSource, error) {
		return preparedImportSource{record: f.record, dmg: "/tmp/fake.dmg", cleanup: func() {}}, nil
	}
	appImportConfirmer = func(string, appRecord) bool { t.Fatal("must reject before confirmation"); return false }
	appBundleInspector = func(string, appRecord) (string, string, error) {
		return strings.Repeat("0", 40), f.record.BundleDigest, nil
	}
	appImportPinnedStore = func(string, string, appDistribution, string) (appRecord, error) {
		t.Fatal("must reject before pinning")
		return appRecord{}, nil
	}
	if code := importApp(f.path, "cask:example"); code == 0 {
		t.Fatal("expected mismatch rejection")
	}
	statePath := filepath.Join(os.Getenv("HOME"), ".local/share/nixmug/apps/apps.json")
	if _, err := os.Lstat(statePath); !os.IsNotExist(err) {
		t.Fatalf("state was written: %v", err)
	}
}

func TestImportAppRemovesNewRootIfFinalExternalRecheckFails(t *testing.T) {
	f := setupImportFixture(t)
	home := t.TempDir()
	oldOS, oldArch, oldHome := appOS, appArch, os.Getenv("HOME")
	oldRun, oldPrepare, oldConfirm, oldInspect, oldPin, oldCandidate := appRunningCode, appImportSourcePreparer, appImportConfirmer, appBundleInspector, appImportPinnedStore, appCandidateInspector
	t.Cleanup(func() {
		appOS, appArch, appRunningCode, appImportSourcePreparer, appImportConfirmer, appBundleInspector, appImportPinnedStore, appCandidateInspector = oldOS, oldArch, oldRun, oldPrepare, oldConfirm, oldInspect, oldPin, oldCandidate
		_ = os.Setenv("HOME", oldHome)
	})
	appOS, appArch = "darwin", "arm64"
	_ = os.Setenv("HOME", home)
	appRunningCode = func(string) (runningCode, error) { return runningCode{}, nil }
	appImportSourcePreparer = func(string) (preparedImportSource, error) {
		return preparedImportSource{record: f.record, dmg: "/tmp/fake.dmg", cleanup: func() {}}, nil
	}
	appImportConfirmer = func(string, appRecord) bool { return true }
	checks := 0
	appBundleInspector = func(string, appRecord) (string, string, error) {
		checks++
		if checks <= 2 {
			return f.record.BundleCDHash, f.record.BundleDigest, nil
		}
		return strings.Repeat("0", 40), f.record.BundleDigest, nil
	}
	appImportPinnedStore = func(_, roots string, _ appDistribution, _ string) (appRecord, error) {
		rec := f.record
		rec.StorePath = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-import-dmg"
		if err := os.MkdirAll(roots, 0700); err != nil {
			return appRecord{}, err
		}
		if err := os.Symlink(rec.StorePath, filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)); err != nil {
			return appRecord{}, err
		}
		return rec, nil
	}
	appCandidateInspector = func(string, appRecord) (string, string, error) {
		return f.record.BundleCDHash, f.record.BundleDigest, nil
	}
	if code := importApp(f.path, "cask:example"); code == 0 {
		t.Fatal("expected final recheck failure")
	}
	root := filepath.Join(home, ".local/share/nixmug/apps/roots", f.record.Name+"-"+f.record.DMGSHA256)
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("new root remains: %v", err)
	}
	statePath := filepath.Join(home, ".local/share/nixmug/apps/apps.json")
	if _, err := os.Lstat(statePath); !os.IsNotExist(err) {
		t.Fatalf("state was written: %v", err)
	}
}

func TestSyncExternalAppIsReadOnlyNoOpWhenMatching(t *testing.T) {
	f := setupImportFixture(t)
	home := t.TempDir()
	oldOS, oldArch, oldHome := appOS, appArch, os.Getenv("HOME")
	oldRun, oldAudit, oldDisk := appRunningCode, appManagedAppAuditor, appDiskInspector
	t.Cleanup(func() {
		appOS, appArch, appRunningCode, appManagedAppAuditor, appDiskInspector = oldOS, oldArch, oldRun, oldAudit, oldDisk
		_ = os.Setenv("HOME", oldHome)
	})
	appOS, appArch = "darwin", "arm64"
	_ = os.Setenv("HOME", home)
	appRunningCode = func(string) (runningCode, error) { return runningCode{}, nil }
	appManagedAppAuditor = func() {}
	appDiskInspector = func(string, appRecord) (diskAppIdentity, string) {
		return diskAppIdentity{}, "matches Nix record (1.0 build 10)"
	}
	statePath := filepath.Join(home, ".local/share/nixmug/apps/apps.json")
	if err := os.MkdirAll(filepath.Dir(statePath), 0700); err != nil {
		t.Fatal(err)
	}
	rec := f.record
	rec.Placement = "external"
	rec.InstalledPath = f.path
	rec.StorePath = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-import-dmg"
	if err := writeAppState(statePath, appState{Version: 1, Apps: map[string]appRecord{rec.Name: rec}}); err != nil {
		t.Fatal(err)
	}
	if code := syncApps(rec.Name); code != 0 {
		t.Fatalf("sync exit=%d", code)
	}
	data, err := os.ReadFile(filepath.Join(f.path, "marker"))
	if err != nil || string(data) != "untouched" {
		t.Fatalf("external app changed: %q, %v", data, err)
	}
}

func TestRestoreExternalAppOnlyPrintsVerifiedDMGPath(t *testing.T) {
	f := setupImportFixture(t)
	home := t.TempDir()
	oldOS, oldArch, oldHome := appOS, appArch, os.Getenv("HOME")
	oldPin, oldDMG, oldCandidate := appRestorePin, appRestoreDMGVerifier, appCandidateInspector
	t.Cleanup(func() {
		appOS, appArch, appRestorePin, appRestoreDMGVerifier, appCandidateInspector = oldOS, oldArch, oldPin, oldDMG, oldCandidate
		_ = os.Setenv("HOME", oldHome)
	})
	appOS, appArch = "darwin", "arm64"
	_ = os.Setenv("HOME", home)
	rec := f.record
	rec.Placement = "external"
	rec.InstalledPath = f.path
	rec.StorePath = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-import-dmg"
	statePath := filepath.Join(home, ".local/share/nixmug/apps/apps.json")
	if err := os.MkdirAll(filepath.Dir(statePath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeAppState(statePath, appState{Version: 1, Apps: map[string]appRecord{rec.Name: rec}}); err != nil {
		t.Fatal(err)
	}
	appRestorePin = func(_, _ string, got appRecord) (appRecord, error) { return got, nil }
	appRestoreDMGVerifier = func(string, appDistribution) error { return nil }
	appCandidateInspector = func(string, appRecord) (string, string, error) { return rec.BundleCDHash, rec.BundleDigest, nil }
	if code := restoreApp(rec.Name, false); code != 0 {
		t.Fatalf("restore exit=%d", code)
	}
	data, err := os.ReadFile(filepath.Join(f.path, "marker"))
	if err != nil || string(data) != "untouched" {
		t.Fatalf("external app changed: %q, %v", data, err)
	}
}

type importFixture struct {
	path   string
	record appRecord
}

func setupImportFixture(t *testing.T) importFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "Example.app")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "marker"), []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	return importFixture{path: path, record: appRecord{Name: "example", BundleName: "Example.app", SourceURL: "https://example.invalid/Example.dmg", Version: "1.0", BundleVersion: "1.0", BundleID: "org.example.demo", BundleBuild: "10", TeamID: "ABCDE12345", SignatureSubject: "Developer ID Application: Demo (ABCDE12345)", MinimumOS: "13.0", Architectures: []string{"arm64"}, DMGSHA256: strings.Repeat("a", 64), DMGSize: 10, BundleCDHash: strings.Repeat("b", 40), BundleDigest: strings.Repeat("c", 64)}}
}
