package macapp

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/macos"
)

const oldTestCDHash = "1111111111111111111111111111111111111111"
const diskTestCDHash = "2222222222222222222222222222222222222222"

func TestAppListSeparatesManagedRecordsFromCatalog(t *testing.T) {
	oldOS, oldArch := appOS, appArch
	t.Cleanup(func() { appOS, appArch = oldOS, oldArch })
	appOS, appArch = "darwin", "arm64"
	useTestCatalog(t)
	t.Setenv("HOME", t.TempDir())
	dir, _, _, err := appStatePaths()
	if err != nil {
		t.Fatal(err)
	}
	run := func() (int, string) {
		t.Helper()
		out, err := os.CreateTemp(t.TempDir(), "out")
		if err != nil {
			t.Fatal(err)
		}
		old := os.Stdout
		os.Stdout = out
		defer func() { os.Stdout = old; out.Close() }()
		code := Run([]string{"list"})
		data, err := os.ReadFile(out.Name())
		if err != nil {
			t.Fatal(err)
		}
		return code, string(data)
	}
	code, out := run()
	records, catalog, ok := strings.Cut(out, "Personal catalog (")
	if code != 0 || !ok || strings.TrimSpace(records) != "" || !strings.Contains(catalog, "notes") {
		t.Fatalf("catalog was mixed with installed apps: %d %q", code, out)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("list created app state: %v", err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "apps.json"), []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, out := run(); code != 1 || strings.Contains(out, "Archive checks (") || !strings.Contains(out, "Personal catalog") {
		t.Fatalf("unreadable records reported as empty: %d %q", code, out)
	}
}

func TestInspectDiskAppDistinguishesVerifiedNixAndUpdatedDisk(t *testing.T) {
	oldOS, oldArch, oldRunner := appOS, appArch, appToolRunner
	defer func() { appOS, appArch, appToolRunner = oldOS, oldArch, oldRunner }()
	appOS, appArch = "darwin", "arm64"
	path := filepath.Join(t.TempDir(), "Demo.app")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	appToolRunner = func(name string, args ...string) (string, error) {
		switch name {
		case "plutil":
			return `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.demo","CFBundleShortVersionString":"2.0","CFBundleVersion":"20","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"demo"}`, nil
		case "lipo":
			return "arm64", nil
		case "codesign":
			if len(args) > 0 && args[0] == "-dv" {
				return "Identifier=org.example.demo\nTeamIdentifier=not set\nSignature=adhoc\nCDHash=" + diskTestCDHash + "\n", nil
			}
			return "", nil
		default:
			t.Fatalf("unexpected tool %s", name)
			return "", nil
		}
	}
	rec := Record{Name: "demo", BundleName: "Demo.app", BundleID: "org.example.demo", Version: "1.0", BundleVersion: "1.0", BundleBuild: "10", MinimumOS: "13.0", AdHoc: true, Architectures: []string{"arm64"}, BundleCDHash: oldTestCDHash}
	rec.BundleDigest = strings.Repeat("a", 64)
	identity, status := inspectDiskApp(path, rec)
	if identity.Version != "2.0" || identity.Build != "20" {
		t.Fatalf("disk identity = %+v", identity)
	}
	if !strings.Contains(status, "unverified changes") || !strings.Contains(status, "Nix record=1.0") {
		t.Fatalf("status = %q", status)
	}
	rec.BundleCDHash = diskTestCDHash
	if _, status := inspectDiskApp(path, rec); !strings.Contains(status, "unverified bundle content changes") {
		t.Fatalf("changed content with the same CDHash: %s", status)
	}
}

func TestInspectDiskAppKeepsLegacyRecordUnverified(t *testing.T) {
	oldOS, oldArch, oldRunner := appOS, appArch, appToolRunner
	defer func() { appOS, appArch, appToolRunner = oldOS, oldArch, oldRunner }()
	appOS, appArch = "darwin", "arm64"
	path := filepath.Join(t.TempDir(), "Demo.app")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	appToolRunner = func(name string, args ...string) (string, error) {
		switch name {
		case "plutil":
			return `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.demo","CFBundleShortVersionString":"1.0","CFBundleVersion":"10","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"demo"}`, nil
		case "lipo":
			return "arm64", nil
		case "codesign":
			if args[0] == "-dv" {
				return "Identifier=org.example.demo\nTeamIdentifier=not set\nSignature=adhoc\nCDHash=" + diskTestCDHash + "\n", nil
			}
			return "", nil
		default:
			t.Fatalf("unexpected tool %s", name)
			return "", nil
		}
	}
	rec := Record{BundleID: "org.example.demo", Version: "1.0", BundleVersion: "1.0", BundleBuild: "10", MinimumOS: "13.0", AdHoc: true, Architectures: []string{"arm64"}}
	_, status := inspectDiskApp(path, rec)
	if !strings.Contains(status, "unverified") || !strings.Contains(status, "no CDHash") {
		t.Fatalf("status = %q", status)
	}
}

func TestAuditManagedAppsReportsRunningAndDiskVersionsWithoutChangingRecord(t *testing.T) {
	oldOS, oldArch, oldHome, oldRunner, oldRunning := appOS, appArch, os.Getenv("HOME"), appToolRunner, appRunningCode
	defer func() {
		appOS, appArch, appToolRunner, appRunningCode = oldOS, oldArch, oldRunner, oldRunning
		_ = os.Setenv("HOME", oldHome)
	}()
	home := t.TempDir()
	_ = os.Setenv("HOME", home)
	appOS, appArch = "darwin", "arm64"
	dir := filepath.Join(home, ".local", "share", "nixmug", "apps")
	dest := filepath.Join(home, "Applications", "NixMug")
	path := filepath.Join(dest, "Demo.app")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	rec := Record{Name: "demo", BundleName: "Demo.app", SourceURL: "https://example.invalid/demo.dmg", Version: "1.0", BundleVersion: "1.0", BundleBuild: "10", BundleID: "org.example.demo", MinimumOS: "13.0", AdHoc: true, Architectures: []string{"arm64"}, DMGSHA256: strings.Repeat("a", 64), DMGSize: 1, StorePath: "/nix/store/fake", InstalledPath: path, BundleCDHash: oldTestCDHash}
	statePath := filepath.Join(dir, "apps.json")
	if err := os.MkdirAll(filepath.Dir(statePath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeAppState(statePath, appState{Version: 1, Apps: map[string]Record{"demo": rec}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	appToolRunner = func(name string, args ...string) (string, error) {
		switch name {
		case "plutil":
			return `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.demo","CFBundleShortVersionString":"2.0","CFBundleVersion":"20","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"demo"}`, nil
		case "lipo":
			return "arm64", nil
		case "codesign":
			if args[0] == "-dv" {
				return "Identifier=org.example.demo\nTeamIdentifier=not set\nSignature=adhoc\nCDHash=" + diskTestCDHash + "\n", nil
			}
			return "", nil
		default:
			t.Fatalf("unexpected tool %s", name)
			return "", nil
		}
	}
	appRunningCode = func(id string) (macos.RunningCode, error) {
		return macos.RunningCode{Found: true, PID: 42, BundlePath: path, ExecutablePath: filepath.Join(path, "Contents", "MacOS", "demo"), Identifier: id, CDHash: oldTestCDHash}, nil
	}
	oldOut := os.Stdout
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = wr
	auditManagedApps(true, nil)
	AuditSummary()
	_ = wr.Close()
	os.Stdout = oldOut
	var out bytes.Buffer
	_, _ = io.Copy(&out, rd)
	_ = rd.Close()
	if !strings.Contains(out.String(), "Archive checks (1)") || strings.Contains(out.String(), "Managed apps (") {
		t.Fatalf("archive count mislabeled as total: %s", out.String())
	}
	if !strings.Contains(out.String(), "running=matches Nix record") || !strings.Contains(out.String(), "on disk=unverified changes") || !strings.Contains(out.String(), "Nix record=1.0 build 10") {
		t.Fatalf("audit output: %s", out.String())
	}
	_, summary, ok := strings.Cut(out.String(), "RESTORE VERSION")
	if !ok || !strings.Contains(summary, "Check on-disk app") || strings.Contains(summary, "PID") || strings.Contains(summary, path) {
		t.Fatalf("expected a compact warning about disk changes: %s", summary)
	}
	after, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("read-only audit changed app record")
	}
}

func TestSyncAppsLeavesExistingDriftedAppAndRecordUntouched(t *testing.T) {
	oldOS, oldArch, oldHome, oldRunner, oldRunning := appOS, appArch, os.Getenv("HOME"), appToolRunner, appRunningCode
	defer func() {
		appOS, appArch, appToolRunner, appRunningCode = oldOS, oldArch, oldRunner, oldRunning
		_ = os.Setenv("HOME", oldHome)
	}()
	home := t.TempDir()
	_ = os.Setenv("HOME", home)
	appOS, appArch = "darwin", "arm64"
	dir := filepath.Join(home, ".local", "share", "nixmug", "apps")
	dest := filepath.Join(home, "Applications", "NixMug")
	path := filepath.Join(dest, "Demo.app")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	rec := Record{Name: "demo", BundleName: "Demo.app", SourceURL: "https://example.invalid/demo.dmg", Version: "1.0", BundleVersion: "1.0", BundleBuild: "10", BundleID: "org.example.demo", MinimumOS: "13.0", AdHoc: true, Architectures: []string{"arm64"}, DMGSHA256: strings.Repeat("a", 64), DMGSize: 1, StorePath: "/nix/store/fake", InstalledPath: path, BundleCDHash: oldTestCDHash}
	statePath := filepath.Join(dir, "apps.json")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	state := appState{Version: 1, Apps: map[string]Record{"demo": rec}}
	if err := writeAppState(statePath, state); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	appToolRunner = func(name string, args ...string) (string, error) {
		switch name {
		case "plutil":
			return `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"org.example.demo","CFBundleShortVersionString":"2.0","CFBundleVersion":"20","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"demo"}`, nil
		case "lipo":
			return "arm64", nil
		case "codesign":
			if args[0] == "-dv" {
				return "Identifier=org.example.demo\nTeamIdentifier=not set\nSignature=adhoc\nCDHash=" + diskTestCDHash + "\n", nil
			}
			return "", nil
		default:
			t.Fatalf("sync unexpectedly invoked %s", name)
			return "", nil
		}
	}
	appRunningCode = func(string) (macos.RunningCode, error) { return macos.RunningCode{}, nil }
	if code := syncApps(""); code == 0 {
		t.Fatal("expected sync to preserve and report existing app")
	}
	after, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("sync changed the Nix record for the existing app")
	}
	if _, err := os.Stat(filepath.Join(path, "Contents")); !os.IsNotExist(err) {
		t.Fatalf("test bundle contents were modified: %v", err)
	}
}

func TestAuditDoesNotRecommendAdoptForOtherPathProcessWhenDiskMatches(t *testing.T) {
	oldOS, oldArch, oldHome, oldRunner, oldRunning := appOS, appArch, os.Getenv("HOME"), appToolRunner, appRunningCode
	defer func() {
		appOS, appArch, appToolRunner, appRunningCode = oldOS, oldArch, oldRunner, oldRunning
		_ = os.Setenv("HOME", oldHome)
	}()
	home := t.TempDir()
	_ = os.Setenv("HOME", home)
	appOS, appArch = "darwin", "arm64"
	dir := filepath.Join(home, ".local", "share", "nixmug", "apps")
	dest := filepath.Join(home, "Applications", "NixMug")
	path := filepath.Join(dest, "Sketch.app")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	rec := Record{Name: "sketch", BundleName: "Sketch.app", SourceURL: "https://example.invalid/sketch.dmg", Version: "1.0", BundleVersion: "1.0", BundleBuild: "10", BundleID: "jp.example.sketch", MinimumOS: "13.0", AdHoc: true, Architectures: []string{"arm64"}, DMGSHA256: strings.Repeat("a", 64), DMGSize: 1, StorePath: "/nix/store/fake", InstalledPath: path, BundleCDHash: oldTestCDHash}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeAppState(filepath.Join(dir, "apps.json"), appState{Version: 1, Apps: map[string]Record{"sketch": rec}}); err != nil {
		t.Fatal(err)
	}
	appToolRunner = func(name string, args ...string) (string, error) {
		switch name {
		case "plutil":
			return `{"CFBundlePackageType":"APPL","CFBundleIdentifier":"jp.example.sketch","CFBundleShortVersionString":"1.0","CFBundleVersion":"10","LSMinimumSystemVersion":"13.0","CFBundleExecutable":"sketch"}`, nil
		case "lipo":
			return "arm64", nil
		case "codesign":
			if args[0] == "-dv" {
				return "Identifier=jp.example.sketch\nTeamIdentifier=not set\nSignature=adhoc\nCDHash=" + oldTestCDHash + "\n", nil
			}
			return "", nil
		default:
			t.Fatalf("unexpected tool %s", name)
			return "", nil
		}
	}
	appRunningCode = func(string) (macos.RunningCode, error) {
		other := filepath.Join(home, "Other.app")
		return macos.RunningCode{Found: true, PID: 77, BundlePath: other, ExecutablePath: filepath.Join(other, "Contents", "MacOS", "sketch"), Identifier: rec.BundleID, CDHash: oldTestCDHash}, nil
	}
	oldOut := os.Stdout
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = wr
	Audit()
	_ = wr.Close()
	os.Stdout = oldOut
	var out bytes.Buffer
	_, _ = io.Copy(&out, rd)
	_ = rd.Close()
	if !strings.Contains(out.String(), "on disk=matches Nix record") || !strings.Contains(out.String(), "You cannot adopt a process running from another path") {
		t.Fatalf("audit output: %s", out.String())
	}
	if strings.Contains(out.String(), "mug app adopt sketch") {
		t.Fatalf("audit recommended adopt for a different-path process: %s", out.String())
	}
}
