package macapp

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/macos"
	"nixmug/internal/nix"
)

var appCatalogFile string
var appCommand = exec.Command
var appToolRunner = func(name string, args ...string) (string, error) {
	if name == "nix-store" {
		binary, err := nix.LocateStore()
		if err != nil {
			return "", err
		}
		name = binary
	}
	var out, stderr bytes.Buffer
	cmd := appCommand(name, args...)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s failed: %w: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	if name == "codesign" {
		return out.String() + stderr.String(), nil
	}
	return out.String(), nil
}
var appQuarantine = macos.Quarantine
var appOS = runtime.GOOS
var appArch = runtime.GOARCH
var appRunningCode = macos.RunningAppCode
var appDiskInspector = inspectDiskApp
var appManagedAppAuditor = Audit
var appRestoreConfirm = confirmAppRestore
var appBundleSwap = macos.SwapBundles
var appAppPublisher = macos.PublishNoReplace
var appRestoreMaterializer = materializeAppAt
var appRestoreStateWriter = writeAppState

const githubReleaseAssetsHost = "release-assets.githubusercontent.com"

var appSourceClientFactory = newAppSourceHTTPClient
var appSourceURLValidator = validateAppSourceURL

func syncApps(name string) int {
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "app management is available only on Apple Silicon macOS")
		return 1
	}
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		console.Error("cannot inspect the app directories", err)
		return 1
	}
	unlock, err := lockApps(dir)
	if err != nil {
		console.Error("cannot start the app operation", err)
		return 1
	}
	defer unlock()
	if err := refusePendingAppRestore(dir); err != nil {
		console.Error("cannot sync while an app restore is pending", err)
		return 1
	}
	state, err := readAppState(filepath.Join(dir, "apps.json"))
	if err != nil {
		console.Error("cannot read app records", err)
		return 1
	}
	return syncAppRecords(name, dir, roots, dest, state)
}

