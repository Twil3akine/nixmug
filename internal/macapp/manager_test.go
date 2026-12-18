package macapp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nixmug/internal/macos"
)

func TestVerifyAppBundleMatchesExactIdentity(t *testing.T) {
	oldRunner, oldArch := appToolRunner, appArch
	defer func() { appToolRunner, appArch = oldRunner, oldArch }()
	appArch = "arm64"
	identity := "Identifier=org.example.demo\nTeamIdentifier=ABCDE12345\nSignature=Developer ID Application\n"
	archOutput := "arm64"
	plist := `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.demo","CFBundleShortVersionString":"1.2.3","CFBundleVersion":"17","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"demo"}`
	var requirementArgs []string
	appToolRunner = func(name string, args ...string) (string, error) {
		switch name {
		case "plutil":
			return plist, nil
		case "lipo":
			return archOutput, nil
		case "codesign":
			if len(args) > 0 && args[0] == "-dv" {
				return identity, nil
			}
			for _, arg := range args {
				if strings.HasPrefix(arg, "-R=") {
					requirementArgs = append([]string(nil), args...)
				}
			}
			return "", nil
		default:
			return "", errors.New("unexpected command")
		}
	}
	rec := Record{BundleID: "org.example.demo", Version: "1.2.3", BundleVersion: "1.2.3", BundleBuild: "17", MinimumOS: "13.0", TeamID: "ABCDE12345", Architectures: []string{"arm64"}}
	if err := verifyAppBundle("/tmp/demo.app", rec); err != nil {
		t.Fatal(err)
	}
	req := strings.Join(requirementArgs, " ")
	if len(requirementArgs) != 4 || strings.Contains(req, "--deep") || !strings.Contains(req, `anchor apple generic`) || !strings.Contains(req, `identifier "org.example.demo"`) || !strings.Contains(req, `certificate leaf[subject.OU] = "ABCDE12345"`) || !strings.Contains(req, "1.2.840.113635.100.6.1.13") {
		t.Fatalf("Developer ID requirement not correctly scoped: %q", requirementArgs)
	}
	for _, bad := range []string{
		"Identifier=org.example.demo.evil\nTeamIdentifier=ABCDE12345\nSignature=Developer ID Application\n",
		"Identifier=org.example.demo\nTeamIdentifier=ABCDE12345EVIL\nSignature=Developer ID Application\n",
		"Identifier=org.example.demo\nIdentifier=org.example.demo\nTeamIdentifier=ABCDE12345\nSignature=Developer ID Application\n",
		"Identifier=org.example.demo\nTeamIdentifier=ABCDE12345\nTeamIdentifier=ABCDE12345\nSignature=Developer ID Application\n",
	} {
		identity = bad
		if err := verifyAppBundle("/tmp/demo.app", rec); err == nil {
			t.Fatalf("accepted ambiguous/partial signature identity: %q", bad)
		}
	}
	identity = "Identifier=org.example.demo\nTeamIdentifier=not set\nSignature=adhoc\n"
	rec.TeamID = ""
	rec.AdHoc = true
	if err := verifyAppBundle("/tmp/demo.app", rec); err != nil {
		t.Fatalf("valid ad-hoc signature rejected: %v", err)
	}
	identity = "Identifier=org.example.demo\nTeamIdentifier=not setEVIL\nSignature=adhoc\n"
	if err := verifyAppBundle("/tmp/demo.app", rec); err == nil {
		t.Fatal("accepted partial ad-hoc TeamIdentifier match")
	}
	identity = "Identifier=org.example.demo\nTeamIdentifier=not set\nSignature=adhoc\n"
	archOutput = "arm64 arm64"
	if err := verifyAppBundle("/tmp/demo.app", rec); err == nil {
		t.Fatal("accepted duplicate architecture display")
	}
	archOutput = "arm64"
	rec.BundleBuild = "18"
	if err := verifyAppBundle("/tmp/demo.app", rec); err == nil {
		t.Fatal("expected bundle build mismatch")
	}
	key := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	rec.BundleBuild = "17"
	rec.SparklePublicKey = key
	allowUnsignedFeed := false
	rec.SparkleRequireSignedFeed = &allowUnsignedFeed
	plist = `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.demo","CFBundleShortVersionString":"1.2.3","CFBundleVersion":"17","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"demo","SUPublicEDKey":"` + key + `","SURequireSignedFeed":false}`
	if err := verifyAppBundle("/tmp/demo.app", rec); err != nil {
		t.Fatalf("matching optional Sparkle feed policy rejected: %v", err)
	}
	requireSignedFeed := true
	rec.SparkleRequireSignedFeed = &requireSignedFeed
	if err := verifyAppBundle("/tmp/demo.app", rec); err == nil {
		t.Fatal("mismatched Sparkle feed policy accepted")
	}
}

