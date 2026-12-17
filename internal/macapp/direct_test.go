package macapp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/cask"
	"nixmug/internal/macos"
	"nixmug/internal/userdir"
)

type appDirectRoundTripper func(*http.Request) (*http.Response, error)

func (f appDirectRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestLocalDMGQuarantineOriginEncodesUnicodeAndSpaces(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Café DMG #1.dmg")
	if err := os.WriteFile(path, []byte("dmg"), 0600); err != nil {
		t.Fatal(err)
	}
	origin, err := localDMGQuarantineOrigin(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateLocalDMGOrigin(origin); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(origin, "file:///") || !strings.Contains(origin, "%20") || !strings.Contains(origin, "%23") || strings.Contains(origin, " ") {
		t.Fatalf("origin is not an escaped file URL: %q", origin)
	}
}

func TestSnapshotLocalDMGRejectsSymlinksAndCopiesUnicodePath(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "📦 input DMG.dmg")
	payload := []byte("verified snapshot")
	if err := os.WriteFile(source, payload, 0600); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(dir, "stage.dmg")
	if err := snapshotLocalDMG(stage, source); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(stage)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("snapshot = %q, err=%v", got, err)
	}
	link := filepath.Join(dir, "alias.dmg")
	if err := os.Symlink(source, link); err != nil {
		t.Fatal(err)
	}
	if err := snapshotLocalDMG(filepath.Join(dir, "linked.dmg"), link); err == nil {
		t.Fatal("expected symlink refusal")
	}
}

func TestPrepareDirectAppSourceHashesAndLabelsDirectHTTPS(t *testing.T) {
	oldValidator, oldClient, oldInspector := appSourceURLValidator, appDirectHTTPClientFactory, appDirectInspector
	t.Cleanup(func() {
		appSourceURLValidator, appDirectHTTPClientFactory, appDirectInspector = oldValidator, oldClient, oldInspector
	})
	appSourceURLValidator = validateAppSourceURL
	payload := []byte("unlisted direct DMG")
	hash := sha256.Sum256(payload)
	urlText := "https://downloads.example.com/Example.dmg"
	appDirectHTTPClientFactory = func() *http.Client {
		return &http.Client{Transport: appDirectRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != urlText {
				t.Fatalf("unexpected request URL %q", req.URL)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(payload))), Header: make(http.Header), Request: req}, nil
		})}
	}
	appDirectInspector = func(path string, candidate cask.Candidate, gotHash string, size int64, _ string) (Record, error) {
		if candidate.URL != urlText || gotHash != hex.EncodeToString(hash[:]) || size != int64(len(payload)) {
			t.Fatalf("inspector input = URL %q hash %q size %d", candidate.URL, gotHash, size)
		}
		return Record{Name: "direct-org-example-demo", BundleName: "Example.app", Version: "1.0", BundleVersion: "1.0", BundleID: "org.example.demo", BundleBuild: "10", TeamID: "ABCDE12345", SignatureSubject: "Developer ID Application: Example (ABCDE12345)", MinimumOS: "13.0", Architectures: []string{"arm64"}, BundleCDHash: strings.Repeat("a", 40), BundleDigest: strings.Repeat("b", 64), DMGSHA256: gotHash, DMGSize: size}, nil
	}
	rec, stage, cleanup, err := prepareDirectAppSource(urlText, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if rec.SourceURL != urlText || rec.SourceKind != "direct-https" || rec.DMGSHA256 != hex.EncodeToString(hash[:]) {
		t.Fatalf("unexpected direct source record: %+v", rec)
	}
	if _, err := os.Stat(stage); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareDirectAppSourceRejectsQueryBeforeNetwork(t *testing.T) {
	oldValidator, oldClient := appSourceURLValidator, appDirectHTTPClientFactory
	t.Cleanup(func() { appSourceURLValidator, appDirectHTTPClientFactory = oldValidator, oldClient })
	appSourceURLValidator = validateAppSourceURL
	appDirectHTTPClientFactory = func() *http.Client { t.Fatal("network client should not be created"); return nil }
	if _, _, _, err := prepareDirectAppSource("https://downloads.example.com/Example.dmg?token=secret", ""); err == nil {
		t.Fatal("expected query rejection")
	}
}

func TestInstallDirectAppDeclinePreservesManagedStateAndDestination(t *testing.T) {
	oldHome := os.Getenv("HOME")
	home := t.TempDir()
	if err := os.Setenv("HOME", home); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Setenv("HOME", oldHome) })
	oldOS, oldArch, oldRunning := appOS, appArch, appRunningCode
	oldValidator, oldInspector, oldConfirmer, oldPinner := appSourceURLValidator, appDirectInspector, appDirectConfirmer, appDirectPinner
	t.Cleanup(func() {
		appOS, appArch, appRunningCode = oldOS, oldArch, oldRunning
		appSourceURLValidator, appDirectInspector, appDirectConfirmer, appDirectPinner = oldValidator, oldInspector, oldConfirmer, oldPinner
	})
	appOS, appArch = "darwin", "arm64"
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{}, nil }
	appSourceURLValidator = validateAppSourceURL
	appDirectInspector = func(_ string, _ cask.Candidate, hash string, size int64, _ string) (Record, error) {
		return Record{Name: "direct-org-example-demo", BundleName: "Demo.app", Version: "1.0", BundleVersion: "1.0", BundleID: "org.example.demo", BundleBuild: "10", TeamID: "ABCDE12345", SignatureSubject: "Developer ID Application: Demo (ABCDE12345)", MinimumOS: "13.0", Architectures: []string{"arm64"}, BundleCDHash: strings.Repeat("a", 40), BundleDigest: strings.Repeat("b", 64), DMGSHA256: hash, DMGSize: size}, nil
	}
	appDirectConfirmer = func(Record) bool { return false }
	appDirectPinner = func(string, string, Distribution, string) (Record, error) {
		t.Fatal("must not pin before consent")
		return Record{}, nil
	}
	input := filepath.Join(t.TempDir(), "Demo.dmg")
	if err := os.WriteFile(input, []byte("fake dmg"), 0600); err != nil {
		t.Fatal(err)
	}
	if code := installDirectApp(input); code == 0 {
		t.Fatal("expected decline status")
	}
	state := filepath.Join(home, ".local", "share", "nixmug", "apps", "apps.json")
	if _, err := os.Lstat(state); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("managed state changed after decline: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, "Applications", "NixMug", "Demo.app")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination changed after decline: %v", err)
	}
}

