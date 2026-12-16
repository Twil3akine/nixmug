package macapp

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/cask"
	"nixmug/internal/macos"
)

func TestCaskCopyChecksFullContentsAndExactModes(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "data")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	dmg, err := appBundleDigest(dir)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := bundleCopyDigest(dir, true)
	if err != nil || dmg == installed {
		t.Fatalf("expected separate hashes: %v", err)
	}
	r := Record{Placement: "external", BundleDigest: dmg, InstalledDigest: installed}
	for _, tc := range []struct {
		mode  os.FileMode
		data  string
		match bool
	}{
		{0644, "original", true}, {0600, "original", false}, {0755, "original", false}, {0664, "original", false}, {0644, "modified", false},
	} {
		if err := os.WriteFile(file, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, tc.mode); err != nil {
			t.Fatal(err)
		}
		got, err := appBundleDigest(dir)
		if err != nil || (got == r.diskDigest()) != tc.match {
			t.Fatalf("mode %o content %s: %v", tc.mode, tc.data, err)
		}
	}
}

func TestIntelRecoveryRequiresExternalSignedIntelOnlyApp(t *testing.T) {
	old := appArch
	appArch = "arm64"
	t.Cleanup(func() { appArch = old })
	base := Record{TeamID: "AB12345678", Placement: "external", Architectures: []string{"x86_64"}}
	if !intelRecovery(base) {
		t.Fatal("expected an existing signed Intel app to support recovery")
	}
	if err := materializeAppAt(base, "", "", ""); err == nil || !strings.Contains(err.Error(), "restore media only") {
		t.Fatalf("expected external placement to prevent installation, got %v", err)
	}
	for _, change := range []func(*Record){
		func(r *Record) { r.Placement = "" },
		func(r *Record) { r.Placement = "managed" },
		func(r *Record) { r.TeamID = "" },
		func(r *Record) { r.AdHoc = true },
		func(r *Record) { r.SourceKind = "catalog" },
		func(r *Record) { r.SourceToken = "demo" },
		func(r *Record) { r.Architectures = []string{"i386"} },
		func(r *Record) { r.Architectures = []string{"x86_64", "x86_64"} },
	} {
		other := base
		change(&other)
		if intelRecovery(other) {
			t.Fatalf("unexpected recovery exception: %+v", other)
		}
	}
}

func TestCatalogImportChecksAndPreservesPublishedSignatures(t *testing.T) {
	oldFile, oldInspect, oldCandidate := appCatalogFile, appDirectInspector, appCandidateInspector
	oldURL, oldClient := appSourceURLValidator, appSourceClientFactory
	t.Cleanup(func() {
		appCatalogFile, appDirectInspector, appCandidateInspector = oldFile, oldInspect, oldCandidate
		appSourceURLValidator, appSourceClientFactory = oldURL, oldClient
	})
	rec := setupImportFixture(t).record
	data := "signed DMG"
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	d := appDistributionFromRecord(rec)
	d.DMGSHA256, d.DMGSHA512 = fmt.Sprintf("%x", sha256.Sum256([]byte(data))), fmt.Sprintf("%x", sha512.Sum512([]byte(data)))
	d.DMGSize = int64(len(data))
	d.SparklePublicKey = base64.StdEncoding.EncodeToString(pub)
	d.SparkleEd25519 = base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(data)))
	appCatalogFile = filepath.Join(t.TempDir(), "catalog.json")
	appSourceURLValidator = func(string) error { return nil }
	appSourceClientFactory = func() *http.Client {
		return &http.Client{Transport: adoptRoundTripper(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
		})}
	}
	inspections := 0
	appDirectInspector = func(_ string, _ cask.Candidate, sha string, size int64, _ string) (Record, error) {
		inspections++
		rec.DMGSHA256, rec.DMGSize = sha, size
		return rec, nil
	}
	for _, valid := range []bool{true, false} {
		if !valid {
			d.SparkleEd25519 = base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte("other release")))
		}
		b, err := json.Marshal([]Distribution{d})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(appCatalogFile, b, 0600); err != nil {
			t.Fatal(err)
		}
		got, err := prepareImportSource("catalog:"+rec.Name, "")
		if err == nil {
			got.cleanup()
		}
		if valid {
			if err != nil || got.record.DMGSHA512 != d.DMGSHA512 || got.record.SparklePublicKey != d.SparklePublicKey || got.record.SparkleEd25519 != d.SparkleEd25519 {
				t.Errorf("lost catalog verification data: %+v, %v", got.record, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "Ed25519") || inspections != 1 {
			t.Errorf("bad signature reached bundle inspection: calls=%d err=%v", inspections, err)
		}
	}

	d.SignatureTeamID, d.AdHocSignature = "", true
	d.SparklePublicKey, d.SparkleEd25519 = "", ""
	b, err := json.Marshal([]Distribution{d})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(appCatalogFile, b, 0600); err != nil {
		t.Fatal(err)
	}
	appCandidateInspector = func(_ string, expected Record) (string, string, error) {
		if !expected.AdHoc || expected.TeamID != "" || expected.BundleID != d.BundleID || expected.DMGSHA256 != d.DMGSHA256 {
			t.Fatal("lost the pinned ad hoc identity")
		}
		return rec.BundleCDHash, rec.BundleDigest, nil
	}
	got, err := prepareImportSource("catalog:"+d.Name, "")
	if err != nil {
		t.Fatal(err)
	}
	defer got.cleanup()
	if !got.record.AdHoc || got.record.BundleDigest != rec.BundleDigest || inspections != 1 {
		t.Fatal("expected catalog-specific verification")
	}
}

