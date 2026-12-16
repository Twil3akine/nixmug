package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type updaterSettingsFixture struct {
	home, appTemplate, storeDMG string
	rec                         appRecord
	info                        string
	attachCalls                 int
	verifyCalls                 int
}

func setupUpdaterSettingsFixture(t *testing.T, mode string) *updaterSettingsFixture {
	t.Helper()
	f := &updaterSettingsFixture{home: t.TempDir(), appTemplate: filepath.Join(t.TempDir(), "Trusted.app"), storeDMG: filepath.Join(t.TempDir(), "fixed.dmg")}
	oldHome := os.Getenv("HOME")
	if err := os.Setenv("HOME", f.home); err != nil {
		t.Fatal(err)
	}
	oldDMGVerifier, oldTool, oldStoreStat, oldURLValidator := appRestoreDMGVerifier, appToolRunner, appStorePathStat, appSourceURLValidator
	appSourceURLValidator = validateAppSourceURL
	appStorePathStat = func(path string) (os.FileInfo, error) { return os.Stat(f.storeDMG) }
	appRestoreDMGVerifier = func(path string, d appDistribution) error {
		f.verifyCalls++
		if path != f.rec.StorePath || d.DMGSHA256 != f.rec.DMGSHA256 || d.DMGSize != f.rec.DMGSize {
			return errors.New("fixed DMG identity mismatch")
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Join(f.appTemplate, "Contents", "MacOS"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.appTemplate, "Contents", "MacOS", "trusted"), []byte("fake executable"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.appTemplate, "Contents", "Info.plist"), []byte("fake plist"), 0600); err != nil {
		t.Fatal(err)
	}
	switch mode {
	case "sparkle":
		f.info = `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.trusted","CFBundleShortVersionString":"1.2.0","CFBundleVersion":"120","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"trusted","SUFeedURL":"https://updates.example.com/appcast.xml","SUPublicEDKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","SURequireSignedFeed":true}`
	case "sparkle-default":
		f.info = `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.trusted","CFBundleShortVersionString":"1.2.0","CFBundleVersion":"120","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"trusted","SUFeedURL":"https://updates.example.com/appcast.xml","SUPublicEDKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}`
	case "rectangle-default":
		f.info = `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.trusted","CFBundleShortVersionString":"1.2.0","CFBundleVersion":"120","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"trusted","SUFeedURL":"` + rectangleFeedURL + `","SUPublicEDKey":"` + rectanglePublicKey + `"}`
	case "sparkle-policy-type":
		f.info = `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.trusted","CFBundleShortVersionString":"1.2.0","CFBundleVersion":"120","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"trusted","SUFeedURL":"https://updates.example.com/appcast.xml","SUPublicEDKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","SURequireSignedFeed":"false"}`
	case "sparkle-bad-key":
		f.info = `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.trusted","CFBundleShortVersionString":"1.2.0","CFBundleVersion":"120","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"trusted","SUFeedURL":"https://updates.example.com/appcast.xml","SUPublicEDKey":"not-a-valid-key","SURequireSignedFeed":false}`
	case "sparkle-missing-url":
		f.info = `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.trusted","CFBundleShortVersionString":"1.2.0","CFBundleVersion":"120","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"trusted","SUPublicEDKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","SURequireSignedFeed":false}`
	case "sparkle-partial":
		f.info = `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.trusted","CFBundleShortVersionString":"1.2.0","CFBundleVersion":"120","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"trusted","SUFeedURL":"https://updates.example.com/appcast.xml"}`
	case "sparkle-duplicate":
		f.info = `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.trusted","CFBundleShortVersionString":"1.2.0","CFBundleVersion":"120","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"trusted","SUFeedURL":"https://updates.example.com/appcast.xml","SUFeedURL":"https://evil.example.com/appcast.xml","SUPublicEDKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","SURequireSignedFeed":true}`
	case "sparkle-private":
		f.info = `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.trusted","CFBundleShortVersionString":"1.2.0","CFBundleVersion":"120","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"trusted","SUFeedURL":"https://localhost/appcast.xml","SUPublicEDKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","SURequireSignedFeed":true}`
	case "electron", "both", "electron-symlink", "electron-large":
		f.info = `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.trusted","CFBundleShortVersionString":"1.2.0","CFBundleVersion":"120","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"trusted"}`
		if mode == "both" {
			f.info = `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.trusted","CFBundleShortVersionString":"1.2.0","CFBundleVersion":"120","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"trusted","SUFeedURL":"https://updates.example.com/appcast.xml","SUPublicEDKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","SURequireSignedFeed":true}`
		}
		resource := filepath.Join(f.appTemplate, "Contents", "Resources")
		if err := os.MkdirAll(resource, 0700); err != nil {
			t.Fatal(err)
		}
		config := []byte("provider: generic\nurl: https://updates.example.com/releases/\nupdaterCacheDirName: trusted\n")
		if mode == "electron-large" {
			config = []byte("provider: generic\nurl: https://updates.example.com/releases/\n" + strings.Repeat("#", maxElectronUpdateConfigBytes))
		}
		if mode == "electron-symlink" {
			target := filepath.Join(t.TempDir(), "external-update.yml")
			if err := os.WriteFile(target, config, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(resource, "app-update.yml")); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(filepath.Join(resource, "app-update.yml"), config, 0600); err != nil {
			t.Fatal(err)
		}
	}
	f.rec = appRecord{
		Name: "trusted", BundleName: "Trusted.app", SourceURL: "https://vendor.example/trusted.dmg", Version: "1.2.0",
		BundleVersion: "1.2.0", BundleID: "org.example.trusted", BundleBuild: "120", TeamID: "ABCDE12345",
		MinimumOS: "13.0", Architectures: []string{"arm64"}, DMGSHA256: strings.Repeat("a", 64), DMGSize: 13,
		StorePath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-trusted-dmg", BundleCDHash: strings.Repeat("a", 40),
		InstalledPath: filepath.Join(f.home, "Applications", "NixMug", "Trusted.app"),
	}
	if err := os.WriteFile(f.storeDMG, []byte("fixed-dmg"), 0600); err != nil {
		t.Fatal(err)
	}
	_, roots, _, err := appStatePaths()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(roots, f.rec.Name+"-"+f.rec.DMGSHA256)
	if err := os.MkdirAll(filepath.Dir(root), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.rec.StorePath, root); err != nil {
		t.Fatal(err)
	}
	appToolRunner = func(name string, args ...string) (string, error) {
		switch name {
		case "hdiutil":
			if len(args) > 0 && args[0] == "attach" {
				f.attachCalls++
				mount := args[5]
				if err := copyUpdaterFixture(f.appTemplate, filepath.Join(mount, f.rec.BundleName)); err != nil {
					return "", err
				}
				return "", nil
			}
			return "", nil
		case "plutil":
			return f.info, nil
		case "lipo":
			return "arm64", nil
		case "codesign":
			if len(args) > 0 && args[0] == "-dv" {
				return "Identifier=org.example.trusted\nTeamIdentifier=ABCDE12345\nSignature=Developer ID Application: Trusted (ABCDE12345)\nCDHash=" + strings.Repeat("a", 40) + "\n", nil
			}
			return "", nil
		default:
			return "", fmt.Errorf("unexpected tool %s", name)
		}
	}
	t.Cleanup(func() {
		_ = os.Setenv("HOME", oldHome)
		appRestoreDMGVerifier, appToolRunner, appStorePathStat, appSourceURLValidator = oldDMGVerifier, oldTool, oldStoreStat, oldURLValidator
	})
	return f
}

func copyUpdaterFixture(source, target string) error {
	return filepath.Walk(source, func(src string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, src)
		if err != nil {
			return err
		}
		dst := filepath.Join(target, rel)
		if rel == "." {
			return os.MkdirAll(dst, 0700)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return os.Symlink(mustReadlink(src), dst)
		}
		if info.IsDir() {
			return os.MkdirAll(dst, info.Mode().Perm())
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, info.Mode().Perm())
	})
}

func mustReadlink(path string) string {
	target, _ := os.Readlink(path)
	return target
}

func TestTrustedUpdaterSettingsComeFromReverifiedPinnedBundle(t *testing.T) {
	for _, tc := range []struct {
		mode, want string
	}{
		{mode: "sparkle", want: "sparkle"},
		{mode: "sparkle-default", want: "sparkle"},
		{mode: "rectangle-default", want: "sparkle"},
		{mode: "electron", want: "electron"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f := setupUpdaterSettingsFixture(t, tc.mode)
			got, err := trustedUpdaterSettingsFromPinnedApp(f.rec)
			if err != nil {
				t.Fatal(err)
			}
			if got.Kind != tc.want || got.FeedURL == "" || f.verifyCalls != 1 || f.attachCalls != 1 {
				t.Fatalf("settings=%+v verifier=%d mounts=%d", got, f.verifyCalls, f.attachCalls)
			}
			if strings.HasPrefix(tc.mode, "sparkle") && (got.SparklePublicKey == "" || got.RequireSignedFeed != (tc.mode == "sparkle")) {
				t.Fatalf("Sparkle trust inputs or default policy mismatch: %+v", got)
			}
			if tc.mode == "electron" && got.FeedURL != "https://updates.example.com/releases/latest-mac.yml" {
				t.Fatalf("unexpected Electron feed: %+v", got)
			}
		})
	}
}

