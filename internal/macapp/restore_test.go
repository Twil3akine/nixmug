package macapp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/macos"
)

type restoreFixture struct {
	dir, roots, dest, statePath, target string
	current, previous                   Record
}

func setupRestoreFixture(t *testing.T) restoreFixture {
	t.Helper()
	home := t.TempDir()
	oldHome := os.Getenv("HOME")
	if err := os.Setenv("HOME", home); err != nil {
		t.Fatal(err)
	}
	oldOS, oldArch := appOS, appArch
	oldRun, oldDisk := appRunningCode, appDiskInspector
	oldAudit, oldConfirm := appManagedAppAuditor, appRestoreConfirm
	oldSwap, oldMaterializer := appBundleSwap, appRestoreMaterializer
	oldStateWriter, oldJournalWriter := appRestoreStateWriter, appRestoreJournalWriter
	oldJournalRemove, oldDirRemove, oldPinStat := appRestoreJournalRemover, appRestoreDirectoryRemover, appStorePathStat
	oldDMGVerifier, oldCandidateInspector, oldBundleInspector := appRestoreDMGVerifier, appCandidateInspector, appBundleInspector
	oldRestorePin := appRestorePin
	appOS, appArch = "darwin", "arm64"
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{}, nil }
	appManagedAppAuditor = func() {}
	appRestoreConfirm = func() bool { return true }
	appStorePathStat = func(string) (os.FileInfo, error) { return nil, nil }
	appRestoreDMGVerifier = func(string, Distribution) error { return nil }
	appRestorePin = func(_ string, _ string, rec Record) (Record, error) { return rec, nil }
	appRestoreJournalWriter = writeAppRestoreJournal
	appRestoreJournalRemover = os.Remove
	appRestoreDirectoryRemover = os.RemoveAll
	appRestoreStateWriter = writeAppState
	appBundleSwap = fakeBundleSwap
	appRestoreMaterializer = func(rec Record, _, _, target string) error {
		if err := os.Mkdir(target, 0700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(target, "version.txt"), []byte(rec.Version), 0600)
	}
	appCandidateInspector = func(_ string, rec Record) (string, string, error) {
		return restoreHash(rec.Version), restoreDigest(rec.Version), nil
	}
	appBundleInspector = func(path string, _ Record) (string, string, error) {
		b, err := os.ReadFile(filepath.Join(path, "version.txt"))
		if err != nil {
			return "", "", err
		}
		version := string(b)
		return restoreHash(version), restoreDigest(version), nil
	}
	appDiskInspector = func(path string, rec Record) (diskAppIdentity, string) {
		b, err := os.ReadFile(filepath.Join(path, "version.txt"))
		if err != nil {
			return diskAppIdentity{}, "unknown (cannot read fixture bundle)"
		}
		if string(b) != rec.Version {
			return diskAppIdentity{ID: rec.BundleID, Version: string(b)}, "unverified changes"
		}
		return diskAppIdentity{ID: rec.BundleID, Version: rec.Version, Build: rec.BundleBuild}, "matches Nix record"
	}
	t.Cleanup(func() {
		_ = os.Setenv("HOME", oldHome)
		appOS, appArch = oldOS, oldArch
		appRunningCode, appDiskInspector = oldRun, oldDisk
		appManagedAppAuditor, appRestoreConfirm = oldAudit, oldConfirm
		appBundleSwap, appRestoreMaterializer = oldSwap, oldMaterializer
		appRestoreStateWriter, appRestoreJournalWriter = oldStateWriter, oldJournalWriter
		appRestoreJournalRemover, appRestoreDirectoryRemover = oldJournalRemove, oldDirRemove
		appStorePathStat, appRestoreDMGVerifier = oldPinStat, oldDMGVerifier
		appRestorePin = oldRestorePin
		appCandidateInspector, appBundleInspector = oldCandidateInspector, oldBundleInspector
	})
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(roots, 0700); err != nil {
		t.Fatal(err)
	}
	current := testRestoreRecord("1.2.0", strings.Repeat("a", 64), "/nix/store/current")
	previous := testRestoreRecord("1.1.0", strings.Repeat("b", 64), "/nix/store/previous")
	target := filepath.Join(dest, current.BundleName)
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "version.txt"), []byte(current.Version), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(current.StorePath, filepath.Join(roots, current.Name+"-"+current.DMGSHA256)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(previous.StorePath, filepath.Join(roots, previous.Name+"-"+previous.DMGSHA256)); err != nil {
		t.Fatal(err)
	}
	current.BundleCDHash, current.BundleDigest = restoreHash(current.Version), restoreDigest(current.Version)
	previous.BundleCDHash, previous.BundleDigest = restoreHash(previous.Version), restoreDigest(previous.Version)
	previous.InstalledPath = target
	current.InstalledPath, current.Previous = target, &previous
	statePath := filepath.Join(dir, "apps.json")
	if err := writeAppState(statePath, appState{Version: 1, Apps: map[string]Record{current.Name: current}}); err != nil {
		t.Fatal(err)
	}
	return restoreFixture{dir: dir, roots: roots, dest: dest, statePath: statePath, target: target, current: current, previous: previous}
}

