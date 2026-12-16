package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type appDirectRoundTripper func(*http.Request) (*http.Response, error)

func (f appDirectRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestLocalDMGQuarantineOriginEncodesUnicodeAndSpaces(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ローカル DMG #1.dmg")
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
	source := filepath.Join(dir, "入力 DMG.dmg")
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
	appDirectInspector = func(path string, candidate caskCandidate, gotHash string, size int64) (appRecord, error) {
		if candidate.URL != urlText || gotHash != hex.EncodeToString(hash[:]) || size != int64(len(payload)) {
			t.Fatalf("inspector input = URL %q hash %q size %d", candidate.URL, gotHash, size)
		}
		return appRecord{Name: "direct-org-example-demo", BundleName: "Example.app", Version: "1.0", BundleVersion: "1.0", BundleID: "org.example.demo", BundleBuild: "10", TeamID: "ABCDE12345", SignatureSubject: "Developer ID Application: Example (ABCDE12345)", MinimumOS: "13.0", Architectures: []string{"arm64"}, BundleCDHash: strings.Repeat("a", 40), BundleDigest: strings.Repeat("b", 64), DMGSHA256: gotHash, DMGSize: size}, nil
	}
	rec, stage, cleanup, err := prepareDirectAppSource(urlText)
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
	if _, _, _, err := prepareDirectAppSource("https://downloads.example.com/Example.dmg?token=secret"); err == nil {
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
	appRunningCode = func(string) (runningCode, error) { return runningCode{}, nil }
	appSourceURLValidator = validateAppSourceURL
	appDirectInspector = func(_ string, _ caskCandidate, hash string, size int64) (appRecord, error) {
		return appRecord{Name: "direct-org-example-demo", BundleName: "Demo.app", Version: "1.0", BundleVersion: "1.0", BundleID: "org.example.demo", BundleBuild: "10", TeamID: "ABCDE12345", SignatureSubject: "Developer ID Application: Demo (ABCDE12345)", MinimumOS: "13.0", Architectures: []string{"arm64"}, BundleCDHash: strings.Repeat("a", 40), BundleDigest: strings.Repeat("b", 64), DMGSHA256: hash, DMGSize: size}, nil
	}
	appDirectConfirmer = func(appRecord) bool { return false }
	appDirectPinner = func(string, string, appDistribution, string) (appRecord, error) {
		t.Fatal("must not pin before consent")
		return appRecord{}, nil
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
	appRunningCode = func(string) (runningCode, error) { return runningCode{}, nil }
	appSourceURLValidator = validateAppSourceURL
	appDirectInspector = func(_ string, _ caskCandidate, hash string, size int64) (appRecord, error) {
		return appRecord{Name: "direct-org-example-demo", BundleName: "Demo.app", Version: "1.0", BundleVersion: "1.0", BundleID: "org.example.demo", BundleBuild: "10", TeamID: "ABCDE12345", SignatureSubject: "Developer ID Application: Demo (ABCDE12345)", MinimumOS: "13.0", Architectures: []string{"arm64"}, BundleCDHash: strings.Repeat("a", 40), BundleDigest: strings.Repeat("b", 64), DMGSHA256: hash, DMGSize: size}, nil
	}
	appDirectConfirmer = func(appRecord) bool { return true }
	appDirectPinner = func(string, string, appDistribution, string) (appRecord, error) {
		return appRecord{}, errors.New("injected Nix failure")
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
	appRunningCode = func(string) (runningCode, error) { return runningCode{}, nil }
	appSourceURLValidator = validateAppSourceURL
	input := filepath.Join(t.TempDir(), "Example 日本語.dmg")
	if err := os.WriteFile(input, []byte("fake signed dmg"), 0600); err != nil {
		t.Fatal(err)
	}
	payloadHash, _, _ := hashFileSHA256SHA512(input)
	appDirectInspector = func(path string, candidate caskCandidate, hash string, size int64) (appRecord, error) {
		if candidate.URL == "" || hash != payloadHash || size <= 0 {
			t.Fatalf("unexpected verifier inputs: candidate=%+v hash=%q size=%d", candidate, hash, size)
		}
		return appRecord{Name: "direct-org-example-demo", BundleName: "Example.app", Version: "1.0", BundleVersion: "1.0", BundleID: "org.example.demo", BundleBuild: "17", TeamID: "ABCDE12345", SignatureSubject: "Developer ID Application: Demo (ABCDE12345)", MinimumOS: "13.0", Architectures: []string{"arm64"}, BundleCDHash: strings.Repeat("a", 40), BundleDigest: strings.Repeat("b", 64), DMGSHA256: hash, DMGSize: size}, nil
	}
	appDirectConfirmer = func(rec appRecord) bool {
		if rec.SourceKind != "direct-local" || rec.SourceURL == "" || rec.BundleID != "org.example.demo" || rec.TeamID != "ABCDE12345" || rec.DMGSHA256 != payloadHash {
			t.Fatalf("confirmation omitted source identity: %+v", rec)
		}
		return true
	}
	appDirectPinner = func(_ string, _ string, d appDistribution, inputPath string) (appRecord, error) {
		if d.SourceKind != "direct-local" || d.DMGURL == "" || d.DMGSHA256 != payloadHash {
			t.Fatalf("pinner received unbound distribution: %+v", d)
		}
		return appRecord{Name: d.Name, BundleName: d.BundleName, SourceURL: d.DMGURL, SourceKind: d.SourceKind, Version: d.Version, BundleVersion: d.BundleVersion, BundleID: d.BundleID, BundleBuild: d.BundleBuild, TeamID: d.SignatureTeamID, SignatureSubject: "Developer ID Application: Demo (ABCDE12345)", MinimumOS: d.MinimumOS, Architectures: d.Architectures, DMGSHA256: d.DMGSHA256, DMGSize: d.DMGSize, BundleCDHash: strings.Repeat("a", 40), BundleDigest: strings.Repeat("b", 64), StorePath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-direct-dmg"}, nil
	}
	appDirectMaterializer = func(rec appRecord, _, dest string) error {
		return os.MkdirAll(filepath.Join(dest, rec.BundleName), 0700)
	}
	appDirectInstalledVerifier = func(rec appRecord) (string, error) { return rec.BundleCDHash, nil }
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
	d := appDistribution{Name: "direct-demo", BundleName: "Demo.app", Version: "1.0", DMGURL: "file:///tmp/other.dmg", DMGSize: 10, DMGSHA256: strings.Repeat("a", 64), BundleID: "org.example.demo", BundleVersion: "1.0", BundleBuild: "1", Architectures: []string{"arm64"}, MinimumOS: "13.0", SignatureTeamID: "ABCDE12345", SourceKind: "direct-local"}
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
	rec := appRecord{Name: name, BundleName: "Demo.app", SourceURL: "file:///tmp/Demo.dmg", SourceKind: "direct-local", Version: "1.0", BundleVersion: "1.0", BundleID: "org.example.demo", BundleBuild: "1", TeamID: "ABCDE12345", MinimumOS: "13.0", Architectures: []string{"arm64"}, DMGSHA256: hash, DMGSize: 10, StorePath: storePath, InstalledPath: filepath.Join(t.TempDir(), "Demo.app")}
	if _, err := ensureAppPinned(t.TempDir(), roots, rec); err == nil {
		t.Fatal("expected missing Nix store input refusal")
	}
	if got, err := os.Readlink(root); err != nil || got != storePath {
		t.Fatalf("existing GC root was not preserved: %q, %v", got, err)
	}
}

func TestParseCodeSignatureSubject(t *testing.T) {
	output := "Identifier=org.example.demo\nTeamIdentifier=ABCDE12345\nAuthority=Developer ID Application: Example (ABCDE12345)\nAuthority=Developer ID Certification Authority\n"
	if got := parseCodeSignatureSubject(output); got != "Developer ID Application: Example (ABCDE12345)" {
		t.Fatalf("signature subject = %q", got)
	}
}
