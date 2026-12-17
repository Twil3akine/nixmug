package cli

import (
	"fmt"
	"os"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/nix"
)

func syncPackages() int {
	if console.Verbose {
		fmt.Println("Managed app state (read-only, sync preserves installed apps):")
		macapp.Audit()
		fmt.Println("Nix CLI package sync:")
	} else {
		macapp.AuditSummary()
	}
	if err := nix.Require(); err != nil {
		console.Error("Nix is required. No changes were made.", err)
		return 1
	}
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()
	if err := checkUnrecordedLinks(paths, state); err != nil {
		console.Error("Cannot sync", err)
		return 1
	}
	if paths.config != nil {
		return syncConfigured(paths, state, false)
	}
	fmt.Println(paths.scope())
	return rebuildPackages(paths, &state, sortedNames(state.Packages))
}

func rebuildPackages(paths userPaths, current *lockState, targets []string) int {
	state := *current
	failed := false
	failedPackages := false
	for _, name := range targets {
		record := state.Packages[name]
		if err := verifyPackageRoot(paths, name, record); err != nil {
			reportRootFailure(name, err)
			failed = true
			failedPackages = true
			continue
		}
		if err := diagnosePath(paths, record.Commands); err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", err)
		}
		newRecord, err := rebuildRecordedPackage(paths, name, record)
		if err != nil {
			console.Error("Failed to build "+name, err)
			failed = true
			failedPackages = true
			continue
		}
		rollback, err := applyPackageLinks(paths, name, &record, newRecord, false)
		if err != nil {
			console.Error("Could not restore commands for "+name, err)
			failed = true
			failedPackages = true
			_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			continue
		}
		updated := cloneState(state)
		updated.Packages[name] = newRecord
		if err := saveState(paths, updated); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				console.Error("Failed to roll back command links", rollbackErr)
			}
			console.Error("Could not save user state", err)
			failed = true
			failedPackages = true
			_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			continue
		}
		state = updated
		*current = state
		fmt.Printf("✓ %s rebuilt  %s\n", name, newRecord.listVersion())
		console.Debugf("  Revision  %s\n  %s\n", newRecord.Revision, newRecord.Output)
		if err := forgetRoot(paths, record.Root, record.Output); err != nil {
			reportRootCleanupFailure(paths, name, record, err)
			failed = true
		}
	}
	if len(state.Packages) == 0 {
		fmt.Println("No CLI tools yet. Start with mug add ripgrep.")
	}
	if failedPackages {
		paths.reportRetry("sync", nil)
	}
	return exitCode(failed)
}