func TestInspectPinnedAppPreservesDirectLocalSourceKindAndRejectsWrongDMG(t *testing.T) {
	oldVerifier, oldCandidate := appRestoreDMGVerifier, appCandidateInspector
	t.Cleanup(func() { appRestoreDMGVerifier, appCandidateInspector = oldVerifier, oldCandidate })
	input := filepath.Join(t.TempDir(), "Rectangle2.0.4.dmg")
	payload := []byte("verified local DMG")
	if err := os.WriteFile(input, payload, 0600); err != nil {
		t.Fatal(err)
	}
	origin, err := localDMGQuarantineOrigin(input)
	if err != nil {
		t.Fatal(err)
	}
	wantHash, _, err := hashFileSHA256SHA512(input)
	if err != nil {
		t.Fatal(err)
	}
	rec := Record{Name: "direct-com-knollsoft-rectangle", BundleName: "Rectangle.app", SourceURL: origin, SourceKind: "direct-local", Version: "2.0.4", BundleVersion: "2.0.4", BundleID: "com.knollsoft.Rectangle", BundleBuild: "20500", TeamID: "ABCDE12345", MinimumOS: "12.0", Architectures: []string{"arm64"}, DMGSHA256: wantHash, DMGSize: int64(len(payload)), StorePath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-rectangle-dmg", BundleCDHash: strings.Repeat("a", 40), BundleDigest: strings.Repeat("b", 64)}
	appRestoreDMGVerifier = func(path string, d Distribution) error {
		if path != rec.StorePath || d.SourceKind != "direct-local" || d.DMGURL != origin {
			return errors.New("direct-local source identity was lost")
		}
		actual, _, err := hashFileSHA256SHA512(input)
		if err != nil {
			return err
		}
		if actual != d.DMGSHA256 {
			return errors.New("wrong DMG hash")
		}
		return nil
	}
	appCandidateInspector = func(path string, got Record) (string, string, error) {
		if path != rec.StorePath || got.SourceKind != "direct-local" {
			return "", "", errors.New("candidate record lost direct-local source kind")
		}
		return rec.BundleCDHash, rec.BundleDigest, nil
	}
	if _, _, err := inspectPinnedApp(rec); err != nil {
		t.Fatalf("valid imported local DMG rejected: %v", err)
	}
	if err := os.WriteFile(input, []byte("wrong DMG"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := inspectPinnedApp(rec); err == nil {
		t.Fatal("wrong local DMG was accepted")
	}
}

func testRestoreRecord(version, sha, store string) Record {
	return Record{Name: "sketch", BundleName: "Sketch.app", SourceURL: "https://example.test/sketch.dmg", Version: version, BundleVersion: version, BundleID: "org.example.sketch", BundleBuild: version, TeamID: "ABCDE12345", MinimumOS: "12.0", Architectures: []string{"arm64"}, DMGSHA256: sha, DMGSize: 3, StorePath: store}
}

func restoreHash(version string) string   { return fmt.Sprintf("cdhash-%s", version) }
func restoreDigest(version string) string { return fmt.Sprintf("digest-%s", version) }

func fakeBundleSwap(source, target string) error {
	tmp, err := os.MkdirTemp(filepath.Dir(source), ".swap-test-")
	if err != nil {
		return err
	}
	if err := os.Remove(tmp); err != nil {
		return err
	}
	if err := os.Rename(source, tmp); err != nil {
		return err
	}
	if err := os.Rename(target, source); err != nil {
		_ = os.Rename(tmp, source)
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Rename(source, target)
		_ = os.Rename(tmp, source)
		return err
	}
	return nil
}

func readVersion(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(path, "version.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRestoreExternalAppLocksAndSavesEachRefetchedDMG(t *testing.T) {
	f := setupRestoreFixture(t)
	rec := f.current
	external := filepath.Join(t.TempDir(), rec.BundleName)
	if err := os.Rename(f.target, external); err != nil {
		t.Fatal(err)
	}
	rec.Placement, rec.InstalledPath = "external", external
	rec.Previous.Placement, rec.Previous.InstalledPath = "external", external
	if err := writeAppState(f.statePath, appState{Version: 1, Apps: map[string]Record{rec.Name: rec}}); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockApps(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	code := restoreApp(rec.Name, 0)
	unlock()
	if code == 0 {
		t.Error("external restore ignored the app lock")
	}
	appRestorePin = func(dir, roots string, target Record) (Record, error) {
		root := filepath.Join(roots, target.Name+"-"+target.DMGSHA256)
		got, err := os.Readlink(root)
		if err != nil || got != target.StorePath {
			t.Fatalf("root diverged from saved record: %q want %q (%v)", got, target.StorePath, err)
		}
		next := "/nix/store/refetched-" + target.Version
		if got != next {
			if err := os.Remove(root); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(next, root); err != nil {
				t.Fatal(err)
			}
			target.StorePath = next
		}
		return target, nil
	}
	for _, previous := range []int{0, 1, 0, 1} {
		if code := restoreApp(rec.Name, previous); code != 0 {
			t.Fatalf("external restore previous=%v exit=%d", previous, code)
		}
	}
	state, err := readAppState(f.statePath)
	got := state.Apps[rec.Name]
	if err != nil || got.StorePath != "/nix/store/refetched-"+rec.Version || got.Previous == nil || got.Previous.StorePath != "/nix/store/refetched-"+rec.Previous.Version || got.InstalledPath != external || got.Placement != "external" {
		t.Fatalf("external restore changed placement or lost a restore path: %+v, %v", got, err)
	}
	if data, err := os.ReadFile(filepath.Join(external, "version.txt")); err != nil || string(data) != rec.Version {
		t.Fatalf("external bundle changed: %q, %v", data, err)
	}
}

func TestRestorePreviousSwapsBundleAndHistoryWithoutTouchingData(t *testing.T) {
	f := setupRestoreFixture(t)
	userData := filepath.Join(filepath.Dir(f.dest), "Sketch-user-data")
	if err := os.WriteFile(userData, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if code := restoreApp("sketch", 1); code != 0 {
		t.Fatalf("restore code=%d", code)
	}
	if got := readVersion(t, f.target); got != f.previous.Version {
		t.Fatalf("installed version=%s", got)
	}
	b, err := os.ReadFile(userData)
	if err != nil || string(b) != "keep" {
		t.Fatalf("user data changed: %q %v", b, err)
	}
	state, err := readAppState(f.statePath)
	if err != nil {
		t.Fatal(err)
	}
	rec := state.Apps["sketch"]
	if rec.Version != f.previous.Version || rec.Previous == nil || rec.Previous.Version != f.current.Version || rec.Previous.Previous != nil {
		t.Fatalf("restore history not exchanged: current=%s previous=%v", rec.Version, rec.Previous)
	}
	if _, err := os.Lstat(appRestoreJournalPath(f.dir, "sketch")); !os.IsNotExist(err) {
		t.Fatalf("journal remains after success: %v", err)
	}
	if code := restoreApp("sketch", 1); code != 0 {
		t.Fatalf("second history switch code=%d", code)
	}
	if got := readVersion(t, f.target); got != f.current.Version {
		t.Fatalf("second switch did not restore prior current version: %s", got)
	}
	state, err = readAppState(f.statePath)
	if err != nil || state.Apps["sketch"].Version != f.current.Version || state.Apps["sketch"].Previous == nil || state.Apps["sketch"].Previous.Version != f.previous.Version {
		t.Fatalf("second switch lost one-generation history: %v", err)
	}
	for _, rec := range []Record{f.current, f.previous} {
		root := filepath.Join(f.roots, rec.Name+"-"+rec.DMGSHA256)
		if got, err := os.Readlink(root); err != nil || got != rec.StorePath {
			t.Fatalf("restore root for %s was lost: target=%q err=%v", rec.Version, got, err)
		}
	}
}

func TestRestorePreviousDeclineMakesNoChanges(t *testing.T) {
	f := setupRestoreFixture(t)
	appRestoreConfirm = func() bool { return false }
	if code := restoreApp("sketch", 1); code == 0 {
		t.Fatal("declined restore unexpectedly succeeded")
	}
	if got := readVersion(t, f.target); got != f.current.Version {
		t.Fatalf("declined restore changed app to %s", got)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "lock")); !os.IsNotExist(err) {
		t.Fatalf("declined restore created a lock: %v", err)
	}
	state, err := readAppState(f.statePath)
	if err != nil || state.Apps["sketch"].Version != f.current.Version {
		t.Fatalf("declined restore changed state: %v", err)
	}
}

func TestRestoreConfirmationTreatsEOFAsDecline(t *testing.T) {
	oldStdin := os.Stdin
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := wr.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stdin = rd
	defer func() {
		os.Stdin = oldStdin
		_ = rd.Close()
	}()
	if confirmAppRestore() {
		t.Fatal("EOF confirmed app restore")
	}
}

func TestRestorePreviousRecordFailureRollsBackBundleAndPreservesHistory(t *testing.T) {
	f := setupRestoreFixture(t)
	appRestoreStateWriter = func(string, appState) error { return errors.New("injected state write failure") }
	if code := restoreApp("sketch", 1); code == 0 {
		t.Fatal("injected state failure unexpectedly succeeded")
	}
	if got := readVersion(t, f.target); got != f.current.Version {
		t.Fatalf("rollback did not restore app: %s", got)
	}
	state, err := readAppState(f.statePath)
	if err != nil || state.Apps["sketch"].Version != f.current.Version {
		t.Fatalf("record changed on failed restore: %v", err)
	}
	if _, err := os.Lstat(appRestoreJournalPath(f.dir, "sketch")); !os.IsNotExist(err) {
		t.Fatalf("journal remains after successful rollback: %v", err)
	}
}

func TestRestorePreviousRollbackFailureKeepsBothBundlesAndJournal(t *testing.T) {
	f := setupRestoreFixture(t)
	calls := 0
	appBundleSwap = func(source, target string) error {
		calls++
		if calls == 2 {
			return errors.New("injected rollback failure")
		}
		return fakeBundleSwap(source, target)
	}
	appRestoreStateWriter = func(string, appState) error { return errors.New("injected state write failure") }
	if code := restoreApp("sketch", 1); code == 0 {
		t.Fatal("injected rollback failure unexpectedly succeeded")
	}
	if got := readVersion(t, f.target); got != f.previous.Version {
		t.Fatalf("post-swap target=%s", got)
	}
	entries, err := os.ReadDir(f.dest)
	if err != nil {
		t.Fatal(err)
	}
	var staged string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".nixmug-restore-sketch-") {
			staged = filepath.Join(f.dest, entry.Name(), f.current.BundleName)
		}
	}
	if staged == "" || readVersion(t, staged) != f.current.Version {
		t.Fatal("old bundle was not retained in staging")
	}
	if _, err := os.Stat(appRestoreJournalPath(f.dir, "sketch")); err != nil {
		t.Fatalf("recovery journal missing: %v", err)
	}
	if code := restoreApp("sketch", 1); code == 0 {
		t.Fatal("pending journal did not block another restore")
	}
	if got := readVersion(t, f.target); got != f.previous.Version {
		t.Fatalf("blocked retry changed target: %s", got)
	}
}

func TestRestoreCleanupFailureKeepsJournalAndDoesNotChangeAppData(t *testing.T) {
	f := setupRestoreFixture(t)
	appRestoreStateWriter = func(string, appState) error { return errors.New("injected state write failure") }
	appRestoreDirectoryRemover = func(string) error { return errors.New("injected cleanup failure") }
	if code := restoreApp("sketch", 1); code == 0 {
		t.Fatal("injected cleanup failure unexpectedly succeeded")
	}
	if got := readVersion(t, f.target); got != f.current.Version {
		t.Fatalf("failed cleanup changed target: %s", got)
	}
	if _, err := os.Stat(appRestoreJournalPath(f.dir, "sketch")); err != nil {
		t.Fatalf("journal removed after cleanup failure: %v", err)
	}
}

func TestRestoreMaterializeFailureCleansOnlyItsOwnStage(t *testing.T) {
	f := setupRestoreFixture(t)
	appRestoreMaterializer = func(_ Record, _, _, target string) error {
		if err := os.Mkdir(target, 0700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(target, "partial"), []byte("partial"), 0600); err != nil {
			return err
		}
		return errors.New("injected verification failure")
	}
	if code := restoreApp("sketch", 1); code == 0 {
		t.Fatal("injected materialization failure unexpectedly succeeded")
	}
	if got := readVersion(t, f.target); got != f.current.Version {
		t.Fatalf("materialize failure changed target: %s", got)
	}
	entries, err := os.ReadDir(f.dest)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".nixmug-restore-sketch-") {
			t.Fatalf("failed owned stage was not cleaned: %s", entry.Name())
		}
	}
	if _, err := os.Stat(appRestoreJournalPath(f.dir, "sketch")); !os.IsNotExist(err) {
		t.Fatalf("journal remains after safe pre-swap cleanup: %v", err)
	}
}

func TestRestoreRejectsRunningUnknownAndSymlinkTargets(t *testing.T) {
	f := setupRestoreFixture(t)
	appRunningCode = func(string) (macos.RunningCode, error) {
		return macos.RunningCode{}, errors.New("injected unknown process state")
	}
	if code := restoreApp("sketch", 1); code == 0 {
		t.Fatal("unknown running state unexpectedly allowed restore")
	}
	if got := readVersion(t, f.target); got != f.current.Version {
		t.Fatalf("unknown process state changed target: %s", got)
	}
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{}, nil }
	if err := os.RemoveAll(f.target); err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(filepath.Dir(f.dest), "External.app")
	if err := os.Mkdir(external, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(external, "version.txt"), []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, f.target); err != nil {
		t.Fatal(err)
	}
	if code := restoreApp("sketch", 1); code == 0 {
		t.Fatal("symlink target unexpectedly allowed restore")
	}
	if got := readVersion(t, external); got != "external" {
		t.Fatalf("external app was changed: %s", got)
	}
	if _, err := os.Stat(appRestoreJournalPath(f.dir, "sketch")); !os.IsNotExist(err) {
		t.Fatalf("rejected restore created journal: %v", err)
	}
}

