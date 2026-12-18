package macapp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/userdir"
)

type appRestoreJournal struct {
	Version      int    `json:"version"`
	Name         string `json:"name"`
	Phase        string `json:"phase"`
	TargetPath   string `json:"target_path"`
	StagingDir   string `json:"staging_dir"`
	StagingPath  string `json:"staging_path"`
	Before       Record `json:"before"`
	After        Record `json:"after"`
	BeforeCDHash string `json:"before_cdhash"`
	BeforeDigest string `json:"before_digest"`
	AfterCDHash  string `json:"after_cdhash"`
	AfterDigest  string `json:"after_digest"`
}

var appRestoreJournalWriter = writeAppRestoreJournal
var appRestoreJournalRemover = removeAppRestoreJournal
var appRestoreDirectoryRemover = os.RemoveAll
var appRestoreDMGVerifier = verifyDMGIdentity
var appRestorePin = ensureAppPinned

func confirmAppRestore() bool {
	fmt.Print("Type yes to replace the app: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return err == nil && strings.TrimSpace(line) == "yes"
}

func appRestoreJournalPath(dir, name string) string {
	return filepath.Join(dir, "restore-"+name+".json")
}

func refusePendingAppRestore(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "restore-") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, statErr := os.Lstat(path)
		if statErr != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
			return fmt.Errorf("cannot safely inspect restore journal %s. The journal and both bundles were preserved for manual recovery", entry.Name())
		}
		return fmt.Errorf("restore journal %s remains. The journal and both bundles were preserved for manual recovery", entry.Name())
	}
	return nil
}

func writeAppRestoreJournal(path string, journal appRestoreJournal) error {
	data, err := json.MarshalIndent(journal, "", "  ")
	if err != nil {
		return err
	}
	if journal.Phase == "prepared" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		if _, err := f.Write(append(data, '\n')); err != nil {
			f.Close()
			return err
		}
		if err := f.Sync(); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		dir, err := os.Open(filepath.Dir(path))
		if err != nil {
			return err
		}
		defer dir.Close()
		return dir.Sync()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".restore-journal-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func removeAppRestoreJournal(path string) error {
	if err := os.Remove(path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// Check the installed bundle and ask before taking the mutation lock.
func confirmManagedRestore(name string, current, selected Record, previous bool) int {
	if _, err := os.Lstat(current.InstalledPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "%s: app is missing from the install path. Run `mug app sync %s` to restore the missing version.\n", name, name)
		} else {
			console.Error("cannot inspect the install location", err)
		}
		return 1
	}
	info, err := os.Lstat(current.InstalledPath)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		fmt.Fprintln(os.Stderr, "the install path is not a regular managed .app. It will not be replaced.")
		return 1
	}
	if err := rejectEscapingSymlinks(current.InstalledPath); err != nil {
		console.Error("cannot safely inspect links in the installed bundle", err)
		return 1
	}
	running, err := appRunningCode(current.BundleID)
	if err != nil || running.Found {
		if err != nil {
			console.Error("restore stopped because the running state of the app is unknown", err)
		} else {
			fmt.Fprintf(os.Stderr, "restore aborted because PID %d is running\n", running.PID)
		}
		return 1
	}
	_, diskStatus := appDiskInspector(current.InstalledPath, current)
	if !strings.HasPrefix(diskStatus, "matches Nix record") {
		fmt.Fprintf(os.Stderr, "%s: the current app does not match its Nix record (%s). The existing app will not be replaced.\n", name, diskStatus)
		if !current.AdHoc {
			fmt.Fprintf(os.Stderr, "\tAction: Verify and adopt the self-updated version with `mug app adopt %s`, then run `mug app restore %s --previous`.\n", name, name)
		}
		return 1
	}
	if !previous {
		fmt.Printf("%s  %s  Matches the recovery copy. No changes were made.\n", current.displayName(), current.BundleVersion)
		console.Debugf("  Release: %s  Build: %s\n", current.Version, current.BundleBuild)
		return 0
	}

	fmt.Printf("App: %s\nCurrent version: %s (%s build %s)\nRestore version: %s (%s build %s)\nApp data and other paths will not be changed. Only the existing bundle will be switched after confirmation.\n", name, current.Version, current.BundleVersion, current.BundleBuild, selected.Version, selected.BundleVersion, selected.BundleBuild)
	if source := appSourceSummary(current); source != "" {
		fmt.Printf("Current version source: %s\n", source)
	}
	if source := appSourceSummary(selected); source != "" {
		fmt.Printf("Restore version source: %s\n", source)
	}
	if !appRestoreConfirm() {
		fmt.Fprintln(os.Stderr, "Confirmation declined. No changes were made.")
		return 1
	}
	return 0
}

