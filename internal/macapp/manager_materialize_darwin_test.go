//go:build darwin && cgo

package macapp

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMaterializeAppUsesCatalogBundleNameAndAtomicPublish(t *testing.T) {
	oldOS, oldArch, oldHome, oldTool, oldQ := appOS, appArch, os.Getenv("HOME"), appToolRunner, appQuarantine
	defer func() {
		appOS, appArch, appToolRunner, appQuarantine = oldOS, oldArch, oldTool, oldQ
		_ = os.Setenv("HOME", oldHome)
	}()
	home := t.TempDir()
	_ = os.Setenv("HOME", home)
	appOS, appArch = "darwin", "arm64"
	var copiedTo string
	appToolRunner = func(name string, args ...string) (string, error) {
		switch name {
		case "hdiutil":
			if args[0] == "attach" {
				bundle := filepath.Join(args[5], "Sketch.app")
				if err := os.MkdirAll(filepath.Join(bundle, "Contents", "MacOS"), 0700); err != nil {
					return "", err
				}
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
			copiedTo = args[1]
			return "", copyTree(args[0], args[1])
		default:
			return "", errors.New("unexpected command")
		}
	}
	appQuarantine = func(string, string) error { return nil }
	dest := filepath.Join(home, "Applications", "NixMug")
	err := materializeApp(Record{Name: "sketch", BundleName: "Sketch.app", SourceURL: "https://example.invalid/sketch.dmg", Version: "1.2.3", BundleVersion: "1.2.3", BundleID: "org.example.demo", BundleBuild: "17", MinimumOS: "13.0", AdHoc: true, Architectures: []string{"arm64"}, StorePath: "/nix/store/fake-dmg"}, filepath.Join(home, "roots"), dest)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(copiedTo) != "Sketch.app" {
		t.Fatalf("staging name=%q", filepath.Base(copiedTo))
	}
	if info, err := os.Stat(filepath.Join(dest, "Sketch.app")); err != nil || !info.IsDir() {
		t.Fatalf("published app missing: %v", err)
	}
}