func TestRestoreCurrentRecordIsNoOpAndSyncStatusDoesNotReplace(t *testing.T) {
	f := setupRestoreFixture(t)
	if code := restoreApp("sketch", 0); code != 0 {
		t.Fatalf("current restore no-op code=%d", code)
	}
	if code := syncApps("sketch"); code != 0 {
		t.Fatalf("matching sync returned %d", code)
	}
	if got := readVersion(t, f.target); got != f.current.Version {
		t.Fatalf("sync replaced current app: %s", got)
	}
	if err := os.WriteFile(filepath.Join(f.target, "version.txt"), []byte("unadopted"), 0600); err != nil {
		t.Fatal(err)
	}
	if code := syncApps("sketch"); code == 0 {
		t.Fatal("mismatched sync unexpectedly succeeded")
	}
	if got := readVersion(t, f.target); got != "unadopted" {
		t.Fatalf("sync changed mismatched app: %s", got)
	}
}

func TestSyncMatchingRunningManagedBundleIsSuccessfulNoOp(t *testing.T) {
	f := setupRestoreFixture(t)
	appRunningCode = func(bundleID string) (macos.RunningCode, error) {
		return macos.RunningCode{Found: true, PID: 123, BundlePath: f.target, ExecutablePath: filepath.Join(f.target, "Contents", "MacOS", "Sketch"), Identifier: bundleID, CDHash: f.current.BundleCDHash}, nil
	}
	if code := syncApps("sketch"); code != 0 {
		t.Fatalf("matching running app sync returned %d", code)
	}
	if got := readVersion(t, f.target); got != f.current.Version {
		t.Fatalf("running app changed: %s", got)
	}
}