// The caller holds the app lock. A re-fetched DMG can have a different
// Nix store name even though its content and restore slot are unchanged.
func verifyRestoreInput(dir, roots string, state appState, name string, generation int) (Record, string, string, error) {
	current := state.Apps[name]
	slot := &current
	for i := 0; i < generation; i++ {
		if slot.Previous == nil {
			return Record{}, "", "", errors.New("no such recovery generation")
		}
		next := *slot.Previous
		slot.Previous = &next
		slot = &next
	}
	target := *slot
	pin, err := appRestorePin(dir, roots, target)
	if err != nil {
		return Record{}, "", "", err
	}
	changed := target.StorePath != pin.StorePath
	target.StorePath = pin.StorePath
	hash, digest, err := inspectPinnedApp(target)
	if err == nil && current.Placement == "external" && (!strings.EqualFold(hash, target.BundleCDHash) || digest != target.BundleDigest) {
		err = errors.New("the app in the pinned DMG does not match the external app record")
	}
	if changed {
		if err == nil {
			*slot = target
			state.Apps[name] = current
			err = appRestoreStateWriter(filepath.Join(dir, "apps.json"), state)
		}
		if err != nil {
			removeOwnedAppRoot(roots, target)
		}
	}
	return target, hash, digest, err
}

func restoreApp(name string, generation int) int {
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "App restore requires Apple Silicon macOS with cgo")
		return 1
	}
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		console.Error("cannot inspect the app directories", err)
		return 1
	}
	if err := refusePendingAppRestore(dir); err != nil {
		console.Error("an app restore is incomplete", err)
		return 1
	}
	statePath := filepath.Join(dir, "apps.json")
	state, err := readAppState(statePath)
	if err != nil {
		console.Error("cannot read app records", err)
		return 1
	}
	current, ok := state.Apps[name]
	archived := !ok
	if archived {
		current, ok = state.Archived[name]
	}
	if !ok {
		fmt.Fprintf(os.Stderr, "%s: no app record exists\n", name)
		return 1
	}
	if err := validateAppRecord(current, roots, dest); err != nil {
		console.Error("cannot verify Nix record", err)
		return 1
	}
	selected := current
	for i := 0; i < generation; i++ {
		if selected.Previous == nil {
			fmt.Fprintf(os.Stderr, "%s: no previous version is available to restore. No changes were made.\n", name)
			return 1
		}
		selected = *selected.Previous
	}
	if archived {
		// Recheck the same image, signature and contents as a normal restore.
		// Archive-only records never authorize publishing or swapping an app.
		if err := verifyPinnedRoot(selected); err != nil {
			console.Error("Cannot verify the saved archive", err)
			return 1
		}
		if _, _, err := inspectPinnedApp(selected); err != nil {
			console.Error("Cannot verify the archived app", err)
			return 1
		}
		fmt.Println("Verified archive:", selected.StorePath)
		return 0
	}
	previous := generation > 0
	if current.Placement != "external" {
		if code := confirmManagedRestore(name, current, selected, previous); code != 0 || !previous {
			return code
		}
	}

	unlock, err := lockApps(dir)
	if err != nil {
		console.Error("cannot start the app operation", err)
		return 1
	}
	defer unlock()
	if err := refusePendingAppRestore(dir); err != nil {
		console.Error("an app restore is incomplete", err)
		return 1
	}
	lockedState, err := readAppState(statePath)
	if err != nil {
		console.Error("cannot recheck Nix record", err)
		return 1
	}
	lockedCurrent, ok := lockedState.Apps[name]
	if !ok || !reflect.DeepEqual(lockedCurrent, current) {
		fmt.Fprintln(os.Stderr, "the Nix record changed during restore. Review it and try again.")
		return 1
	}
	if current.Placement == "external" {
		pinned, _, _, err := verifyRestoreInput(dir, roots, lockedState, name, generation)
		if err != nil {
			console.Error("cannot verify or save the restore DMG for the external .app", err)
			return 1
		}
		if isZipMedia(pinned.StorePath) {
			fmt.Printf("The external .app is unchanged. Reverified restore ZIP: %s\n", pinned.StorePath)
			return 0
		}
		fmt.Printf("The external .app is unchanged. Reverified restore DMG: %s\n", pinned.StorePath)
		fmt.Printf("To inspect its contents manually: hdiutil attach -readonly %s\n", pinned.StorePath)
		return 0
	}
	if err := verifyStoppedAndMatching(current); err != nil {
		console.Error("restore stopped because app state changed after confirmation", err)
		return 1
	}

	currentPinned, currentHash, currentDigest, err := verifyRestoreInput(dir, roots, lockedState, name, 0)
	if err != nil {
		console.Error("cannot reverify the Nix input for the current version", err)
		return 1
	}
	selectedPinned, selectedHash, selectedDigest, err := verifyRestoreInput(dir, roots, lockedState, name, generation)
	if err != nil {
		console.Error("cannot reverify the Nix input for the previous version", err)
		return 1
	}
	diskHash, diskDigest, err := appBundleInspector(current.InstalledPath, currentPinned)
	if err != nil || !strings.EqualFold(diskHash, currentHash) || diskDigest != currentDigest {
		fmt.Fprintln(os.Stderr, "the installed app does not exactly match the current Nix input. Adopt a self-updated version with `mug app adopt` before restoring. The existing app is unchanged.")
		return 1
	}

	if err := userdir.EnsureChain(os.Getenv("HOME"), dest, 0700); err != nil {
		console.Error("cannot inspect app destination", err)
		return 1
	}
	stagingDir, err := os.MkdirTemp(dest, ".nixmug-restore-"+name+"-")
	if err != nil {
		console.Error("cannot prepare restore staging directory", err)
		return 1
	}
	stagePath := filepath.Join(stagingDir, selectedPinned.BundleName)
	before := currentPinned
	before.InstalledPath, before.BundleCDHash, before.BundleDigest = current.InstalledPath, currentHash, currentDigest
	after := selectedPinned
	after.InstalledPath, after.BundleCDHash, after.BundleDigest = current.InstalledPath, selectedHash, selectedDigest
	after.Previous = before.historyExcept(after.DMGSHA256)
	journalPath := appRestoreJournalPath(dir, name)
	journal := appRestoreJournal{Version: 1, Name: name, Phase: "prepared", TargetPath: current.InstalledPath, StagingDir: stagingDir, StagingPath: stagePath, Before: before, After: after, BeforeCDHash: currentHash, BeforeDigest: currentDigest, AfterCDHash: selectedHash, AfterDigest: selectedDigest}
	if err := appRestoreJournalWriter(journalPath, journal); err != nil {
		if cleanupErr := appRestoreDirectoryRemover(stagingDir); cleanupErr != nil {
			fmt.Fprintf(os.Stderr, "could not save restore journal or remove empty staging directory: %v, %v\n", err, cleanupErr)
		} else if _, journalErr := os.Lstat(journalPath); journalErr == nil {
			fmt.Fprintf(os.Stderr, "could not confirm that the restore journal was saved. The journal remains. The app is unchanged. Inspect the journal manually: %v\n", err)
		} else {
			console.Error("cannot save restore journal", err)
		}
		return 1
	}
	preSwapCleanup := func(cause error) int {
		if cleanupErr := appRestoreDirectoryRemover(stagingDir); cleanupErr != nil {
			fmt.Fprintf(os.Stderr, "%s: %v. Staging directory and journal were preserved for manual recovery: %v\n", name, cause, cleanupErr)
			return 1
		}
		if removeErr := appRestoreJournalRemover(journalPath); removeErr != nil {
			fmt.Fprintf(os.Stderr, "%s: %v. Could not remove journal. Manual recovery is required: %v\n", name, cause, removeErr)
			return 1
		}
		fmt.Fprintf(os.Stderr, "%s: %v. The existing app is unchanged.\n", name, cause)
		return 1
	}
	if err := appRestoreMaterializer(selectedPinned, roots, dest, stagePath); err != nil {
		return preSwapCleanup(fmt.Errorf("cannot verify or stage previous version: %w", err))
	}
	stageHash, stageDigest, err := appBundleInspector(stagePath, selectedPinned)
	if err != nil || !strings.EqualFold(stageHash, selectedHash) || stageDigest != selectedDigest {
		return preSwapCleanup(errors.New("staged bundle does not match the verified previous version"))
	}
	if err := verifyStoppedAndMatching(current); err != nil {
		return preSwapCleanup(fmt.Errorf("current version changed immediately before installation: %w", err))
	}
	checkHash, checkDigest, err := appBundleInspector(current.InstalledPath, currentPinned)
	if err != nil || !strings.EqualFold(checkHash, currentHash) || checkDigest != currentDigest {
		return preSwapCleanup(errors.New("current version changed immediately before installation"))
	}
	if err := appBundleSwap(stagePath, current.InstalledPath); err != nil {
		stillOldHash, stillOldDigest, oldErr := appBundleInspector(current.InstalledPath, currentPinned)
		stillStageHash, stillStageDigest, stageErr := appBundleInspector(stagePath, selectedPinned)
		if oldErr == nil && stageErr == nil && strings.EqualFold(stillOldHash, currentHash) && stillOldDigest == currentDigest && strings.EqualFold(stillStageHash, selectedHash) && stillStageDigest == selectedDigest {
			return preSwapCleanup(fmt.Errorf("safe swap on the same volume failed: %w", err))
		}
		fmt.Fprintf(os.Stderr, "%s: swap outcome is unknown. Both bundles and the journal were preserved for manual recovery: %v\n", name, err)
		return 1
	}
	if err := verifySwappedRestore(journal); err != nil {
		return rollbackRestore(journalPath, journal, err)
	}
	journal.Phase = "swapped"
	if err := appRestoreJournalWriter(journalPath, journal); err != nil {
		return rollbackRestore(journalPath, journal, fmt.Errorf("cannot update journal after swap: %w", err))
	}
	if run, runErr := appRunningCode(current.BundleID); runErr != nil || run.Found {
		fmt.Fprintf(os.Stderr, "%s: running state changed immediately after swap. Both bundles and the restore journal were preserved. Inspect manually after the app exits.\n", name)
		return 1
	}
	if err := verifySwappedRestore(journal); err != nil {
		return rollbackRestore(journalPath, journal, fmt.Errorf("bundle recheck failed immediately before saving the Nix record: %w", err))
	}
	lockedState.Apps[name] = after
	if err := appRestoreStateWriter(statePath, lockedState); err != nil {
		return rollbackRestore(journalPath, journal, fmt.Errorf("cannot save Nix record: %w", err))
	}
	if run, runErr := appRunningCode(current.BundleID); runErr != nil || run.Found {
		fmt.Fprintf(os.Stderr, "%s: running state changed after the Nix record was updated. The new record, both bundles, and restore journal were preserved. Inspect manually after the app exits.\n", name)
		return 1
	}
	journal.Phase = "committed"
	if err := appRestoreJournalWriter(journalPath, journal); err != nil {
		fmt.Fprintf(os.Stderr, "%s: version switch was recorded, but the restore journal could not be committed. Both bundles and journal were preserved for manual inspection: %v\n", name, err)
		return 1
	}
	if err := verifySwappedRestore(journal); err != nil {
		fmt.Fprintf(os.Stderr, "%s: bundle changed after the switch. Staging directory and restore journal were preserved for manual inspection: %v\n", name, err)
		return 1
	}
	if err := appRestoreDirectoryRemover(stagingDir); err != nil {
		fmt.Fprintf(os.Stderr, "%s: version switch completed, but the old bundle staging directory could not be removed. Journal and staging directory were preserved: %v\n", name, err)
		return 1
	}
	if err := appRestoreJournalRemover(journalPath); err != nil {
		fmt.Fprintf(os.Stderr, "%s: version switch completed, but the journal could not be removed. Inspect it manually: %v\n", name, err)
		return 1
	}
	fmt.Printf("Restored %s  %s. The previous version is still available.\n", after.displayName(), after.BundleVersion)
	console.Debugf("  Release: %s  Build: %s\n", after.Version, after.BundleBuild)
	return 0
}