func TestMaterializeAppDoesNotPublishIfQuarantineFails(t *testing.T) {
	oldOS, oldArch, oldHome, oldTool, oldQ := appOS, appArch, os.Getenv("HOME"), appToolRunner, appQuarantine
	defer func() {
		appOS, appArch, appToolRunner, appQuarantine = oldOS, oldArch, oldTool, oldQ
		_ = os.Setenv("HOME", oldHome)
	}()
	home := t.TempDir()
	_ = os.Setenv("HOME", home)
	appOS, appArch = "darwin", "arm64"
	calls := []string{}
	appToolRunner = func(name string, args ...string) (string, error) {
		calls = append(calls, name)
		switch name {
		case "hdiutil":
			if args[0] == "attach" {
				mount := args[5]
				bundle := filepath.Join(mount, "Demo.app")
				if err := os.MkdirAll(filepath.Join(bundle, "Contents", "MacOS"), 0700); err != nil {
					return "", err
				}
				return "", nil
			}
			return "", nil
		case "plutil":
			return `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.demo","CFBundleShortVersionString":"1.2.3","CFBundleVersion":"17","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"demo"}`, nil
		case "lipo":
			return "arm64", nil
		case "codesign":
			if len(args) > 0 && args[0] == "-dv" {
				return "Identifier=org.example.demo\nTeamIdentifier=not set\nSignature=adhoc\n", nil
			}
			return "", nil
		case "ditto":
			return "", copyTree(args[0], args[1])
		default:
			return "", errors.New("unexpected command")
		}
	}
	appQuarantine = func(string, string) error { return errors.New("quarantine unavailable") }
	dest := filepath.Join(home, "Applications", "NixMug")
	err := materializeApp(Record{Name: "demo", BundleName: "Demo.app", SourceURL: "https://example.invalid/demo.dmg", Version: "1.2.3", BundleID: "org.example.demo", BundleVersion: "1.2.3", BundleBuild: "17", MinimumOS: "13.0", AdHoc: true, Architectures: []string{"arm64"}, StorePath: "/nix/store/fake-dmg"}, filepath.Join(home, "roots"), dest)
	if err == nil || !strings.Contains(err.Error(), "quarantine") {
		t.Fatalf("expected quarantine failure, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dest, "Demo.app")); !os.IsNotExist(err) {
		t.Fatalf("app was published after quarantine error: %v", err)
	}
	if !slices.Contains(calls, "hdiutil") {
		t.Fatal("fake DMG was not mounted")
	}
}

func TestRunAppCommandRejectsMissingDefinition(t *testing.T) {
	old := appCatalogFile
	defer func() { appCatalogFile = old }()
	path := filepath.Join(t.TempDir(), "catalog.json")
	data, _ := json.Marshal([]Distribution{})
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	appCatalogFile = path
	if code := Run([]string{"install", "missing"}); code == 0 {
		t.Fatal("expected missing definition failure")
	}
}

func copyTree(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, e := filepath.Rel(src, path)
		if e != nil {
			return e
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, e := os.Readlink(path)
			if e != nil {
				return e
			}
			return os.Symlink(link, target)
		}
		data, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		return os.WriteFile(target, data, info.Mode().Perm())
	})
}