// The caller holds the app lock and has checked for pending restores.
func syncAppRecords(name, dir, roots, dest string, state appState) int {
	names := make([]string, 0)
	if name != "" {
		names = append(names, name)
	} else {
		for n := range state.Apps {
			names = append(names, n)
		}
		sort.Strings(names)
	}
	if len(names) == 0 {
		fmt.Println("No apps to restore.")
		return 0
	}
	fmt.Println("Checking managed apps. Sync can restore missing copies and leaves existing apps in place.")
	appManagedAppAuditor()
	failed := false
	for _, n := range names {
		record, ok := state.Apps[n]
		if !ok {
			fmt.Fprintf(os.Stderr, "%s: no app record exists\n", n)
			failed = true
			continue
		}
		if err := validateAppRecord(record, roots, dest); err != nil {
			fmt.Fprintf(os.Stderr, "%s: cannot verify Nix record: %v\n", n, err)
			failed = true
			continue
		}
		if source := appSourceSummary(record); console.Verbose && source != "" {
			fmt.Printf("%s: distribution source: %s\n", n, source)
		}
		if record.Placement == "external" {
			if _, err := os.Lstat(record.InstalledPath); err == nil {
				_, status := appDiskInspector(record.InstalledPath, record)
				running, runErr := appRunningCode(record.BundleID)
				if strings.HasPrefix(status, "matches Nix record") && runErr == nil && (!running.Found || runningMatchesRecord(running, record)) {
					fmt.Printf("%s  %s  Matches the recovery copy. Kept in place.\n", record.displayName(), record.BundleVersion)
					console.Debugf("  Installed at %s\n", record.InstalledPath)
				} else {
					fmt.Fprintf(os.Stderr, "%s: external .app is unchanged (%s). Restore DMG: %s\n", n, status, record.StorePath)
					failed = true
				}
			} else if errors.Is(err, os.ErrNotExist) {
				fmt.Fprintf(os.Stderr, "%s: external .app is missing. It was not installed automatically. The restore DMG is retained: %s\n", n, record.StorePath)
				failed = true
			} else {
				fmt.Fprintf(os.Stderr, "%s: cannot inspect external .app. Restore DMG: %s (%v)\n", n, record.StorePath, err)
				failed = true
			}
			continue
		}
		if _, err := os.Lstat(record.InstalledPath); err == nil {
			_, diskStatus := appDiskInspector(record.InstalledPath, record)
			running, runErr := appRunningCode(record.BundleID)
			switch {
			case strings.HasPrefix(diskStatus, "matches Nix record") && runErr == nil && (!running.Found || runningMatchesRecord(running, record)):
				fmt.Printf("%s  %s  Matches the recovery copy.\n", record.displayName(), record.BundleVersion)
			case runErr != nil:
				fmt.Fprintf(os.Stderr, "%s: kept existing app because running state is unknown: %v\n", n, runErr)
				failed = true
			case running.Found:
				fmt.Fprintf(os.Stderr, "%s: kept existing app because running code could not be matched to the restore version (PID %d)\n", n, running.PID)
				failed = true
			default:
				fmt.Fprintf(os.Stderr, "%s: %s. sync does not replace existing apps.\n", n, diskStatus)
				if strings.Contains(diskStatus, "unverified changes") && !record.AdHoc {
					fmt.Fprintf(os.Stderr, "\tTo adopt a verified self-updated version, run `mug app adopt %s`. To restore the previous version, review it and run `mug app restore %s --previous`.\n", n, n)
				} else {
					fmt.Fprintln(os.Stderr, "\tThe existing app and Nix record were preserved. Review the state before explicitly restoring an app.")
				}
				failed = true
			}
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "%s: cannot inspect install path: %v\n", n, err)
			failed = true
			continue
		}
		running, runErr := appRunningCode(record.BundleID)
		if runErr != nil || running.Found {
			if runErr != nil {
				fmt.Fprintf(os.Stderr, "%s: restore deferred because running state is unknown: %v\n", n, runErr)
			} else {
				fmt.Fprintf(os.Stderr, "%s: restore deferred because a process is running (PID %d)\n", n, running.PID)
			}
			failed = true
			continue
		}
		pinned, err := ensureAppPinned(dir, roots, record)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: cannot fetch pinned DMG: %v\n", n, err)
			failed = true
			continue
		}
		if pinned.StorePath != record.StorePath {
			state.Apps[n] = pinned
			if err := writeAppState(filepath.Join(dir, "apps.json"), state); err != nil {
				state.Apps[n] = record
				removeOwnedAppRoot(roots, pinned)
				fmt.Fprintf(os.Stderr, "%s: cannot update Nix record: %v\n", n, err)
				failed = true
				continue
			}
			record = pinned
		}
		if err := materializeApp(record, roots, dest); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", n, err)
			failed = true
		} else if hash, hashErr := verifiedInstalledCDHash(record); hashErr != nil {
			fmt.Fprintf(os.Stderr, "%s: installed on disk, but could not record the CDHash for running-version checks. State is unverified: %v\n", n, hashErr)
			failed = true
		} else {
			record.BundleCDHash = hash
			state.Apps[n] = record
			if err := writeAppState(filepath.Join(dir, "apps.json"), state); err != nil {
				fmt.Fprintf(os.Stderr, "%s: cannot save CDHash to Nix record: %v\n", n, err)
				failed = true
				continue
			}
			fmt.Printf("Restored %s  %s\n", record.displayName(), record.BundleVersion)
			console.Debugf("  Archive: %s\n", record.StorePath)
		}
	}
	if failed {
		return 1
	}
	return 0
}
func installApp(name string, local ...SavedApp) int {
	if isDirectAppSource(name) {
		return installDirectApp(name, local...)
	}
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "app management is available only on Apple Silicon macOS")
		return 1
	}
	catalog, err := LoadCatalog()
	if err != nil {
		console.Error("cannot read app definitions", err)
		return 1
	}
	d, ok := catalog[name]
	if !ok {
		return installCaskApp(name, local...)
	}
	if err := d.validate(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: not installing because it is unverified: %v\n", name, err)
		return 1
	}
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		console.Error("cannot inspect the app directories", err)
		return 1
	}
	unlock, err := lockApps(dir)
	if err != nil {
		console.Error("cannot start the app operation", err)
		return 1
	}
	defer unlock()
	if err := refusePendingAppRestore(dir); err != nil {
		console.Error("cannot continue while an app restore is pending", err)
		return 1
	}
	state, err := readAppState(filepath.Join(dir, "apps.json"))
	if err != nil {
		console.Error("cannot read app records", err)
		return 1
	}
	if err := state.checkSavedApps(name, filepath.Join(dest, d.BundleName), d.BundleID, local); err != nil {
		console.Error("Cannot install "+name, err)
		return 1
	}
	if rec, exists := state.Apps[name]; exists {
		if rec.Placement == "external" {
			fmt.Fprintf(os.Stderr, "%s: already tracked as an external app. Use `mug app restore %s` to verify its DMG.\n", name, name)
			return 1
		}
		if _, err := os.Lstat(rec.InstalledPath); err == nil {
			fmt.Fprintf(os.Stderr, "%s: managed app is already on disk. It will not be overwritten automatically.\n", name)
			return 1
		} else if !errors.Is(err, os.ErrNotExist) {
			console.Error("cannot inspect the install location", err)
			return 1
		}
		return syncAppRecords(name, dir, roots, dest, state)
	}
	for key, existing := range state.Apps {
		if existing.BundleID == d.BundleID || existing.BundleName == d.BundleName || filepath.Clean(existing.InstalledPath) == filepath.Join(dest, d.BundleName) {
			fmt.Fprintf(os.Stderr, "%s: conflicts with managed app %s. The existing record is unchanged.\n", name, key)
			return 1
		}
	}
	if _, err := os.Lstat(filepath.Join(dest, d.BundleName)); err == nil {
		fmt.Fprintln(os.Stderr, "Install path already exists. Refusing to overwrite it.")
		return 1
	} else if !errors.Is(err, os.ErrNotExist) {
		console.Error("cannot inspect the install location", err)
		return 1
	}
	if err := ensureImportAppStopped(d.BundleID); err != nil {
		console.Error("cannot install a catalog app while its running state is unknown or active", err)
		return 1
	}
	var rec Record
	if d.FeedURL == "" {
		rec, err = fetchAndPinApp(dir, roots, d)
	} else {
		source, prepareErr := prepareCatalogSource(d, nil)
		if prepareErr != nil {
			console.Error("cannot resolve a verified catalog release", prepareErr)
			return 1
		}
		defer source.cleanup()
		d = appDistributionFromRecord(source.record)
		rec, err = pinVerifiedAppDMG(dir, roots, d, source.dmg)
	}
	if err != nil {
		console.Error("cannot verify and pin app DMG", err)
		return 1
	}
	rec.InstalledPath, rec.SourceKind = filepath.Join(dest, d.BundleName), "catalog"
	rec.BundleCDHash, rec.BundleDigest, err = inspectPinnedApp(rec)
	if err != nil {
		removeOwnedAppRoot(roots, rec)
		console.Error("cannot verify the pinned app bundle", err)
		return 1
	}
	statePath := filepath.Join(dir, "apps.json")
	state.Apps[name] = rec
	if err := writeAppState(statePath, state); err != nil {
		removeOwnedAppRoot(roots, rec)
		console.Error("cannot save Nix record", err)
		return 1
	}
	if err := materializeApp(rec, roots, dest); err != nil {
		console.Error("cannot install app", err)
		if rollbackErr := rollbackUnverifiedAppInstall(statePath, roots, rec, writeAppState); rollbackErr != nil {
			console.Error("cannot roll back the catalog app record and root", rollbackErr)
		}
		return 1
	}
	if _, err := verifiedInstalledCDHash(rec); err != nil {
		console.Error("cannot verify the installed catalog app", err)
		if rollbackErr := rollbackUnverifiedAppInstall(statePath, roots, rec, writeAppState); rollbackErr != nil {
			console.Error("cannot roll back the catalog app record and root", rollbackErr)
		}
		reportUnverifiedPublishedApp(rec)
		return 1
	}
	fmt.Printf("Installed %s %s at %s\n", name, d.Version, rec.InstalledPath)
	return 0
}