func verifyStoppedAndMatching(rec Record) error {
	running, err := appRunningCode(rec.BundleID)
	if err != nil {
		return err
	}
	if running.Found {
		return fmt.Errorf("app is running (PID %d)", running.PID)
	}
	_, status := appDiskInspector(rec.InstalledPath, rec)
	if !strings.HasPrefix(status, "matches Nix record") {
		return fmt.Errorf("installed app does not match the Nix record: %s", status)
	}
	return nil
}

func inspectPinnedApp(rec Record) (string, string, error) {
	if !filepath.IsAbs(rec.StorePath) || !strings.HasPrefix(filepath.Clean(rec.StorePath), "/nix/store/") {
		return "", "", errors.New("invalid Nix store path")
	}
	d := appDistributionFromRecord(rec)
	if err := appRestoreDMGVerifier(rec.StorePath, d); err != nil {
		return "", "", fmt.Errorf("pinned DMG does not match the Nix record: %w", err)
	}
	hash, digest, err := appCandidateInspector(rec.StorePath, rec)
	if err != nil {
		return "", "", err
	}
	if rec.BundleCDHash != "" && !strings.EqualFold(hash, rec.BundleCDHash) {
		return "", "", errors.New("CDHash in Nix DMG does not match the Nix record")
	}
	if rec.BundleDigest != "" && digest != rec.BundleDigest {
		return "", "", errors.New("bundle contents in Nix DMG do not match the Nix record")
	}
	return hash, digest, nil
}

