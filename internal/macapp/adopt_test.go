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

	"nixmug/internal/macos"
)

type adoptRoundTripper func(*http.Request) (*http.Response, error)

func (f adoptRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func setupAdoptFixture(t *testing.T, sameVersion bool, failWrite bool, candidateMismatch bool) (string, string, string, Record, *[]string) {
	t.Helper()
	oldOS, oldArch, oldHome := appOS, appArch, os.Getenv("HOME")
	oldTool, oldRun := appToolRunner, appRunningCode
	oldFeed, oldDownload, oldCandidate, oldBundle, oldPin, oldWriter, oldStoreStat := appOfficialFeedFetcher, appOfficialDMGFetcher, appCandidateInspector, appBundleInspector, appPinDistribution, appStateWriter, appStorePathStat
	t.Cleanup(func() {
		appOS, appArch, appToolRunner, appRunningCode = oldOS, oldArch, oldTool, oldRun
		appOfficialFeedFetcher, appOfficialDMGFetcher, appCandidateInspector, appBundleInspector, appPinDistribution, appStateWriter, appStorePathStat = oldFeed, oldDownload, oldCandidate, oldBundle, oldPin, oldWriter, oldStoreStat
		_ = os.Setenv("HOME", oldHome)
	})
	home := t.TempDir()
	_ = os.Setenv("HOME", home)
	appOS, appArch = "darwin", "arm64"
	useTestCatalog(t)
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{}, nil }
	appStorePathStat = func(path string) (os.FileInfo, error) {
		if strings.HasPrefix(path, "/nix/store/") {
			return os.Stat(home)
		}
		return nil, os.ErrNotExist
	}
	appToolRunner = func(name string, args ...string) (string, error) {
		if name == "plutil" {
			version, build := "1.1.19", "1.1.19"
			if sameVersion {
				version, build = "1.1.18", "1.1.18"
			}
			return fmt.Sprintf(`{"CFBundleIdentifier":"org.example.sketch","CFBundleShortVersionString":%q,"CFBundleVersion":%q,"LSMinimumSystemVersion":"12.0"}`, version, build), nil
		}
		return "", errors.New("unexpected tool call")
	}
	dir := filepath.Join(home, ".local", "share", "nixmug", "apps")
	roots := filepath.Join(dir, "roots")
	dest := filepath.Join(home, "Applications", "NixMug")
	installed := filepath.Join(dest, "Sketch.app")
	if err := os.MkdirAll(filepath.Join(installed, "Contents"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installed, "Contents", "payload"), []byte("same update bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	old := Record{Name: "sketch", BundleName: "Sketch.app", SourceURL: "https://updates.example.org/artifacts/sketch-1.1.18.dmg", Version: "1.1.18", BundleVersion: "1.1.18", BundleID: "org.example.sketch", BundleBuild: "1.1.18", TeamID: "ABCDE12345", MinimumOS: "12.0", Architectures: []string{"arm64"}, DMGSHA256: strings.Repeat("a", 64), DMGSize: 20, StorePath: "/nix/store/old", InstalledPath: installed, BundleCDHash: "old-cdhash"}
	if sameVersion {
		old.Version, old.BundleVersion, old.BundleBuild, old.BundleCDHash = "1.1.18", "1.1.18", "1.1.18", "new-cdhash"
	}
	previous := old
	previous.DMGSHA256 = strings.Repeat("b", 64)
	previous.StorePath = "/nix/store/previous"
	old.Previous = &previous
	if err := os.MkdirAll(roots, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(old.StorePath, filepath.Join(roots, old.Name+"-"+old.DMGSHA256)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(previous.StorePath, filepath.Join(roots, previous.Name+"-"+previous.DMGSHA256)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(dir, "apps.json")
	if err := os.WriteFile(statePath, []byte(`{"version":1,"unknown_state":{"keep":true},"apps":{"sketch":{"name":"sketch","bundle_name":"Sketch.app","source_url":"https://updates.example.org/artifacts/sketch-1.1.18.dmg","version":"1.1.18","bundle_version":"1.1.18","bundle_id":"org.example.sketch","bundle_build":"1.1.18","team_id":"ABCDE12345","minimum_os":"12.0","architectures":["arm64"],"dmg_sha256":"`+old.DMGSHA256+`","dmg_size":20,"store_path":"/nix/store/old","installed_path":"`+installed+`","bundle_cdhash":"`+old.BundleCDHash+`","unknown_record":{"keep":"yes"}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	state, err := readAppState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	record := state.Apps["sketch"]
	record.SourceKind = "catalog"
	record.Previous = &previous
	state.Apps["sketch"] = record
	if err := writeAppState(statePath, state); err != nil {
		t.Fatal(err)
	}
	candidateBundle := filepath.Join(t.TempDir(), "Sketch.app")
	if err := os.MkdirAll(filepath.Join(candidateBundle, "Contents"), 0700); err != nil {
		t.Fatal(err)
	}
	contents := []byte("same update bytes")
	if candidateMismatch {
		contents = []byte("tampered candidate")
	}
	if err := os.WriteFile(filepath.Join(candidateBundle, "Contents", "payload"), contents, 0600); err != nil {
		t.Fatal(err)
	}
	dmgBytes := []byte("verified fake dmg")
	sum := sha512.Sum512(dmgBytes)
	feed := []byte(fmt.Sprintf("version: 1.1.19\nfiles:\n  - url: sketch-1.1.19.dmg\n    sha512: %s\n    size: %d\n", base64.StdEncoding.EncodeToString(sum[:]), len(dmgBytes)))
	appOfficialFeedFetcher = func(string) ([]byte, error) { return feed, nil }
	appOfficialDMGFetcher = func(_ appFeedCandidate, path string) error { return os.WriteFile(path, dmgBytes, 0600) }
	appBundleInspector = func(path string, rec Record) (string, string, error) {
		if rec.BundleID != "org.example.sketch" || rec.BundleVersion == "" || rec.BundleBuild == "" {
			return "", "", errors.New("identity mismatch")
		}
		digest, err := appBundleDigest(path)
		return "new-cdhash", digest, err
	}
	appCandidateInspector = func(_ string, rec Record) (string, string, error) {
		if sameVersion {
			return "new-cdhash", appBundleDigestMust(t, installed), nil
		}
		if rec.BundleVersion != "1.1.19" || rec.BundleBuild != "1.1.19" {
			return "", "", errors.New("candidate version mismatch")
		}
		digest, err := appBundleDigest(candidateBundle)
		return "new-cdhash", digest, err
	}
	var pinnedRoots []string
	appPinDistribution = func(_ string, roots string, d Distribution, _ string) (Record, error) {
		root := filepath.Join(roots, d.Name+"-"+d.DMGSHA256)
		storePath := "/nix/store/new-verified"
		if err := os.Symlink(storePath, root); err != nil {
			return Record{}, err
		}
		pinnedRoots = append(pinnedRoots, root)
		return Record{Name: d.Name, BundleName: d.BundleName, SourceURL: d.DMGURL, Version: d.Version, BundleVersion: d.BundleVersion, BundleBuild: d.BundleBuild, BundleID: d.BundleID, TeamID: d.SignatureTeamID, MinimumOS: d.MinimumOS, Architectures: d.Architectures, DMGSHA256: d.DMGSHA256, DMGSHA512: d.DMGSHA512, DMGSize: d.DMGSize, StorePath: storePath}, nil
	}
	if failWrite {
		appStateWriter = func(string, appState) error { return errors.New("simulated state write failure") }
	}
	return home, installed, statePath, old, &pinnedRoots
}

func appBundleDigestMust(t *testing.T, path string) string {
	t.Helper()
	d, err := appBundleDigest(path)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestAdoptAppPinsVerifiedDiskVersionAndKeepsTwoPreviousRoots(t *testing.T) {
	home, installed, statePath, _, newRoots := setupAdoptFixture(t, false, false, false)
	if code := Run([]string{"adopt", "sketch"}); code != 0 {
		t.Fatalf("adopt exit=%d", code)
	}
	state, err := readAppState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	rec := state.Apps["sketch"]
	if rec.SourceKind != "catalog" || rec.BundleVersion != "1.1.19" || rec.BundleBuild != "1.1.19" || rec.BundleCDHash != "new-cdhash" || rec.BundleDigest == "" || rec.Previous == nil || rec.Previous.BundleVersion != "1.1.18" {
		t.Fatalf("adopted record=%+v", rec)
	}
	if _, err := os.Lstat(installed); err != nil {
		t.Fatalf("adopt changed/dropped disk app: %v", err)
	}
	if len(*newRoots) != 1 {
		t.Fatalf("new roots=%v", *newRoots)
	}
	roots := filepath.Join(home, ".local", "share", "nixmug", "apps", "roots")
	if _, err := os.Lstat(filepath.Join(roots, "sketch-"+rec.Previous.DMGSHA256)); err != nil {
		t.Fatalf("previous restore root not retained: %v", err)
	}
	if older := rec.Previous.Previous; older == nil || older.DMGSHA256 != strings.Repeat("b", 64) || older.Previous != nil {
		t.Fatal("lost the second generation or kept too many")
	}
	if _, err := os.Lstat(filepath.Join(roots, "sketch-"+strings.Repeat("b", 64))); err != nil {
		t.Fatalf("second recovery root not retained: %v", err)
	}
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"unknown_state"`) || !strings.Contains(string(data), `"unknown_record"`) {
		t.Fatalf("unknown state data was dropped: %s", data)
	}
}

func TestAdoptAppReusesVerifiedPreviousRootAfterRestore(t *testing.T) {
	_, _, statePath, _, newRoots := setupAdoptFixture(t, false, false, false)
	// The store, not a second copy in the downloads directory, owns these bytes.
	stored := filepath.Join(t.TempDir(), "stored.dmg")
	pin := appPinDistribution
	appPinDistribution = func(dir, roots string, d Distribution, file string) (Record, error) {
		if err := snapshotLocalMedia(stored, file); err != nil {
			return Record{}, err
		}
		return pin(dir, roots, d, file)
	}
	if code := adoptApp("sketch"); code != 0 {
		t.Fatalf("first adopt exit=%d", code)
	}
	state, err := readAppState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	// A restore swaps the two records and keeps both roots. The next
	// in-app update puts the same verified newer bundle back on disk.
	newer := state.Apps["sketch"]
	older := *newer.Previous
	newer.Previous, older.Previous = nil, &newer
	state.Apps["sketch"] = older
	if err := writeAppState(statePath, state); err != nil {
		t.Fatal(err)
	}
	oldVerify := appRestoreDMGVerifier
	t.Cleanup(func() { appRestoreDMGVerifier = oldVerify })
	verified := 0
	appRestoreDMGVerifier = func(path string, d Distribution) error {
		if path != newer.StorePath || d.DMGSHA256 != newer.DMGSHA256 {
			t.Fatal("verified the wrong DMG")
		}
		verified++
		return verifyDMGIdentity(stored, d)
	}
	appStateWriter = func(string, appState) error { return errors.New("write failed") }
	if code := adoptApp("sketch"); code == 0 {
		t.Fatal("adopt unexpectedly succeeded when saving failed")
	}
	appStateWriter = writeAppState
	if code := adoptApp("sketch"); code != 0 || verified != 2 || len(*newRoots) != 1 {
		t.Fatalf("adopt exit=%d verified=%d roots=%v", code, verified, *newRoots)
	}
	state, err = readAppState(statePath)
	active := state.Apps["sketch"]
	if err != nil || active.StorePath != newer.StorePath || active.Previous == nil || active.Previous.StorePath != older.StorePath {
		t.Fatalf("unexpected history: %+v, %v", active, err)
	}
	for _, rec := range []Record{active, *active.Previous} {
		target, err := os.Readlink(filepath.Join(filepath.Dir(statePath), "roots", rec.Name+"-"+rec.DMGSHA256))
		if err != nil || target != rec.StorePath {
			t.Fatalf("lost restore root: %s, %v", target, err)
		}
	}
}

func TestAdoptAppRejectsTamperedBundleAndKeepsRecordAndRoots(t *testing.T) {
	_, installed, statePath, old, roots := setupAdoptFixture(t, false, false, true)
	if code := Run([]string{"adopt", "sketch"}); code == 0 {
		t.Fatal("tampered candidate accepted")
	}
	state, err := readAppState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if state.Apps["sketch"].BundleVersion != old.BundleVersion || len(*roots) != 0 {
		t.Fatal("failed verification changed record or pinned a candidate")
	}
	if _, err := os.Stat(installed); err != nil {
		t.Fatalf("failed adoption changed disk app: %v", err)
	}
}

func TestAdoptAppPreservesOldRecordWhenStateWriteFails(t *testing.T) {
	home, _, statePath, old, newRoots := setupAdoptFixture(t, false, true, false)
	if code := Run([]string{"adopt", "sketch"}); code == 0 {
		t.Fatal("expected state write failure")
	}
	state, err := readAppState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if state.Apps["sketch"].BundleVersion != old.BundleVersion {
		t.Fatal("old record was overwritten")
	}
	if len(*newRoots) != 1 {
		t.Fatalf("new roots=%v", *newRoots)
	}
	if _, err := os.Lstat((*newRoots)[0]); !os.IsNotExist(err) {
		t.Fatalf("failed adoption leaked root: %v", err)
	}
	roots := filepath.Join(home, ".local", "share", "nixmug", "apps", "roots")
	if _, err := os.Lstat(filepath.Join(roots, "sketch-"+old.DMGSHA256)); err != nil {
		t.Fatalf("old root removed: %v", err)
	}
}

func TestAdoptAppPinFailurePreservesOldRestoreRoot(t *testing.T) {
	home, _, statePath, old, roots := setupAdoptFixture(t, false, false, false)
	appPinDistribution = func(string, string, Distribution, string) (Record, error) {
		return Record{}, errors.New("simulated Nix root failure")
	}
	if code := Run([]string{"adopt", "sketch"}); code == 0 {
		t.Fatal("expected Nix pin failure")
	}
	state, err := readAppState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if state.Apps["sketch"].BundleVersion != old.BundleVersion || len(*roots) != 0 {
		t.Fatal("pin failure changed record or leaked a new root")
	}
	rootPath := filepath.Join(home, ".local", "share", "nixmug", "apps", "roots", "sketch-"+old.DMGSHA256)
	if target, err := os.Readlink(rootPath); err != nil || target != old.StorePath {
		t.Fatalf("old restore root changed: target=%q err=%v", target, err)
	}
}

func TestAdoptAppNoopWhenDiskAndPinnedBundleMatch(t *testing.T) {
	_, _, statePath, old, roots := setupAdoptFixture(t, true, false, false)
	if code := Run([]string{"adopt", "sketch"}); code != 0 {
		t.Fatalf("no-op adopt exit=%d", code)
	}
	state, err := readAppState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if state.Apps["sketch"].BundleVersion != old.BundleVersion || len(*roots) != 0 {
		t.Fatal("no-op adoption changed record or roots")
	}
}

func TestAdoptAppRejectsSameVersionDifferentContents(t *testing.T) {
	_, _, statePath, old, roots := setupAdoptFixture(t, true, false, false)
	appCandidateInspector = func(string, Record) (string, string, error) { return "new-cdhash", "different-content", nil }
	if code := Run([]string{"adopt", "sketch"}); code == 0 {
		t.Fatal("same-version content difference accepted")
	}
	state, err := readAppState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if state.Apps["sketch"].BundleVersion != old.BundleVersion || len(*roots) != 0 {
		t.Fatal("same-version mismatch changed state")
	}
}

func TestDownloadOfficialNotesDMGVerifiesEnclosureSignature(t *testing.T) {
	data := []byte("fake signed dmg")
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, data)
	client := &http.Client{Transport: adoptRoundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(data))), Header: make(http.Header), Request: r}, nil
	})}
	old := appSourceClientFactory
	appSourceClientFactory = func() *http.Client { return client }
	defer func() { appSourceClientFactory = old }()
	candidate := appFeedCandidate{URL: "https://downloads.example.org/releases/Notes-update.dmg", Size: int64(len(data)), SparklePublicKey: base64.StdEncoding.EncodeToString(pub), SparkleEd25519: base64.StdEncoding.EncodeToString(sig)}
	path := filepath.Join(t.TempDir(), "candidate.dmg")
	if err := downloadOfficialAppDMG(candidate, path); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(data)
	if got, _, err := hashFileSHA256SHA512(path); err != nil || got != fmt.Sprintf("%x", hash[:]) {
		t.Fatalf("download hash=%s err=%v", got, err)
	}
	candidate.SparkleEd25519 = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	badPath := filepath.Join(t.TempDir(), "bad.dmg")
	if err := downloadOfficialAppDMG(candidate, badPath); err == nil {
		t.Fatal("bad DMG signature accepted")
	}
}