func TestSyncHandlesMultipleAppsWithoutChangingMatchingOrDriftedTargets(t *testing.T) {
	f := setupRestoreFixture(t)
	notes := f.current
	notes.Name, notes.BundleName, notes.BundleID = "notes", "Notes.app", "org.example.notes"
	notes.DMGSHA256, notes.StorePath, notes.InstalledPath = strings.Repeat("c", 64), "/nix/store/notes", filepath.Join(f.dest, "Notes.app")
	notes.Previous = nil
	if err := os.Mkdir(notes.InstalledPath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notes.InstalledPath, "version.txt"), []byte("unadopted"), 0600); err != nil {
		t.Fatal(err)
	}
	state, err := readAppState(f.statePath)
	if err != nil {
		t.Fatal(err)
	}
	state.Apps["notes"] = notes
	if err := writeAppState(f.statePath, state); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(f.statePath)
	if err != nil {
		t.Fatal(err)
	}
	if code := syncApps(""); code == 0 {
		t.Fatal("sync should report a drifted target")
	}
	if got := readVersion(t, f.target); got != f.current.Version {
		t.Fatalf("matching app was changed: %s", got)
	}
	if got := readVersion(t, notes.InstalledPath); got != "unadopted" {
		t.Fatalf("drifted app was changed: %s", got)
	}
	after, err := os.ReadFile(f.statePath)
	if err != nil || string(before) != string(after) {
		t.Fatalf("sync changed app state: %v", err)
	}
}