func TestInstallDirectAppPinFailurePreservesSourceAndRecord(t *testing.T) {
	oldHome := os.Getenv("HOME")
	home := t.TempDir()
	if err := os.Setenv("HOME", home); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Setenv("HOME", oldHome) })
	oldOS, oldArch, oldRunning := appOS, appArch, appRunningCode
	oldValidator, oldInspector, oldConfirmer, oldPinner := appSourceURLValidator, appDirectInspector, appDirectConfirmer, appDirectPinner
	t.Cleanup(func() {
		appOS, appArch, appRunningCode = oldOS, oldArch, oldRunning
		appSourceURLValidator, appDirectInspector, appDirectConfirmer, appDirectPinner = oldValidator, oldInspector, oldConfirmer, oldPinner
	})
	appOS, appArch = "darwin", "arm64"
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{}, nil }
	appSourceURLValidator = validateAppSourceURL
	appDirectInspector = func(_ string, _ cask.Candidate, hash string, size int64, _ string) (Record, error) {
		return Record{Name: "direct-org-example-demo", BundleName: "Demo.app", Version: "1.0", BundleVersion: "1.0", BundleID: "org.example.demo", BundleBuild: "10", TeamID: "ABCDE12345", SignatureSubject: "Developer ID Application: Demo (ABCDE12345)", MinimumOS: "13.0", Architectures: []string{"arm64"}, BundleCDHash: strings.Repeat("a", 40), BundleDigest: strings.Repeat("b", 64), DMGSHA256: hash, DMGSize: size}, nil
	}
	appDirectConfirmer = func(Record) bool { return true }
	appDirectPinner = func(string, string, Distribution, string) (Record, error) {
		return Record{}, errors.New("injected Nix failure")
	}
	input := filepath.Join(t.TempDir(), "Demo.dmg")
	payload := []byte("input must remain unchanged")
	if err := os.WriteFile(input, payload, 0600); err != nil {
		t.Fatal(err)
	}
	if code := installDirectApp(input); code == 0 {
		t.Fatal("expected Nix pin failure")
	}
	got, err := os.ReadFile(input)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("input changed after pin failure: %q, %v", got, err)
	}
	state := filepath.Join(home, ".local", "share", "nixmug", "apps", "apps.json")
	if _, err := os.Lstat(state); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("record changed after pin failure: %v", err)
	}
	cacheDir := filepath.Join(home, ".local", "share", "nixmug", "apps", "downloads")
	entries, err := os.ReadDir(cacheDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed DMG cache was not cleaned: %v", entries)
	}
}

