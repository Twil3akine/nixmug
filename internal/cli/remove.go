package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nixmug/internal/console"
)

func removeOptions(args []string) (names []string, preview, invalid bool) {
	for _, arg := range args {
		switch {
		case arg == "--dry-run" && !preview:
			preview = true
		case !validTarget(arg):
			return nil, false, true
		default:
			names = append(names, arg)
		}
	}
	return names, preview, len(names) == 0
}

func removePackages(args []string) int {
	names, preview, invalid := removeOptions(args)
	if invalid {
		return console.UsageError("usage: mug remove NAME... [--dry-run]")
	}
	paths, unlock, state, code := openPackages(preview)
	if code != 0 {
		return code
	}
	defer unlock()
	return removeSelected(paths, state, names, preview)
}

func checkRemoval(paths userPaths, state lockState, name string, preview bool) error {
	old := state.Packages[name]
	if err := verifyPackageRoot(paths, name, old); err != nil {
		return err
	}
	if old.Previous != nil {
		if err := verifyPackageRoot(paths, name, packageRecordFromVersion(old, *old.Previous)); err != nil {
			return err
		}
	}
	if m := old.Migration; m != nil {
		needed, err := needsMigrationRestore(*m, os.Geteuid())
		if err != nil {
			return fmt.Errorf("Cannot safely restore the original npm link: %w", err)
		}
		if preview && needed {
			fmt.Printf("  Restore npm link  %s\n", m.Path)
		}
	}
	if paths.config != nil && paths.config.checkRecord(name, old) == nil {
		updated := cloneState(state)
		delete(updated.Packages, name)
		next, err := paths.config.packageEdit(name, updated)
		if err != nil {
			return err
		}
		if preview && next != paths.config {
			fmt.Printf("  Remove declaration  %s\n", name)
		}
	}
	if preview {
		var links []string
		for _, cmd := range old.Commands {
			path := filepath.Join(paths.BinDir, cmd)
			dst, err := os.Readlink(path)
			if err == nil && dst == commandTarget(paths, name, old, cmd) {
				links = append(links, cmd)
			} else if !os.IsNotExist(err) {
				fmt.Printf("  Keep external file  %s\n", path)
			}
		}
		fmt.Printf("  Would remove %s (%s) and release its Nix roots. Commands: %s\n", name, old.listVersion(), strings.Join(links, ", "))
	}
	return nil
}

func removeSelected(paths userPaths, state lockState, targets []string, preview bool) int {
	valid, err := resolvePackages(state, targets)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println(paths.scope())
	for _, name := range valid {
		if err := checkRemoval(paths, state, name, preview); err != nil {
			console.Error("Cannot remove "+name, err)
			return 1
		}
	}
	if preview {
		fmt.Println("Preview only. No changes made.")
		return 0
	}
	failed := false
	var retryNames []string
	for _, name := range valid {
		old := state.Packages[name]
		if err := verifyPackageRoot(paths, name, old); err != nil {
			console.Error("Could not verify the GC root for "+name, err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		restored := false
		if old.Migration != nil {
			var err error
			restored, err = ensureMigrationSourceRestored(*old.Migration, os.Geteuid())
			if err != nil {
				console.Error("Cannot safely restore the original npm link for "+name, err)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
		}
		undoRestore := func() {
			if restored {
				if err := removeMigrationSource(*old.Migration, os.Geteuid()); err != nil {
					console.Error("Could not undo restoration of the npm link for "+name, err)
				}
			}
		}
		rollback, err := applyPackageLinks(paths, name, &old, packageRecord{}, true)
		if err != nil {
			undoRestore()
			console.Error("Could not remove the published commands for "+name, err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		updated := cloneState(state)
		delete(updated.Packages, name)
		savePaths := paths
		if paths.config.checkRecord(name, old) != nil {
			// An edited declaration requests a replacement on the next sync.
			savePaths.config = nil
		}
		if err := savePackageChange(savePaths, updated, name); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				console.Error("Failed to roll back command links", rollbackErr)
				if restored {
					fmt.Fprintf(os.Stderr, "Kept the restored npm link at %s for recovery.\n", old.Migration.Path)
				}
			} else {
				undoRestore()
			}
			console.Error("Could not save user state", err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		state = updated
		cleanupFailed := false
		if err := forgetRoot(paths, old.Root, old.Output); err != nil {
			reportRootCleanupFailure(paths, name, old, err)
			failed = true
			cleanupFailed = true
		}
		if old.Previous != nil {
			previous := packageRecordFromVersion(old, *old.Previous)
			if err := forgetRoot(paths, previous.Root, previous.Output); err != nil {
				reportRootCleanupFailure(paths, name, previous, err)
				failed = true
				cleanupFailed = true
			}
		}
		if !cleanupFailed {
			fmt.Printf("%s removed\n", name)
		}
	}
	paths.reportRetry("remove", retryNames)
	return exitCode(failed)
}
