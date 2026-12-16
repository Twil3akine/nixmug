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
	retryNames := make([]string, 0)
	if len(valid) == 0 {
		return 1
	}
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()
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
		if old.Migration != nil {
			_, err := ensureMigrationSourceRestored(*old.Migration, os.Geteuid())
			if err != nil {
				console.Error("Cannot safely restore the original npm link for "+name, err)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
		}
		rollback, err := applyPackageLinks(paths, name, &old, packageRecord{}, true)
		if err != nil {
			console.Error("Could not remove the published commands for "+name, err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		updated := cloneState(state)
		delete(updated.Packages, name)
		if err := saveState(paths, updated); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				console.Error("Failed to roll back command links", rollbackErr)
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
	reportRetry("remove", retryNames)
	return exitCode(failed)
}