func TestResolveImportSourceUsesUniqueExactBundleNameFromCatalog(t *testing.T) {
	oldFile, oldIndex := appCatalogFile, appCaskIndexFetcher
	t.Cleanup(func() { appCatalogFile, appCaskIndexFetcher = oldFile, oldIndex })
	data, err := json.Marshal([]Distribution{{Name: "example", BundleName: "Example.app"}})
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
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{}, nil }
	appImportSourcePreparer = func(string, string) (preparedImportSource, error) {
		return preparedImportSource{record: f.record, dmg: "/tmp/fake.dmg", cleanup: func() {}}, nil
	}
	appImportConfirmer = func(string, Record) bool { return true }
	appBundleInspector = func(path string, rec Record) (string, string, error) {
		if path != f.path {
			return "", "", errors.New("unexpected path")
		}
		return f.record.BundleCDHash, f.record.BundleDigest, nil
	}
	appImportPinnedStore = func(_, _ string, _ Distribution, _ string) (Record, error) {
		rec := f.record
		rec.StorePath = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-import-dmg"
		return rec, nil
	}
	appCandidateInspector = func(string, Record) (string, string, error) {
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
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{}, nil }
	appImportSourcePreparer = func(string, string) (preparedImportSource, error) {
		return preparedImportSource{record: f.record, dmg: "/tmp/fake.dmg", cleanup: func() {}}, nil
	}
	appImportConfirmer = func(string, Record) bool { t.Fatal("must reject before confirmation"); return false }
	appBundleInspector = func(string, Record) (string, string, error) {
		return strings.Repeat("0", 40), f.record.BundleDigest, nil
	}
	appImportPinnedStore = func(string, string, Distribution, string) (Record, error) {
		t.Fatal("must reject before pinning")
		return Record{}, nil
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
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{}, nil }
	appImportSourcePreparer = func(string, string) (preparedImportSource, error) {
		return preparedImportSource{record: f.record, dmg: "/tmp/fake.dmg", cleanup: func() {}}, nil
	}
	appImportConfirmer = func(string, Record) bool { return true }
	checks := 0
	appBundleInspector = func(string, Record) (string, string, error) {
		checks++
		if checks <= 2 {
			return f.record.BundleCDHash, f.record.BundleDigest, nil
		}
		return strings.Repeat("0", 40), f.record.BundleDigest, nil
	}
	appImportPinnedStore = func(_, roots string, _ Distribution, _ string) (Record, error) {
		rec := f.record
		rec.StorePath = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-import-dmg"
		if err := os.MkdirAll(roots, 0700); err != nil {
			return Record{}, err
		}
		if err := os.Symlink(rec.StorePath, filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)); err != nil {
			return Record{}, err
		}
		return rec, nil
	}
	appCandidateInspector = func(string, Record) (string, string, error) {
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
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{}, nil }
	appManagedAppAuditor = func() {}
	appDiskInspector = func(string, Record) (diskAppIdentity, string) {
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
	if err := writeAppState(statePath, appState{Version: 1, Apps: map[string]Record{rec.Name: rec}}); err != nil {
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
	if err := writeAppState(statePath, appState{Version: 1, Apps: map[string]Record{rec.Name: rec}}); err != nil {
		t.Fatal(err)
	}
	appRestorePin = func(_, _ string, got Record) (Record, error) { return got, nil }
	appRestoreDMGVerifier = func(string, Distribution) error { return nil }
	appCandidateInspector = func(string, Record) (string, string, error) { return rec.BundleCDHash, rec.BundleDigest, nil }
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
	record Record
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
	return importFixture{path: path, record: Record{Name: "example", BundleName: "Example.app", SourceURL: "https://example.invalid/Example.dmg", Version: "1.0", BundleVersion: "1.0", BundleID: "org.example.demo", BundleBuild: "10", TeamID: "ABCDE12345", SignatureSubject: "Developer ID Application: Demo (ABCDE12345)", MinimumOS: "13.0", Architectures: []string{"arm64"}, DMGSHA256: strings.Repeat("a", 64), DMGSize: 10, BundleCDHash: strings.Repeat("b", 40), BundleDigest: strings.Repeat("c", 64)}}
}
