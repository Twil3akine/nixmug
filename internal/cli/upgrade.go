package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"nixmug/internal/console"
	"nixmug/internal/nix"
	"nixmug/internal/versions"
)

func upgrade(names []string) int {
	all := len(names) == 0
	toValidate := names
	if len(names) > 0 {
		for _, name := range names {
			if name == "--all" {
				if len(names) != 1 {
					return console.UsageError("--all cannot be used with package names")
				}
				all = true
				toValidate = nil
			}
		}
	}
	valid, failed := uniqueValidNames(toValidate)
	retryNames := make([]string, 0)
	if all {
		valid = nil
	}
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()
	targets := valid
	if all {
		targets = sortedNames(state.Packages)
	}
	known := make([]string, 0, len(targets))
	updateTargets := make([]string, 0, len(targets))
	for _, name := range targets {
		record, exists := state.Packages[name]
		if !exists {
			fmt.Fprintf(os.Stderr, "Package is not installed: %s\n", name)
			failed = true
			continue
		}
		known = append(known, name)
		condition, err := packageRecordCondition(name, record)
		if err != nil {
			console.Error("Could not read the version specification for "+name, err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		if condition.Kind == versionConditionExact {
			fmt.Printf("%s is pinned to version %s. Skipping upgrade\n", name, record.ResolvedVersion)
			continue
		}
		updateTargets = append(updateTargets, name)
	}
	if len(updateTargets) == 0 {
		if !failed && all {
			fmt.Println("No packages to upgrade")
		}
		return exitCode(failed)
	}
	if err := nix.Require(); err != nil {
		console.Error("Nix is required. Install Nix and try again. No changes were made.", err)
		return 1
	}
	latestByRef := make(map[string]string)
	latestErrors := make(map[string]error)
	for _, name := range updateTargets {
		ref := packageNixpkgsRef(state.Packages[name])
		if _, checked := latestByRef[ref]; checked {
			continue
		}
		if _, checked := latestErrors[ref]; checked {
			continue
		}
		latest, latestErr := nix.LatestRevisionForRef(ref)
		if latestErr != nil {
			latestErrors[ref] = latestErr
		} else {
			latestByRef[ref] = latest
		}
	}
	for _, name := range updateTargets {
		old := state.Packages[name]
		ref := packageNixpkgsRef(old)
		latest, latestOK := latestByRef[ref]
		if !latestOK {
			console.Error("Could not check the nixpkgs branch for "+name, latestErrors[ref])
			printManagedPackagePathStatus(paths, state, name)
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
		if err := diagnosePath(paths, old.Commands); err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", err)
		}
		if old.Revision == latest {
			if err := ensurePackageLinks(paths, name, old); err != nil {
				console.Error("Could not verify commands for "+name, err)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
			fmt.Printf("%s is up to date (%s)\n", name, shortRevision(old.Revision))
			continue
		}
		condition, err := packageRecordCondition(name, old)
		if err != nil {
			console.Error("Could not read the version specification for "+name, err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		var newRecord packageRecord
		if condition.Kind == versionConditionNone {
			rootName, rootErr := uniqueRootName(paths, name, latest)
			if rootErr != nil {
				err = rootErr
			} else {
				newRecord, err = buildPackageAt(paths, name, latest, rootName, "")
			}
		} else {
			var resolved resolvedPackageVersion
			binary, binaryErr := nix.Locate()
			if binaryErr != nil {
				err = binaryErr
			} else {
				resolved, err = resolvePackageVersion(context.Background(), binary, latest, condition)
			}
			if err == nil && condition.Kind == versionConditionMajor && old.ResolvedVersion != "" {
				var compared int
				compared, err = versions.CompareSemver(resolved.Version, old.ResolvedVersion)
				if err == nil && compared < 0 {
					err = fmt.Errorf("Upgrade candidate %s is older than the current version %s. NixMug will not downgrade it", resolved.Version, old.ResolvedVersion)
				}
			}
			if err == nil {
				newRecord, err = buildResolvedPackage(paths, name, resolved)
			}
		}
		if err != nil {
			console.Error("Failed to upgrade "+name, err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		newRecord.NixpkgsRef = old.NixpkgsRef
		newRecord.Migration = old.Migration
		newRecord.PackageName = old.PackageName
		newRecord.Alias = old.Alias
		if old.Alias != "" {
			if !slices.Contains(newRecord.Commands, old.MainProgram) {
				console.Error("Could not verify the main command for "+name, errors.New("Alias publication was canceled"))
				failed = true
				retryNames = append(retryNames, name)
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
				continue
			}
			newRecord.Commands = append([]string(nil), old.Commands...)
		}
		if condition.Kind == versionConditionNone {
			newRecord.Attribute = old.Attribute
			newRecord.VersionSpec = old.VersionSpec
			newRecord.ResolvedVersion = old.ResolvedVersion
			newRecord.MainProgram = old.MainProgram
		}
		oldVersion, oldKnown, oldVersionErr := evalPackageVersion(context.Background(), "nix", old.Revision, packageAttribute(name, old))
		newVersion, newKnown, newVersionErr := evalPackageVersion(context.Background(), "nix", newRecord.Revision, packageAttribute(name, newRecord))
		if oldVersionErr == nil && newVersionErr == nil && oldKnown && newKnown {
			if compared, compareErr := versions.CompareSemver(newVersion, oldVersion); compareErr == nil && compared < 0 {
				console.Error("Upgrade canceled for "+name, fmt.Errorf("Upgrade candidate %s is older than the current version %s. NixMug will not downgrade it. Only an explicit rollback can restore an earlier version.", newVersion, oldVersion))
				failed = true
				retryNames = append(retryNames, name)
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
				continue
			}
		}
		sameVersion := samePackageVersion(old, newRecord)
		if oldVersionErr == nil && newVersionErr == nil && oldKnown && newKnown {
			sameVersion = oldVersion == newVersion
		}
		newRecord.Previous = old.Previous
		if !sameVersion {
			newRecord.Previous = versionRecordFrom(old)
		}
		commands := newRecord.Commands
		var conflictErr error
		if old.Migration != nil {
			conflictErr = checkMigratedPackageUpgrade(paths, name, old, commands, state)
		} else {
			conflictErr = checkPackageConflicts(paths, name, commands, state)
		}
		if conflictErr != nil {
			console.Error("Upgrade canceled for "+name, conflictErr)
			failed = true
			retryNames = append(retryNames, name)
			_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			continue
		}
		rollback, err := applyPackageLinks(paths, name, &old, newRecord, false)
		if err != nil {
			console.Error("Upgrade canceled for "+name, err)
			failed = true
			retryNames = append(retryNames, name)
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
			_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			continue
		}
		state = updated
		if old.Output == newRecord.Output {
			fmt.Printf("%s executable is unchanged. NixMug refreshed the nixpkgs revision (%s)\n", name, shortRevision(latest))
		} else {
			fmt.Printf("%s upgraded (%s)\n", name, shortRevision(latest))
		}
		if sameVersion {
			if err := forgetRoot(paths, old.Root, old.Output); err != nil {
				reportRootCleanupFailure(paths, name, old, err)
				failed = true
			}
		} else if old.Previous != nil {
			obsolete := packageRecordFromVersion(old, *old.Previous)
			if err := forgetRoot(paths, obsolete.Root, obsolete.Output); err != nil {
				reportRootCleanupFailure(paths, name, obsolete, err)
				failed = true
			}
		}
	}
	reportRetry("upgrade", retryNames)
	for _, name := range known {
		printManagedPackagePathStatus(paths, state, name)
	}
	return exitCode(failed)
}