func TestAdoptAppLockFailureDoesNotChangeState(t *testing.T) {
	home, _, statePath, old, roots := setupAdoptFixture(t, false, false, false)
	dir := filepath.Join(home, ".local", "share", "nixmug", "apps")
	unlock, err := lockApps(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if code := Run([]string{"adopt", "sketch"}); code == 0 {
		t.Fatal("expected lock failure")
	}
	state, err := readAppState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if state.Apps["sketch"].BundleVersion != old.BundleVersion || len(*roots) != 0 {
		t.Fatal("lock failure changed state")
	}
}

func TestBundleDigestIncludesFileContentsAndSymlinkTarget(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Demo.app")
	if err := os.MkdirAll(filepath.Join(root, "Contents"), 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "Contents", "data")
	if err := os.WriteFile(file, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("data", filepath.Join(root, "Contents", "link")); err != nil {
		t.Fatal(err)
	}
	first := appBundleDigestMust(t, root)
	if err := os.WriteFile(file, []byte("b"), 0600); err != nil {
		t.Fatal(err)
	}
	second := appBundleDigestMust(t, root)
	if first == second {
		t.Fatal("file content change was not detected")
	}
	if err := os.Remove(filepath.Join(root, "Contents", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Contents", "other"), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other", filepath.Join(root, "Contents", "link")); err != nil {
		t.Fatal(err)
	}
	third := appBundleDigestMust(t, root)
	if second == third {
		t.Fatal("symlink target change was not detected")
	}
}

func TestAppStateKeepsUnknownFieldsAndPreviousVersion(t *testing.T) {
	input := []byte(`{"version":1,"futureState":{"x":1},"apps":{"a":{"name":"a","futureRecord":{"y":2},"previous":{"name":"old","futurePrevious":true}}}}`)
	var state appState
	if err := json.Unmarshal(input, &state); err != nil {
		t.Fatal(err)
	}
	serialized, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(serialized, &value); err != nil {
		t.Fatal(err)
	}
	if value["futureState"] == nil {
		t.Fatal("unknown state field discarded")
	}
	apps := value["apps"].(map[string]any)
	rec := apps["a"].(map[string]any)
	if rec["futureRecord"] == nil || rec["previous"].(map[string]any)["futurePrevious"] == nil {
		t.Fatalf("unknown record fields discarded: %s", serialized)
	}
}

func TestAdoptImportedElectronAppUsesTrustedUpdaterAndKeepsRestoreHistory(t *testing.T) {
	for _, kind := range []string{"direct-https", "catalog", "homebrew-cask"} {
		t.Run(kind, func(t *testing.T) { testAdoptElectron(t, kind) })
	}
}

func testAdoptElectron(t *testing.T, kind string) {
	home, _, statePath, old, _ := setupAdoptFixture(t, false, false, false)
	// Turn the fixture into an imported app name that is absent from the personal catalog.
	old.Name = "demo"
	old.SourceKind = kind
	if kind == "homebrew-cask" {
		old.SourceCatalog, old.SourceToken, old.SourceMetadataSHA256 = "homebrew/cask", "demo", strings.Repeat("f", 64)
	}
	old.Previous = nil
	_, roots, _, err := appStatePaths()
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(roots, "sketch-"+old.DMGSHA256))
	if err := os.Symlink(old.StorePath, filepath.Join(roots, "demo-"+old.DMGSHA256)); err != nil {
		t.Fatal(err)
	}
	state, err := readAppState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	state.Apps = map[string]Record{"demo": old}
	if err := writeAppState(statePath, state); err != nil {
		t.Fatal(err)
	}

	oldReader := appTrustedUpdaterSettingsReader
	appTrustedUpdaterSettingsReader = func(rec Record) (trustedUpdaterSettings, error) {
		if rec.Name != "demo" || rec.StorePath != old.StorePath {
			t.Fatalf("settings read from unexpected record: %+v", rec)
		}
		return trustedUpdaterSettings{Kind: "electron", FeedURL: "https://updates.example.com/releases/latest-mac.yml"}, nil
	}
	t.Cleanup(func() { appTrustedUpdaterSettingsReader = oldReader })

	dmg := []byte("fake electron update dmg")
	sum := sha512.Sum512(dmg)
	feed := []byte(fmt.Sprintf("version: 1.1.19\nfiles:\n  - url: update.dmg\n    sha512: %s\n    size: %d\n", base64.StdEncoding.EncodeToString(sum[:]), len(dmg)))
	appOfficialFeedFetcher = func(url string) ([]byte, error) {
		if url != "https://updates.example.com/releases/latest-mac.yml" {
			t.Fatalf("unexpected feed URL %q", url)
		}
		return feed, nil
	}
	appOfficialDMGFetcher = func(candidate appFeedCandidate, path string) error {
		if candidate.SHA512 == "" || candidate.Size != int64(len(dmg)) {
			return errors.New("candidate lacks integrity data")
		}
		return os.WriteFile(path, dmg, 0600)
	}
	oldPin := appPinDistribution
	appPinDistribution = func(_ string, rootDir string, d Distribution, _ string) (Record, error) {
		store := "/nix/store/new-verified"
		if err := os.Symlink(store, filepath.Join(rootDir, d.Name+"-"+d.DMGSHA256)); err != nil {
			return Record{}, err
		}
		return Record{Name: d.Name, BundleName: d.BundleName, SourceURL: d.DMGURL, Version: d.Version, BundleVersion: d.BundleVersion, BundleBuild: d.BundleBuild, BundleID: d.BundleID, TeamID: d.SignatureTeamID, AdHoc: d.AdHocSignature, MinimumOS: d.MinimumOS, Architectures: d.Architectures, DMGSHA256: d.DMGSHA256, DMGSHA512: d.DMGSHA512, SparklePublicKey: d.SparklePublicKey, SparkleEd25519: d.SparkleEd25519, DMGSize: d.DMGSize, StorePath: store, SourceKind: d.SourceKind}, nil
	}
	t.Cleanup(func() { appPinDistribution = oldPin })

	if code := Run([]string{"adopt", "demo"}); code != 0 {
		t.Fatalf("generic adopt exit=%d", code)
	}
	got, err := readAppState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	rec := got.Apps["demo"]
	if rec.SourceToken != old.SourceToken || rec.SourceMetadataSHA256 != "" || (rec.SourceCatalog == "personal") != (kind == "catalog") {
		t.Fatalf("incorrect source association: %+v", rec)
	}
	if rec.SourceKind != "electron-update" || rec.BundleVersion != "1.1.19" || rec.Previous == nil || rec.Previous.BundleVersion != old.BundleVersion {
		t.Fatalf("adopted app did not retain verified history: %+v", rec)
	}
	if _, err := os.Stat(filepath.Join(home, "Applications", "NixMug", "Sketch.app")); err != nil {
		t.Fatalf("existing app changed: %v", err)
	}
}