func verifySwappedRestore(j appRestoreJournal) error {
	h, d, err := appBundleInspector(j.TargetPath, j.After)
	if err != nil || !strings.EqualFold(h, j.AfterCDHash) || d != j.AfterDigest {
		return errors.New("installed path does not match the verified restore version")
	}
	h, d, err = appBundleInspector(j.StagingPath, j.Before)
	if err != nil || !strings.EqualFold(h, j.BeforeCDHash) || d != j.BeforeDigest {
		return errors.New("staged bundle does not match the current version")
	}
	return nil
}

func rollbackRestore(journalPath string, journal appRestoreJournal, cause error) int {
	// Never swap blindly: a self-updater or outside actor may have changed either path.
	if running, err := appRunningCode(journal.Before.BundleID); err != nil || running.Found {
		fmt.Fprintf(os.Stderr, "%s: %v. Skipping reverse swap because running state is unknown or the app is running. Both bundles and the restore journal were preserved for manual recovery.\n", journal.Name, cause)
		return 1
	}
	if err := verifySwappedRestore(journal); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v. Pre-swap verification failed. Both bundles and the journal were preserved for manual recovery: %v\n", journal.Name, cause, err)
		return 1
	}
	if err := appBundleSwap(journal.StagingPath, journal.TargetPath); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v. Reverse swap failed. Both bundles and the restore journal were preserved for manual recovery: %v\n", journal.Name, cause, err)
		return 1
	}
	oldHash, oldDigest, oldErr := appBundleInspector(journal.TargetPath, journal.Before)
	newHash, newDigest, newErr := appBundleInspector(journal.StagingPath, journal.After)
	if oldErr != nil || newErr != nil || !strings.EqualFold(oldHash, journal.BeforeCDHash) || oldDigest != journal.BeforeDigest || !strings.EqualFold(newHash, journal.AfterCDHash) || newDigest != journal.AfterDigest {
		fmt.Fprintf(os.Stderr, "%s: post-swap verification failed. Both bundles and the restore journal were preserved for manual recovery.\n", journal.Name)
		return 1
	}
	if err := appRestoreDirectoryRemover(journal.StagingDir); err != nil {
		fmt.Fprintf(os.Stderr, "%s: restored the original version, but could not remove the staging directory. Journal and staging directory were preserved: %v\n", journal.Name, err)
		return 1
	}
	if err := appRestoreJournalRemover(journalPath); err != nil {
		fmt.Fprintf(os.Stderr, "%s: restored the original version, but could not remove the journal. Inspect it manually: %v\n", journal.Name, err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "%s: %v. Reverse swap restored the original version. The existing Nix record is unchanged.\n", journal.Name, cause)
	return 1
}
