package macapp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/cask"
	"nixmug/internal/macos"
	"nixmug/internal/userdir"
)

type caskInstallFixture struct {
	home, dir, roots, dest, statePath string
	appTemplate                       string
	payload                           []byte
	candidate                         cask.Candidate
	indexRaw                          json.RawMessage
	inspected                         Record
}

func setupCaskInstallFixture(t *testing.T) caskInstallFixture {
	t.Helper()
	home := t.TempDir()
	oldHome := os.Getenv("HOME")
	if err := os.Setenv("HOME", home); err != nil {
		t.Fatal(err)
	}
	oldOS, oldArch := appOS, appArch
	oldRun, oldIndex, oldVersion := appRunningCode, appCaskIndexFetcher, appCaskSystemVersion
	oldParser, oldDownloader, oldInspector, oldConfirm := appCaskParser, appCaskDownloader, appCaskInspector, appCaskConfirmer
	oldPinner, oldTool, oldQ, oldPostVerifier := appCaskPinner, appToolRunner, appQuarantine, appCaskPostInstallVerifier
	oldManagedAudit, oldPublisher, oldURLValidator := appManagedAppAuditor, appAppPublisher, appSourceURLValidator
	appOS, appArch = "darwin", "arm64"
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{}, nil }
	appCaskSystemVersion = func() (string, error) { return "14.1.0", nil }
	appManagedAppAuditor = func() {}
	appSourceURLValidator = func(string) error { return nil }
	appAppPublisher = func(source, target string) error {
		if _, err := os.Lstat(target); err == nil {
			return errors.New("target exists")
		} else if !os.IsNotExist(err) {
			return err
		}
		return os.Rename(source, target)
	}
	payload := []byte("fake signed cask dmg")
	hash := sha256.Sum256(payload)
	shaText := hex.EncodeToString(hash[:])
	candidate := cask.Candidate{Token: "demo", URL: "https://vendor.example/Demo.dmg", Version: "1.2.3", SHA256: shaText, BundleName: "Demo.app"}
	indexRaw := json.RawMessage(`{"token":"demo","name":["Demo"],"url":"https://vendor.example/Demo.dmg","version":"1.2.3","sha256":"` + shaText + `","artifacts":[{"app":["Demo.app"],"target":"/Applications/Demo.app"}],"depends_on":{"macos":{">=":["13"]}},"supported_platforms":["arm64_sonoma"]}`)
	appCaskIndexFetcher = func() (map[string]json.RawMessage, error) { return map[string]json.RawMessage{"demo": indexRaw}, nil }
	appCaskParser = cask.Parse
	appCaskDownloader = func(got cask.Candidate) (string, int64, error) {
		if got.SHA256 != candidate.SHA256 {
			return "", 0, errors.New("unexpected candidate")
		}
		f, err := os.CreateTemp("", "nixmug-cask-test-*.dmg")
		if err != nil {
			return "", 0, err
		}
		if _, err := f.Write(payload); err != nil {
			f.Close()
			return "", 0, err
		}
		if err := f.Close(); err != nil {
			return "", 0, err
		}
		return f.Name(), int64(len(payload)), nil
	}
	appTemplate := filepath.Join(t.TempDir(), "Demo.app")
	if err := os.MkdirAll(filepath.Join(appTemplate, "Contents", "MacOS"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appTemplate, "Contents", "MacOS", "demo"), []byte("binary"), 0700); err != nil {
		t.Fatal(err)
	}
	contents, err := appBundleDigest(appTemplate)
	if err != nil {
		t.Fatal(err)
	}
	inspected := Record{Name: "demo", BundleName: "Demo.app", SourceURL: candidate.URL, Version: candidate.Version, BundleVersion: "1.2.3", BundleID: "org.example.demo", BundleBuild: "17", TeamID: "ABCDE12345", MinimumOS: "13.0", Architectures: []string{"arm64"}, DMGSHA256: shaText, DMGSize: int64(len(payload)), BundleCDHash: strings.Repeat("a", 40), BundleDigest: contents}
	appCaskInspector = func(path string, got cask.Candidate, gotHash string, size int64) (Record, error) {
		if got.Token != candidate.Token || got.BundleName != candidate.BundleName || gotHash != shaText || size != int64(len(payload)) {
			return Record{}, errors.New("candidate mismatch")
		}
		return inspected, nil
	}
	appCaskConfirmer = func(cask.Candidate, Record) bool { return true }
	appCaskPinner = pinVerifiedAppDMG
	appQuarantine = func(string, string) error { return nil }
	appToolRunner = func(name string, args ...string) (string, error) {
		switch name {
		case "nix-store":
			store := "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-demo-dmg"
			if len(args) >= 3 && args[0] == "--add-fixed" {
				return store + "\n", nil
			}
			if len(args) >= 5 && args[0] == "--add-root" {
				if err := os.MkdirAll(filepath.Dir(args[1]), 0700); err != nil {
					return "", err
				}
				return "", os.Symlink(store, args[1])
			}
			return "", errors.New("unexpected nix-store arguments")
		case "hdiutil":
			if args[0] == "attach" {
				mount := args[5]
				return "", copyTree(appTemplate, filepath.Join(mount, "Demo.app"))
			}
			return "", nil
		case "plutil":
			return `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.demo","CFBundleShortVersionString":"1.2.3","CFBundleVersion":"17","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"demo"}`, nil
		case "lipo":
			return "arm64", nil
		case "codesign":
			if len(args) > 0 && args[0] == "-dv" {
				return "Identifier=org.example.demo\nTeamIdentifier=ABCDE12345\nSignature=Developer ID Application: Demo\nCDHash=" + strings.Repeat("a", 40) + "\n", nil
			}
			return "", nil
		case "ditto":
			return "", copyTree(args[0], args[1])
		default:
			return "", errors.New("unexpected command: " + name)
		}
	}
	t.Cleanup(func() {
		_ = os.Setenv("HOME", oldHome)
		appOS, appArch = oldOS, oldArch
		appRunningCode, appCaskIndexFetcher, appCaskSystemVersion = oldRun, oldIndex, oldVersion
		appCaskParser, appCaskDownloader, appCaskInspector, appCaskConfirmer = oldParser, oldDownloader, oldInspector, oldConfirm
		appCaskPinner, appToolRunner, appQuarantine, appCaskPostInstallVerifier = oldPinner, oldTool, oldQ, oldPostVerifier
		appManagedAppAuditor, appAppPublisher, appSourceURLValidator = oldManagedAudit, oldPublisher, oldURLValidator
	})
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		t.Fatal(err)
	}
	return caskInstallFixture{home: home, dir: dir, roots: roots, dest: dest, statePath: filepath.Join(dir, "apps.json"), appTemplate: appTemplate, payload: payload, candidate: candidate, indexRaw: indexRaw, inspected: inspected}
}

