package cli

import (
	"fmt"
	"os"

	"nixmug/internal/console"
)

func removePackages(names []string) int {
	if len(names) == 0 {
		return console.UsageError("remove requires at least one package name")
	}
	valid, failed := uniqueValidNames(names)
	if len(valid) == 0 {
		return 1
	}
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()
	return removeSelected(paths, state, valid, failed)
}

func removeSelected(paths userPaths, state lockState, valid []string, failed bool) int {
	var retryNames []string
	for _, name := range valid {
		old, exists := state.Packages[name]
		if !exists {
			fmt.Fprintf(os.Stderr, "Package is not installed: %s\n", name)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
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