func TestInstallDirectLocalDMGRecordsSourceAndPinsAfterConsent(t *testing.T) {
	oldHome := os.Getenv("HOME")
	home := t.TempDir()
	if err := os.Setenv("HOME", home); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Setenv("HOME", oldHome) })
	oldOS, oldArch, oldRunning := appOS, appArch, appRunningCode
	oldValidator, oldInspector, oldConfirmer := appSourceURLValidator, appDirectInspector, appDirectConfirmer
	oldPinner, oldWriter := appDirectPinner, appDirectStateWriter
	oldMaterializer, oldVerifier := appDirectMaterializer, appDirectInstalledVerifier
	t.Cleanup(func() {
		appOS, appArch, appRunningCode = oldOS, oldArch, oldRunning
		appSourceURLValidator, appDirectInspector, appDirectConfirmer = oldValidator, oldInspector, oldConfirmer
		appDirectPinner, appDirectStateWriter = oldPinner, oldWriter
		appDirectMaterializer, appDirectInstalledVerifier = oldMaterializer, oldVerifier
	})
	appOS, appArch = "darwin", "arm64"
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{}, nil }
	appSourceURLValidator = validateAppSourceURL
	input := filepath.Join(t.TempDir(), "Example Café.dmg")
	if err := os.WriteFile(input, []byte("fake signed dmg"), 0600); err != nil {
		t.Fatal(err)
	}
	payloadHash, _, _ := hashFileSHA256SHA512(input)
	appDirectInspector = func(path string, candidate cask.Candidate, hash string, size int64, _ string) (Record, error) {
		if candidate.URL == "" || hash != payloadHash || size <= 0 {
			t.Fatalf("unexpected verifier inputs: candidate=%+v hash=%q size=%d", candidate, hash, size)
		}
		return Record{Name: "direct-org-example-demo", BundleName: "Example.app", Version: "1.0", BundleVersion: "1.0", BundleID: "org.example.demo", BundleBuild: "17", TeamID: "ABCDE12345", SignatureSubject: "Developer ID Application: Demo (ABCDE12345)", MinimumOS: "13.0", Architectures: []string{"arm64"}, BundleCDHash: strings.Repeat("a", 40), BundleDigest: strings.Repeat("b", 64), DMGSHA256: hash, DMGSize: size}, nil
	}
	appDirectConfirmer = func(rec Record) bool {
		if rec.SourceKind != "direct-local" || rec.SourceURL == "" || rec.BundleID != "org.example.demo" || rec.TeamID != "ABCDE12345" || rec.DMGSHA256 != payloadHash {
			t.Fatalf("confirmation omitted source identity: %+v", rec)
		}
		return true
	}
	appDirectPinner = func(_ string, _ string, d Distribution, inputPath string) (Record, error) {
		if d.SourceKind != "direct-local" || d.DMGURL == "" || d.DMGSHA256 != payloadHash {
			t.Fatalf("pinner received unbound distribution: %+v", d)
		}
		return Record{Name: d.Name, BundleName: d.BundleName, SourceURL: d.DMGURL, SourceKind: d.SourceKind, Version: d.Version, BundleVersion: d.BundleVersion, BundleID: d.BundleID, BundleBuild: d.BundleBuild, TeamID: d.SignatureTeamID, SignatureSubject: "Developer ID Application: Demo (ABCDE12345)", MinimumOS: d.MinimumOS, Architectures: d.Architectures, DMGSHA256: d.DMGSHA256, DMGSize: d.DMGSize, BundleCDHash: strings.Repeat("a", 40), BundleDigest: strings.Repeat("b", 64), StorePath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-direct-dmg"}, nil
	}
	appDirectMaterializer = func(rec Record, _, dest string) error {
		return os.MkdirAll(filepath.Join(dest, rec.BundleName), 0700)
	}
	appDirectInstalledVerifier = func(rec Record) (string, error) { return rec.BundleCDHash, nil }
	if code := installDirectApp(input); code != 0 {
		t.Fatalf("direct install failed: %d", code)
	}
	state, err := readAppState(filepath.Join(home, ".local", "share", "nixmug", "apps", "apps.json"))
	if err != nil {
		t.Fatal(err)
	}
	rec := state.Apps["direct-org-example-demo"]
	if rec.SourceKind != "direct-local" || rec.DMGSHA256 != payloadHash || rec.BundleID != "org.example.demo" || rec.SourceURL == "" || rec.StorePath == "" {
		t.Fatalf("incomplete direct install record: %+v", rec)
	}
	if err := validateAppRecord(rec, filepath.Join(home, ".local", "share", "nixmug", "apps", "roots"), filepath.Join(home, "Applications", "NixMug")); err != nil {
		t.Fatalf("record is not restorable: %v", err)
	}
}