func TestArchivedAppRefusesAnotherInstallBeforeDownloadOrConfirmation(t *testing.T) {
	f := setupCaskInstallFixture(t)
	rec := f.inspected
	rec.InstalledPath = filepath.Join(f.dest, rec.BundleName)
	if err := os.MkdirAll(f.dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeAppState(f.statePath, appState{Version: 1, Apps: map[string]Record{}, Archived: map[string]Record{rec.Name: rec}}); err != nil {
		t.Fatal(err)
	}
	appCaskIndexFetcher = func() (map[string]json.RawMessage, error) {
		t.Fatal("looked up a known archived name")
		return nil, nil
	}
	oldPrepare := appImportSourcePreparer
	t.Cleanup(func() { appImportSourcePreparer = oldPrepare })
	appImportSourcePreparer = func(string, string) (preparedImportSource, error) {
		t.Fatal("tried to fetch an archived app")
		return preparedImportSource{}, nil
	}
	if installCaskApp(rec.Name) == 0 || importApp(f.appTemplate, "cask:"+rec.Name) == 0 {
		t.Fatal("accepted an archived name")
	}
	// Direct downloads may reveal a conflicting ID only after inspection.
	rec.Name, rec.BundleName = "other", "Other.app"
	if installPreparedApp(rec, "", func(Record) bool {
		t.Fatal("asked for confirmation despite a duplicate bundle ID")
		return false
	}) == 0 {
		t.Fatal("accepted an archived bundle ID")
	}
}

func TestInstallCaskAppPinsAndRecordsOnlyAfterYes(t *testing.T) {
	f := setupCaskInstallFixture(t)
	if code := installCaskApp("demo"); code != 0 {
		t.Fatalf("install exit=%d", code)
	}
	state, err := readAppState(f.statePath)
	if err != nil {
		t.Fatal(err)
	}
	rec := state.Apps["demo"]
	if rec.SourceKind != "homebrew-cask" || rec.SourceCatalog != "homebrew/cask" || rec.SourceToken != "demo" || !sha256Hex.MatchString(rec.SourceMetadataSHA256) {
		t.Fatalf("source metadata not recorded: %+v", rec)
	}
	if rec.DMGSHA256 != f.candidate.SHA256 || rec.DMGSize != int64(len(f.payload)) || rec.TeamID != f.inspected.TeamID || rec.BundleDigest != f.inspected.BundleDigest {
		t.Fatalf("verified app metadata not recorded: %+v", rec)
	}
	if info, err := os.Stat(rec.InstalledPath); err != nil || !info.IsDir() {
		t.Fatalf("app not published: %v", err)
	}
	root := filepath.Join(f.roots, rec.Name+"-"+rec.DMGSHA256)
	if target, err := os.Readlink(root); err != nil || target != rec.StorePath {
		t.Fatalf("fixed input root missing: %q %v", target, err)
	}
}

func TestInstallCaskAppDeclineLeavesNoRecordRootOrPublishedApp(t *testing.T) {
	f := setupCaskInstallFixture(t)
	appCaskConfirmer = func(cask.Candidate, Record) bool { return false }
	if code := installCaskApp("demo"); code == 0 {
		t.Fatal("declined Cask install unexpectedly succeeded")
	}
	state, err := readAppState(f.statePath)
	if err != nil || len(state.Apps) != 0 {
		t.Fatalf("decline changed app records: %+v %v", state.Apps, err)
	}
	if _, err := os.Lstat(f.roots); !os.IsNotExist(err) {
		t.Fatalf("decline left Nix roots: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.dest, "Demo.app")); !os.IsNotExist(err) {
		t.Fatalf("decline published app: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(f.dir, "downloads"))
	if err == nil && len(entries) != 0 {
		t.Fatalf("decline left persistent download: %v", entries)
	}
}

func TestInstallCaskAppRejectsHashMismatchBeforeMounting(t *testing.T) {
	f := setupCaskInstallFixture(t)
	appCaskDownloader = func(cask.Candidate) (string, int64, error) {
		path := filepath.Join(t.TempDir(), "tampered.dmg")
		if err := os.WriteFile(path, []byte("tampered"), 0600); err != nil {
			return "", 0, err
		}
		return path, int64(len("tampered")), nil
	}
	inspected := false
	appCaskInspector = func(string, cask.Candidate, string, int64) (Record, error) {
		inspected = true
		return Record{}, nil
	}
	if code := installCaskApp("demo"); code == 0 {
		t.Fatal("tampered DMG was accepted")
	}
	if inspected {
		t.Fatal("DMG was mounted before complete SHA-256 check")
	}
	state, err := readAppState(f.statePath)
	if err != nil || len(state.Apps) != 0 {
		t.Fatalf("hash mismatch changed records: %+v %v", state.Apps, err)
	}
	if _, err := os.Lstat(f.roots); !os.IsNotExist(err) {
		t.Fatalf("hash mismatch left Nix roots: %v", err)
	}
}

func TestInstallCaskAppPinFailureLeavesNoManagedState(t *testing.T) {
	f := setupCaskInstallFixture(t)
	appCaskPinner = func(string, string, Distribution, string) (Record, error) {
		return Record{}, errors.New("injected Nix failure")
	}
	if code := installCaskApp("demo"); code == 0 {
		t.Fatal("failed Nix pin unexpectedly succeeded")
	}
	state, err := readAppState(f.statePath)
	if err != nil || len(state.Apps) != 0 {
		t.Fatalf("pin failure changed app records: %+v %v", state.Apps, err)
	}
	if _, err := os.Lstat(f.roots); !os.IsNotExist(err) {
		t.Fatalf("pin failure left GC roots: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.dest, "Demo.app")); !os.IsNotExist(err) {
		t.Fatalf("pin failure published app: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(f.dir, "downloads"))
	if err == nil && len(entries) != 0 {
		t.Fatalf("pin failure left persistent download: %v", entries)
	}
}

func TestInstallCaskAppPostPublishVerificationFailurePreservesSwapAndOtherApp(t *testing.T) {
	f := setupCaskInstallFixture(t)
	if err := userdir.EnsureChain(f.home, f.dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.roots, 0700); err != nil {
		t.Fatal(err)
	}
	other := Record{Name: "other", BundleName: "Other.app", SourceURL: "https://vendor.example/Other.dmg", Version: "2", BundleVersion: "2", BundleID: "org.example.other", BundleBuild: "2", TeamID: "ABCDE12345", MinimumOS: "13.0", Architectures: []string{"arm64"}, DMGSHA256: strings.Repeat("b", 64), DMGSize: 11, StorePath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-other", InstalledPath: filepath.Join(f.dest, "Other.app")}
	if err := writeAppState(f.statePath, appState{Version: 1, Apps: map[string]Record{other.Name: other}}); err != nil {
		t.Fatal(err)
	}
	otherRoot := filepath.Join(f.roots, other.Name+"-"+other.DMGSHA256)
	if err := os.Symlink(other.StorePath, otherRoot); err != nil {
		t.Fatal(err)
	}
	downloads := filepath.Join(f.dir, "downloads")
	if err := os.MkdirAll(downloads, 0700); err != nil {
		t.Fatal(err)
	}
	otherCache := filepath.Join(downloads, other.DMGSHA256+".dmg")
	if err := os.WriteFile(otherCache, []byte("other cache marker"), 0600); err != nil {
		t.Fatal(err)
	}
	appCaskPostInstallVerifier = func(rec Record) (string, error) {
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
	if code := installCaskApp("demo"); code == 0 {
		t.Fatal("post-publish verification failure unexpectedly succeeded")
	}
	state, err := readAppState(f.statePath)
	if err != nil || len(state.Apps) != 1 || state.Apps[other.Name].Name != other.Name || state.Apps[other.Name].StorePath != other.StorePath || state.Apps[other.Name].DMGSHA256 != other.DMGSHA256 {
		t.Fatalf("rollback changed unrelated app records: %+v %v", state.Apps, err)
	}
	demoRoot := filepath.Join(f.roots, "demo-"+f.candidate.SHA256)
	if _, err := os.Lstat(demoRoot); !os.IsNotExist(err) {
		t.Fatalf("unverified app root was not withdrawn: %v", err)
	}
	if target, err := os.Readlink(otherRoot); err != nil || target != other.StorePath {
		t.Fatalf("unrelated app root changed: %q %v", target, err)
	}
	if data, err := os.ReadFile(otherCache); err != nil || string(data) != "other cache marker" {
		t.Fatalf("unrelated cache changed: %q %v", data, err)
	}
	marker, err := os.ReadFile(filepath.Join(f.dest, "Demo.app", "user-marker"))
	if err != nil || string(marker) != "keep substituted app" {
		t.Fatalf("post-publish replacement was not preserved: %q %v", marker, err)
	}
}

func TestAppNamesAcceptCaskTokensWithoutPaths(t *testing.T) {
	for _, name := range []string{"discord", "rectangle", "firefox@beta", "foo+bar"} {
		if !validAppName(name) {
			t.Errorf("valid Cask token rejected: %q", name)
		}
	}
	for _, name := range []string{"../discord", "foo/bar", "@beta", "foo?bar"} {
		if validAppName(name) {
			t.Errorf("unsafe app name accepted: %q", name)
		}
	}
}