func TestCatalogInstallRollsBackOnlyNewRecordAndRoot(t *testing.T) {
	f := setupRestoreFixture(t)
	rec := setupImportFixture(t).record
	rec.SourceURL = "https://downloads.example.org/Example.dmg"
	payload := []byte("cached dmg")
	hash := sha256.Sum256(payload)
	rec.DMGSHA256, rec.DMGSize = hex.EncodeToString(hash[:]), int64(len(payload))
	data, err := json.Marshal([]Distribution{appDistributionFromRecord(rec)})
	if err != nil {
		t.Fatal(err)
	}
	oldFile, oldTool := appCatalogFile, appToolRunner
	t.Cleanup(func() { appCatalogFile, appToolRunner = oldFile, oldTool })
	appCatalogFile = filepath.Join(f.dir, "catalog.json")
	if err := os.WriteFile(appCatalogFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(f.dir, "downloads")
	if err := os.MkdirAll(cache, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, rec.DMGSHA256+".dmg"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	attempted := false
	appToolRunner = func(name string, args ...string) (string, error) {
		switch name {
		case "nix-store":
			if args[0] == "--add-root" {
				return "", os.Symlink("/nix/store/test-catalog", args[1])
			}
			return "/nix/store/test-catalog", nil
		case "hdiutil":
			attempted = true
		}
		return "", errors.New("simulated installation failure")
	}
	if code := installApp(rec.Name); code == 0 || !attempted {
		t.Fatalf("install exit=%d attempted=%v", code, attempted)
	}
	state, err := readAppState(f.statePath)
	if err != nil || len(state.Apps) != 1 || state.Apps[f.current.Name].StorePath != f.current.StorePath {
		t.Fatalf("unexpected records after failure: %+v %v", state, err)
	}
	if _, err := os.Lstat(filepath.Join(f.roots, rec.Name+"-"+rec.DMGSHA256)); !os.IsNotExist(err) {
		t.Fatalf("failed install left a new root: %v", err)
	}
}

func TestCatalogInstallRecoversOnlyStoppedMissingManagedApps(t *testing.T) {
	useTestCatalog(t)
	f := setupRestoreFixture(t)
	if err := os.Rename(f.target, filepath.Join(t.TempDir(), "removed.app")); err != nil {
		t.Fatal(err)
	}
	oldTool := appToolRunner
	t.Cleanup(func() { appToolRunner = oldTool })
	attempts := 0
	appToolRunner = func(name string, args ...string) (string, error) {
		if name == "hdiutil" && args[0] == "attach" {
			attempts++
		}
		return "", errors.New("stop before mounting")
	}
	stopped := appRunningCode
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{Found: true}, nil }
	if installApp(f.current.Name) == 0 || attempts != 0 {
		t.Fatal("attempted to restore a running app")
	}
	appRunningCode = stopped
	if installApp(f.current.Name) == 0 || attempts != 1 {
		t.Fatal("a stopped, missing managed app should reach DMG verification")
	}
	rec := f.current
	rec.InstalledPath, rec.Placement = filepath.Join(t.TempDir(), rec.BundleName), "external"
	if err := writeAppState(f.statePath, appState{Version: 1, Apps: map[string]Record{rec.Name: rec}}); err != nil {
		t.Fatal(err)
	}
	if installApp(rec.Name) == 0 || attempts != 1 {
		t.Fatal("attempted to reinstall an external app")
	}
}

func TestStoreToolUsesProfileEvenWhenMissingFromPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	dir := filepath.Join(home, ".nix-profile", "bin")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nix-store"), []byte("#!/bin/sh\nprintf 'test-store'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := runAppTool("nix-store", "--version"); err != nil || got != "test-store" {
		t.Fatalf("store lookup: %q %v", got, err)
	}
}