func TestDirectAppDistributionRejectsMismatchedLocalOrigin(t *testing.T) {
	d := Distribution{Name: "direct-demo", BundleName: "Demo.app", Version: "1.0", DMGURL: "file:///tmp/other.dmg", DMGSize: 10, DMGSHA256: strings.Repeat("a", 64), BundleID: "org.example.demo", BundleVersion: "1.0", BundleBuild: "1", Architectures: []string{"arm64"}, MinimumOS: "13.0", SignatureTeamID: "ABCDE12345", SourceKind: "direct-local"}
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	d.DMGURL = "file://host/tmp/other.dmg"
	if err := d.validate(); err == nil {
		t.Fatal("expected non-local file URL rejection")
	}
}

func TestEnsureAppPinnedPreservesMissingLocalInputRoot(t *testing.T) {
	roots := t.TempDir()
	storePath := "/nix/store/00000000000000000000000000000000-local-dmg"
	name := "direct-org-example-demo"
	hash := strings.Repeat("a", 64)
	root := filepath.Join(roots, name+"-"+hash)
	if err := os.Symlink(storePath, root); err != nil {
		t.Fatal(err)
	}
	rec := Record{Name: name, BundleName: "Demo.app", SourceURL: "file:///tmp/Demo.dmg", SourceKind: "direct-local", Version: "1.0", BundleVersion: "1.0", BundleID: "org.example.demo", BundleBuild: "1", TeamID: "ABCDE12345", MinimumOS: "13.0", Architectures: []string{"arm64"}, DMGSHA256: hash, DMGSize: 10, StorePath: storePath, InstalledPath: filepath.Join(t.TempDir(), "Demo.app")}
	if _, err := ensureAppPinned(t.TempDir(), roots, rec); err == nil {
		t.Fatal("expected missing Nix store input refusal")
	}
	if got, err := os.Readlink(root); err != nil || got != storePath {
		t.Fatalf("existing GC root was not preserved: %q, %v", got, err)
	}
}

