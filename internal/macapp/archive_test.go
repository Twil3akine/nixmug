package macapp

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"

	"nixmug/internal/macos"
)

func TestZIPExtractionLimitsWritesToPrivateTree(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		accept       bool
	}{
		{"Demo.app/Contents/bin", "real", true},
		{"Demo.app/Contents/bin", "../../../other", false},
		{"Demo.app/Contents/bin", "/tmp/out", false},
		{"../escape", "", false},
		{"Demo.app/Contents/real", "", false},
		{"Demo.app/Contents", "elsewhere", false},
	} {
		t.Run(tc.name+tc.target, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "source.zip")
			f, err := os.Create(p)
			if err != nil {
				t.Fatal(err)
			}
			w := zip.NewWriter(f)
			add := func(name, value string, mode os.FileMode) {
				h := zip.FileHeader{Name: name}
				h.SetMode(mode)
				dst, err := w.CreateHeader(&h)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := dst.Write([]byte(value)); err != nil {
					t.Fatal(err)
				}
			}
			mode := os.FileMode(0644)
			if tc.target != "" {
				mode = os.ModeSymlink | 0777
			}
			add(tc.name, tc.target, mode)
			add("Demo.app/Contents/real", "hello", 0755)
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			closeMedia, err := openAppMedia(p, dir)
			if (err == nil) != tc.accept {
				t.Fatalf("extraction: %v", err)
			}
			if err == nil {
				defer closeMedia()
				target := filepath.Join(dir, tc.name)
				data, err := os.ReadFile(target)
				info, statErr := os.Stat(target)
				if err != nil || string(data) != "hello" || statErr != nil || info.Mode().Perm() != 0755 {
					t.Fatal("incorrect link or mode")
				}
			}
		})
	}
}

func TestLiveRecoveryRequiresSameSignedApp(t *testing.T) {
	old := appRunningCode
	defer func() { appRunningCode = old }()
	r := Record{InstalledPath: "/Applications/Test.app", BundleID: "example.test", TeamID: "EXAMPLE123", BundleCDHash: "abcdef"}
	live := macos.RunningCode{Found: true, BundlePath: r.InstalledPath, Identifier: r.BundleID, CDHash: r.BundleCDHash, ExecutablePath: r.InstalledPath + "/Contents/MacOS/Test"}
	appRunningCode = func(string) (macos.RunningCode, error) { return live, nil }
	if err := checkImportRunningCode(r); err != nil {
		t.Fatal(err)
	}
	if ensureImportAppStopped(r.BundleID) == nil {
		t.Fatal("allowed an installation over a running app")
	}
	live.CDHash = "different"
	if checkImportRunningCode(r) == nil {
		t.Fatal("allowed a different live version")
	}
}