func TestRestoreSecondGenerationPreservesFirst(t *testing.T) {
	f := setupRestoreFixture(t)
	oldest := testRestoreRecord("1.0.0", strings.Repeat("c", 64), "/nix/store/older")
	oldest.InstalledPath = f.target
	oldest.BundleCDHash, oldest.BundleDigest = restoreHash(oldest.Version), restoreDigest(oldest.Version)
	if err := os.Symlink(oldest.StorePath, filepath.Join(f.roots, oldest.Name+"-"+oldest.DMGSHA256)); err != nil {
		t.Fatal(err)
	}
	f.current.Previous.Previous = &oldest
	if err := writeAppState(f.statePath, appState{Version: 1, Apps: map[string]Record{"sketch": f.current}}); err != nil {
		t.Fatal(err)
	}
	if code := Run([]string{"restore", "sketch", "--generation", "2"}); code != 0 {
		t.Fatalf("status: %d", code)
	}
	state, err := readAppState(f.statePath)
	r := state.Apps["sketch"]
	if err != nil || readVersion(t, f.target) != oldest.Version || r.Version != oldest.Version || r.Previous == nil || r.Previous.Version != f.current.Version || r.Previous.Previous == nil || r.Previous.Previous.Version != f.previous.Version {
		t.Fatalf("incorrect generation swap: %+v %v", r, err)
	}
	r.Previous.Previous.BundleID = "example.unrelated"
	if err := validateAppRecord(r, f.roots, f.dest); err == nil {
		t.Fatal("accepted another app's history")
	}
}