func TestRollbackUnverifiedAppInstallRemovesOnlyMatchingRecordAndRoot(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "apps.json")
	roots := filepath.Join(dir, "roots")
	if err := os.MkdirAll(roots, 0700); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(dir, "Applications", "Demo.app")
	if err := os.MkdirAll(installed, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(installed, "user-marker")
	if err := os.WriteFile(marker, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("a", 64)
	rec := Record{Name: "direct-demo", BundleName: "Demo.app", SourceURL: "file:///tmp/Demo.dmg", SourceKind: "direct-local", Version: "1", BundleVersion: "1", BundleID: "org.example.demo", BundleBuild: "1", TeamID: "ABCDE12345", SignatureSubject: "Developer ID Application: Demo", MinimumOS: "13", Architectures: []string{"arm64"}, DMGSHA256: sha, DMGSize: 10, StorePath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-demo", InstalledPath: installed}
	other := Record{Name: "other", BundleName: "Other.app", SourceURL: "https://example.com/Other.dmg", Version: "2", BundleVersion: "2", BundleID: "org.example.other", BundleBuild: "2", TeamID: "ABCDE12345", MinimumOS: "13", Architectures: []string{"arm64"}, DMGSHA256: strings.Repeat("b", 64), DMGSize: 11, StorePath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-other", InstalledPath: filepath.Join(dir, "Applications", "Other.app")}
	state := appState{Version: 1, Apps: map[string]Record{rec.Name: rec, other.Name: other}}
	if err := writeAppState(statePath, state); err != nil {
		t.Fatal(err)
	}
	ownedRoot := filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)
	otherRoot := filepath.Join(roots, other.Name+"-"+other.DMGSHA256)
	if err := os.Symlink(rec.StorePath, ownedRoot); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other.StorePath, otherRoot); err != nil {
		t.Fatal(err)
	}
	downloads := filepath.Join(dir, "downloads")
	if err := os.MkdirAll(downloads, 0700); err != nil {
		t.Fatal(err)
	}
	otherCache := filepath.Join(downloads, other.DMGSHA256+".dmg")
	if err := os.WriteFile(otherCache, []byte("other cache marker"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := rollbackUnverifiedAppInstall(statePath, roots, rec, writeAppState); err != nil {
		t.Fatal(err)
	}
	got, err := readAppState(statePath)
	if err != nil || len(got.Apps) != 1 || got.Apps[other.Name].Name != other.Name || got.Apps[other.Name].StorePath != other.StorePath || got.Apps[other.Name].DMGSHA256 != other.DMGSHA256 {
		t.Fatalf("rollback changed unrelated records: %+v %v", got.Apps, err)
	}
	if _, err := os.Lstat(ownedRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("owned root was not withdrawn: %v", err)
	}
	if target, err := os.Readlink(otherRoot); err != nil || target != other.StorePath {
		t.Fatalf("unrelated root changed: %q %v", target, err)
	}
	if data, err := os.ReadFile(otherCache); err != nil || string(data) != "other cache marker" {
		t.Fatalf("unrelated download cache changed: %q %v", data, err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "keep" {
		t.Fatalf("published bundle marker was not preserved: %q %v", got, err)
	}
}

func TestRollbackUnverifiedAppInstallPreservesChangedRecordMarker(t *testing.T) {
	dir := t.TempDir()
	statePath, roots := filepath.Join(dir, "apps.json"), filepath.Join(dir, "roots")
	if err := os.MkdirAll(roots, 0700); err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("c", 64)
	rec := Record{Name: "direct-demo", BundleName: "Demo.app", SourceURL: "file:///tmp/Demo.dmg", SourceKind: "direct-local", Version: "1", BundleVersion: "1", BundleID: "org.example.demo", BundleBuild: "1", TeamID: "ABCDE12345", MinimumOS: "13", Architectures: []string{"arm64"}, DMGSHA256: sha, DMGSize: 10, StorePath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-demo", InstalledPath: filepath.Join(dir, "Demo.app")}
	changed := rec
	changed.extraFields = map[string]json.RawMessage{"user_marker": json.RawMessage(`"preserve"`)}
	if err := writeAppState(statePath, appState{Version: 1, Apps: map[string]Record{rec.Name: changed}}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)
	if err := os.Symlink(rec.StorePath, root); err != nil {
		t.Fatal(err)
	}
	if err := rollbackUnverifiedAppInstall(statePath, roots, rec, writeAppState); err == nil {
		t.Fatal("changed record marker should stop automatic rollback")
	}
	state, err := readAppState(statePath)
	if err != nil || state.Apps[rec.Name].extraFields["user_marker"] == nil {
		t.Fatalf("changed record marker was not preserved: %+v %v", state.Apps, err)
	}
	if target, err := os.Readlink(root); err != nil || target != rec.StorePath {
		t.Fatalf("root was not preserved with changed record: %q %v", target, err)
	}
}

func TestRollbackUnverifiedAppInstallWriterFailureKeepsRootAndRecord(t *testing.T) {
	dir := t.TempDir()
	statePath, roots := filepath.Join(dir, "apps.json"), filepath.Join(dir, "roots")
	if err := os.MkdirAll(roots, 0700); err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("d", 64)
	rec := Record{Name: "direct-demo", BundleName: "Demo.app", SourceURL: "file:///tmp/Demo.dmg", SourceKind: "direct-local", Version: "1", BundleVersion: "1", BundleID: "org.example.demo", BundleBuild: "1", TeamID: "ABCDE12345", MinimumOS: "13", Architectures: []string{"arm64"}, DMGSHA256: sha, DMGSize: 10, StorePath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-demo", InstalledPath: filepath.Join(dir, "Demo.app")}
	if err := writeAppState(statePath, appState{Version: 1, Apps: map[string]Record{rec.Name: rec}}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)
	if err := os.Symlink(rec.StorePath, root); err != nil {
		t.Fatal(err)
	}
	writer := func(string, appState) error { return errors.New("injected state write failure") }
	if err := rollbackUnverifiedAppInstall(statePath, roots, rec, writer); err == nil {
		t.Fatal("expected rollback write failure")
	}
	state, err := readAppState(statePath)
	if err != nil || state.Apps[rec.Name].StorePath != rec.StorePath {
		t.Fatalf("record was lost after rollback write failure: %+v %v", state.Apps, err)
	}
	if target, err := os.Readlink(root); err != nil || target != rec.StorePath {
		t.Fatalf("root was removed after rollback write failure: %q %v", target, err)
	}
}

func TestInstallDirectAppPostPublishFailureWithdrawsRecordAndPreservesReplacedBundle(t *testing.T) {
	oldHome := os.Getenv("HOME")
	home := t.TempDir()
	if err := os.Setenv("HOME", home); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Setenv("HOME", oldHome) })
	oldOS, oldArch, oldRunning := appOS, appArch, appRunningCode
	oldValidator, oldInspector, oldConfirmer := appSourceURLValidator, appDirectInspector, appDirectConfirmer
	oldPinner, oldWriter := appDirectPinner, appDirectStateWriter
	oldMaterializer, oldVerifier := appDirectMaterializer, appDirectInstalledVerifier
	t.Cleanup(func() {
		appOS, appArch, appRunningCode = oldOS, oldArch, oldRunning
		appSourceURLValidator, appDirectInspector, appDirectConfirmer = oldValidator, oldInspector, oldConfirmer
		appDirectPinner, appDirectStateWriter = oldPinner, oldWriter
		appDirectMaterializer, appDirectInstalledVerifier = oldMaterializer, oldVerifier
	})
	appOS, appArch = "darwin", "arm64"
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{}, nil }
	appSourceURLValidator = validateAppSourceURL
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		t.Fatal(err)
	}
	if err := userdir.EnsureChain(home, dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(roots, 0700); err != nil {
		t.Fatal(err)
	}
	other := Record{Name: "other", BundleName: "Other.app", SourceURL: "https://vendor.example/Other.dmg", Version: "2", BundleVersion: "2", BundleID: "org.example.other", BundleBuild: "2", TeamID: "ABCDE12345", MinimumOS: "13.0", Architectures: []string{"arm64"}, DMGSHA256: strings.Repeat("b", 64), DMGSize: 11, StorePath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-other", InstalledPath: filepath.Join(dest, "Other.app")}
	statePath := filepath.Join(dir, "apps.json")
	if err := writeAppState(statePath, appState{Version: 1, Apps: map[string]Record{other.Name: other}}); err != nil {
		t.Fatal(err)
	}
	otherRoot := filepath.Join(roots, other.Name+"-"+other.DMGSHA256)
	if err := os.Symlink(other.StorePath, otherRoot); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(t.TempDir(), "Demo.dmg")
	if err := os.WriteFile(input, []byte("fake DMG"), 0600); err != nil {
		t.Fatal(err)
	}
	appDirectInspector = func(_ string, _ cask.Candidate, hash string, size int64, _ string) (Record, error) {
		return Record{Name: "direct-org-example-demo", BundleName: "Demo.app", Version: "1", BundleVersion: "1", BundleID: "org.example.demo", BundleBuild: "1", TeamID: "ABCDE12345", SignatureSubject: "Developer ID Application: Demo", MinimumOS: "13", Architectures: []string{"arm64"}, BundleCDHash: strings.Repeat("a", 40), BundleDigest: strings.Repeat("c", 64), DMGSHA256: hash, DMGSize: size}, nil
	}
	appDirectConfirmer = func(Record) bool { return true }
	appDirectPinner = func(_ string, roots string, d Distribution, _ string) (Record, error) {
		store := "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-direct"
		root := filepath.Join(roots, d.Name+"-"+d.DMGSHA256)
		if err := os.Symlink(store, root); err != nil {
			return Record{}, err
		}
		return Record{Name: d.Name, BundleName: d.BundleName, SourceURL: d.DMGURL, SourceKind: d.SourceKind, Version: d.Version, BundleVersion: d.BundleVersion, BundleID: d.BundleID, BundleBuild: d.BundleBuild, TeamID: d.SignatureTeamID, SignatureSubject: "Developer ID Application: Demo", MinimumOS: d.MinimumOS, Architectures: d.Architectures, DMGSHA256: d.DMGSHA256, DMGSize: d.DMGSize, StorePath: store, BundleCDHash: strings.Repeat("a", 40), BundleDigest: strings.Repeat("c", 64)}, nil
	}
	appDirectMaterializer = func(rec Record, _, dest string) error {
		path := filepath.Join(dest, rec.BundleName)
		if err := os.MkdirAll(path, 0700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(path, "old-content"), []byte("initial published app"), 0600)
	}
	appDirectInstalledVerifier = func(rec Record) (string, error) {
		if err := os.RemoveAll(rec.InstalledPath); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(rec.InstalledPath, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(rec.InstalledPath, "user-marker"), []byte("keep substituted app"), 0600); err != nil {
			t.Fatal(err)
		}
		return "", errors.New("injected post-publish verification failure")
	}
	if code := installDirectApp(input); code == 0 {
		t.Fatal("post-publish verification failure unexpectedly succeeded")
	}
	state, err := readAppState(statePath)
	if err != nil || len(state.Apps) != 1 || state.Apps[other.Name].Name != other.Name || state.Apps[other.Name].StorePath != other.StorePath || state.Apps[other.Name].DMGSHA256 != other.DMGSHA256 {
		t.Fatalf("rollback changed unrelated records: %+v %v", state.Apps, err)
	}
	failedRoot := filepath.Join(roots, "direct-org-example-demo-"+func() string { value, _, _ := hashFileSHA256SHA512(input); return value }())
	if _, err := os.Lstat(failedRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unverified input root was not withdrawn: %v", err)
	}
	if target, err := os.Readlink(otherRoot); err != nil || target != other.StorePath {
		t.Fatalf("unrelated root changed: %q %v", target, err)
	}
	marker, err := os.ReadFile(filepath.Join(dest, "Demo.app", "user-marker"))
	if err != nil || string(marker) != "keep substituted app" {
		t.Fatalf("published replacement was not preserved: %q %v", marker, err)
	}
}

func TestParseCodeSignatureSubject(t *testing.T) {
	output := "Identifier=org.example.demo\nTeamIdentifier=ABCDE12345\nAuthority=Developer ID Application: Example (ABCDE12345)\nAuthority=Developer ID Certification Authority\n"
	if got := parseCodeSignatureSubject(output); got != "Developer ID Application: Example (ABCDE12345)" {
		t.Fatalf("signature subject = %q", got)
	}
}

func TestRecoveryZIPChecksHashBeforeInspectionAndKeepsExtension(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	payload := []byte("test zip bytes")
	src := filepath.Join(home, "bundle.zip")
	if err := os.WriteFile(src, payload, 0600); err != nil {
		t.Fatal(err)
	}
	old := appDirectInspector
	t.Cleanup(func() { appDirectInspector = old })
	appDirectInspector = func(string, cask.Candidate, string, int64, string) (Record, error) {
		t.Fatal("inspected unexpected archive bytes")
		return Record{}, nil
	}
	if err := RestoreArchive(src, "example", strings.Repeat("0", 64), nil); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("changed archive: %v", err)
	}
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])
	if err := cacheVerifiedCandidate(home, src, hash); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(home, "downloads", hash+".zip"))
	if err != nil || string(b) != string(payload) {
		t.Fatalf("ZIP recovery cache: %v", err)
	}
}