func TestTrustedUpdaterSettingsFailClosed(t *testing.T) {
	for _, mode := range []string{"sparkle-partial", "sparkle-duplicate", "sparkle-private", "sparkle-policy-type", "sparkle-bad-key", "sparkle-missing-url", "both", "electron-symlink", "electron-large"} {
		t.Run(mode, func(t *testing.T) {
			f := setupUpdaterSettingsFixture(t, mode)
			if _, err := trustedUpdaterSettingsFromPinnedApp(f.rec); err == nil {
				t.Fatal("unsafe updater configuration was accepted")
			}
		})
	}
	t.Run("pinned-dmg-mismatch-does-not-mount", func(t *testing.T) {
		f := setupUpdaterSettingsFixture(t, "sparkle")
		appRestoreDMGVerifier = func(string, appDistribution) error { return errors.New("mismatched pinned bytes") }
		if _, err := trustedUpdaterSettingsFromPinnedApp(f.rec); err == nil || f.attachCalls != 0 {
			t.Fatalf("err=%v mounts=%d", err, f.attachCalls)
		}
	})
	t.Run("unowned-root", func(t *testing.T) {
		f := setupUpdaterSettingsFixture(t, "sparkle")
		_, roots, _, _ := appStatePaths()
		_ = os.Remove(filepath.Join(roots, f.rec.Name+"-"+f.rec.DMGSHA256))
		if _, err := trustedUpdaterSettingsFromPinnedApp(f.rec); err == nil || f.attachCalls != 0 {
			t.Fatalf("err=%v mounts=%d", err, f.attachCalls)
		}
	})
	t.Run("bundle-digest-mismatch", func(t *testing.T) {
		f := setupUpdaterSettingsFixture(t, "sparkle")
		f.rec.BundleDigest = strings.Repeat("b", 64)
		if _, err := trustedUpdaterSettingsFromPinnedApp(f.rec); err == nil {
			t.Fatal("pinned bundle content mismatch was accepted")
		}
	})
}