func TestFetchAndPinAppUsesFixedHashAndIndirectRoot(t *testing.T) {
	oldTool, oldHome := appToolRunner, os.Getenv("HOME")
	defer func() { appToolRunner = oldTool; _ = os.Setenv("HOME", oldHome) }()
	payload := []byte("fake dmg input")
	hash := sha256.Sum256(payload)
	d := Distribution{Name: "demo", BundleName: "Demo.app", Version: "1.2.3", DMGURL: "https://example.com/demo.dmg", DMGSize: int64(len(payload)), DMGSHA256: hex.EncodeToString(hash[:]), BundleID: "org.example.demo", BundleVersion: "1.2.3", BundleBuild: "17", Architectures: []string{"arm64"}, MinimumOS: "13.0", AdHocSignature: true}
	home := t.TempDir()
	_ = os.Setenv("HOME", home)
	dir, roots := filepath.Join(home, ".local", "share", "nixmug", "apps"), filepath.Join(home, ".local", "share", "nixmug", "apps", "roots")
	if err := os.MkdirAll(filepath.Join(dir, "downloads"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "downloads", d.DMGSHA256+".dmg"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	store := "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-fixed-dmg"
	calls := 0
	appToolRunner = func(name string, args ...string) (string, error) {
		calls++
		if name != "nix-store" {
			t.Fatalf("unexpected tool %s", name)
		}
		if strings.Contains(args[0], "add-fixed") {
			return store + "\n", nil
		}
		if args[0] == "--add-root" {
			if err := os.MkdirAll(filepath.Dir(args[1]), 0700); err != nil {
				return "", err
			}
			if err := os.Symlink(store, args[1]); err != nil {
				return "", err
			}
			return "", nil
		}
		t.Fatalf("unexpected arguments %v", args)
		return "", nil
	}
	rec, err := fetchAndPinApp(dir, roots, d)
	if err != nil {
		t.Fatal(err)
	}
	if rec.StorePath != store || calls != 2 {
		t.Fatalf("record=%+v calls=%d", rec, calls)
	}
	root := filepath.Join(roots, d.Name+"-"+d.DMGSHA256)
	if _, err := fetchAndPinApp(dir, roots, d); err == nil {
		t.Fatal("unowned pre-existing root was accepted")
	}
	if got, err := os.Readlink(root); err != nil || got != store {
		t.Fatalf("pre-existing root lost on failed pin: %q, %v", got, err)
	}
	state := appState{Version: 1, Apps: map[string]Record{}, History: []Record{rec}}
	if err := writeAppState(filepath.Join(dir, "apps.json"), state); err != nil {
		t.Fatal(err)
	}
	again, err := fetchAndPinApp(dir, roots, d)
	if err != nil || again.StorePath != store {
		t.Fatalf("cannot reuse the retained release: %v", err)
	}
	if err := removeOwnedAppRootChecked(roots, again); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(root); err != nil || got != store {
		t.Fatalf("removal lost the retained copy: %q, %v", got, err)
	}
}

func TestEnsureAppPinnedRefetchPreservesExternalRecord(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "apps")
	roots := filepath.Join(dir, "roots")
	rec := setupImportFixture(t).record
	rec.Placement, rec.InstalledPath = "external", "/Applications/Example.app"
	requireSigned := false
	rec.SparkleRequireSignedFeed = &requireSigned
	data := []byte("cached dmg")
	hash := sha256.Sum256(data)
	rec.DMGSHA256, rec.DMGSize = hex.EncodeToString(hash[:]), int64(len(data))
	rec.StorePath = "/nix/store/missing-previous-name"
	if err := os.MkdirAll(filepath.Join(dir, "downloads"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "downloads", rec.DMGSHA256+".dmg"), data, 0600); err != nil {
		t.Fatal(err)
	}
	old := appToolRunner
	t.Cleanup(func() { appToolRunner = old })
	const newStore = "/nix/store/refetched"
	appToolRunner = func(name string, args ...string) (string, error) {
		if name == "nix-store" && args[0] == "--add-root" {
			return "", os.Symlink(newStore, args[1])
		}
		return newStore, nil
	}
	got, err := ensureAppPinned(dir, roots, rec)
	if err != nil || got.StorePath != newStore || got.Placement != "external" || got.SparkleRequireSignedFeed == nil || *got.SparkleRequireSignedFeed {
		t.Fatalf("re-pinned record lost metadata: %+v, %v", got, err)
	}
}

func TestRejectEscapingAndRootSymlinks(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Demo.app")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := rejectEscapingSymlinks(root); err == nil {
		t.Fatal("expected escaping symlink rejection")
	}
}

func TestPublishAppNoReplaceKeepsExistingEmptyDirectory(t *testing.T) {
	parent := t.TempDir()
	source := filepath.Join(parent, "stage.app")
	target := filepath.Join(parent, "Notes.app")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := macos.PublishNoReplace(source, target); err == nil {
		t.Fatal("expected existing destination rejection")
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("existing directory changed: %v", entries)
	}
	if info, err := os.Stat(source); err != nil || !info.IsDir() {
		t.Fatalf("source disappeared: %v", err)
	}
}