func TestMissingAppRecoveryPreservesHistoryAndRollsBackOnConfigError(t *testing.T) {
	f := setupRestoreFixture(t)
	if err := os.RemoveAll(f.target); err != nil {
		t.Fatal(err)
	}
	read := func() appState {
		t.Helper()
		state, err := readAppState(f.statePath)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	name := f.current.Name
	rec := read().Apps[name]
	fail := errors.New("configuration changed")
	if err := SetRecovery(rec, false, "archive", func() error { return fail }); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	if s := read(); len(s.Archived) != 0 || s.Apps[name].Previous == nil {
		t.Fatal("failed configuration write lost the active record")
	}
	save := func() error { return nil }
	if err := SetRecovery(rec, false, "archive", save); err != nil {
		t.Fatal(err)
	}
	if records, w := InventoryRecords(); len(records)+len(w) != 0 {
		t.Fatal("archive treated as a missing installation")
	}
	archives, w := ArchivedRecords()
	if len(w) > 0 || archives[f.target].Previous == nil {
		t.Fatalf("missing archive or history: %v", w)
	}
	if code := restoreApp(name, 1); code != 0 {
		t.Fatalf("archive inspection failed: %d", code)
	}
	if _, err := os.Lstat(f.target); !os.IsNotExist(err) {
		t.Fatal("archive inspection installed an app")
	}
	if err := SetRecovery(rec, false, "forget", save); err == nil {
		t.Fatal("accepted stale selection")
	}
	if err := SetRecovery(archives[f.target], true, "forget", save); err != nil {
		t.Fatal(err)
	}
	if s := read(); len(s.Apps)+len(s.Archived) != 0 || len(s.History) != 1 || s.History[0].Previous == nil {
		t.Fatal("forget must preserve history outside the active and archived records")
	}
	for _, r := range []Record{f.current, f.previous} {
		if target, err := os.Readlink(filepath.Join(f.roots, name+"-"+r.DMGSHA256)); err != nil || target != r.StorePath {
			t.Fatal("saved image root changed")
		}
	}
}
