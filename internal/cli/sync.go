package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/nix"
)

func syncPackages() int {
	fmt.Println("Managed app state (read-only, sync preserves installed apps):")
	macapp.Audit()
	fmt.Println("Nix CLI package sync:")
	if err := nix.Require(); err != nil {
		console.Error("Nix is required. Install Nix and try again. No changes were made.", err)
		return 1
	}
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()
	failed := false
	failedPackages := false
	for _, name := range sortedNames(state.Packages) {
		record := state.Packages[name]
		if err := verifyPackageRoot(paths, name, record); err != nil {
			console.Error("Could not verify the GC root for "+name, err)
			failed = true
			failedPackages = true
			continue
		}
		if err := diagnosePath(paths, record.Commands); err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", err)
		}
		rootName, err := uniqueRootName(paths, name, record.Revision)
		if err != nil {
			console.Error("Could not create a GC root name for "+name, err)
			failed = true
			failedPackages = true
			continue
		}
		newRecord, err := buildPackageAtAttribute(paths, name, packageAttribute(name, record), record.Revision, rootName, record.Output)
		if err != nil {
			console.Error("Failed to build "+name, err)
			failed = true
			failedPackages = true
			continue
		}
		newRecord.NixpkgsRef = record.NixpkgsRef
		newRecord.Attribute = record.Attribute
		newRecord.VersionSpec = record.VersionSpec
		newRecord.ResolvedVersion = record.ResolvedVersion
		newRecord.MainProgram = record.MainProgram
		newRecord.Previous = record.Previous
		newRecord.PackageName = record.PackageName
		newRecord.Alias = record.Alias
		if record.Alias != "" {
			if !slices.Contains(newRecord.Commands, record.MainProgram) {
				console.Error("Could not verify the main command for "+name, errors.New("Alias publication was canceled"))
				failed = true
				failedPackages = true
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
				continue
			}
			newRecord.Commands = append([]string(nil), record.Commands...)
		}
		newRecord.Migration = record.Migration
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
		fmt.Printf("%s rebuilt (%s)\n", name, shortRevision(record.Revision))
		if err := forgetRoot(paths, record.Root, record.Output); err != nil {
			reportRootCleanupFailure(paths, name, record, err)
			failed = true
		}
	}
	if len(state.Packages) == 0 {
		fmt.Println("No packages to rebuild")
	}
	if failedPackages {
		reportRetry("sync", nil)
	}
	return exitCode(failed)
}
