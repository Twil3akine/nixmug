package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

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
	valid, failed := validateNames(toValidate, validTarget)
	if failed {
		return 1
	}
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	refresh := all && paths.config != nil && paths.config.refreshAppsOnUpgrade
	code = upgradeSelected(paths, state, valid, all)
	unlock()
	if code == 0 && refresh {
		fmt.Println("Checking app recovery records")
		return appAdoptAll([]string{"--apply"})
	}
	return code
}

func upgradeSelected(paths userPaths, state lockState, valid []string, all bool) int {
	valid, err := resolvePackages(state, valid)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	failed := false
	var retryNames []string
	fmt.Println(paths.scope())
	targets := valid
	if all {
		targets = sortedNames(state.Packages)
	}
	known := make([]string, 0, len(targets))
	updateTargets := make([]string, 0, len(targets))
	for _, name := range targets {
		record := state.Packages[name]
		if err := paths.config.checkRecord(name, record); err != nil {
			console.Error("Cannot upgrade "+name, err)
			failed = true
			continue
		}
		known = append(known, name)
		if record.Source != "" && storePathPattern.MatchString(record.Source) {
			fmt.Printf("%s is pinned. Skipping upgrade.\n", name)
			console.Debugf("  %s\n", record.Output)
			continue
		}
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
		console.Error("Nix is required. No changes were made.", err)
		return 1
	}
	latestByRef := make(map[string]string)
	latestErrors := make(map[string]error)
	for _, name := range updateTargets {
		if state.Packages[name].Source != "" {
			continue
		}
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
		var custom packageRecord
		if old.Source != "" {
			var err error
			custom, err = customRecord(context.Background(), old.Source)
			if err == nil {
				err = customUpgrade(old, custom)
			}
			if err != nil {
				console.Error("Cannot upgrade "+name, err)
				failed = true
				continue
			}
			latest = custom.Revision
		} else if !latestOK {
			console.Error("Could not check updates for "+name, latestErrors[ref])
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		if err := verifyPackageRoot(paths, name, old); err != nil {
			reportRootFailure(name, err)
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
			if console.Verbose {
				fmt.Printf("%s is up to date (%s)\n", name, shortRevision(old.Revision))
			} else {
				fmt.Printf("%s is up to date  %s\n", name, old.listVersion())
			}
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
		if old.Source != "" {
			newRecord, err = buildCustom(paths, name, custom)
		} else if condition.Kind == versionConditionNone {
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
			if !hasAliasTarget(newRecord) {
				console.Error("Could not verify the main command for "+name, errors.New("Alias publication was canceled"))
				failed = true
				retryNames = append(retryNames, name)
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
				continue
			}
			newRecord.Commands = append([]string(nil), old.Commands...)
		}
		if old.Source == "" && condition.Kind == versionConditionNone {
			newRecord.Attribute = old.Attribute
			newRecord.VersionSpec = old.VersionSpec
			newRecord.ResolvedVersion = old.ResolvedVersion
			newRecord.MainProgram = old.MainProgram
		}
		sameVersion := samePackageVersion(old, newRecord)
		if !sameVersion && old.Source == "" && condition.Kind == versionConditionNone {
			sameVersion, err = checkUpgradeVersions(name, old, newRecord)
			if err != nil {
				console.Error("Upgrade canceled for "+name, err)
				failed = true
				retryNames = append(retryNames, name)
				if cleanupErr := forgetRoot(paths, newRecord.Root, newRecord.Output); cleanupErr != nil {
					reportRootCleanupFailure(paths, name, newRecord, cleanupErr)
				}
				continue
			}
		}
		newRecord.Previous = old.Previous
		if !sameVersion {
			newRecord.Previous = cliHistory(old, newRecord)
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
			retryNames = append(retryNames, name)
			_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			continue
		}
		state = updated
		if old.Output == newRecord.Output {
			fmt.Printf("%s executable is unchanged  %s\n", name, old.listVersion())
		} else if sameVersion {
			fmt.Printf("%s switched to a new build of the same version  %s\n", name, newRecord.listVersion())
		} else {
			fmt.Printf("✓ %s upgraded  %s → %s\n", name, old.listVersion(), newRecord.listVersion())
		}
		if console.Verbose {
			fmt.Printf("  Revision  %s → %s\n  %s\n", old.Revision, latest, newRecord.Output)
		}
		if sameVersion {
			if err := forgetRoot(paths, old.Root, old.Output); err != nil {
				reportRootCleanupFailure(paths, name, old, err)
				failed = true
			}
		} else if !releaseExpiredCLI(paths, name, old, newRecord) {
			failed = true
		}
	}
	paths.reportRetry("upgrade", retryNames)
	if console.Verbose && paths.project == nil {
		for _, name := range known {
			printManagedPackagePathStatus(paths, state, name, true)
		}
	}
	return exitCode(failed)
}

// A different store output can be a rebuild of the same version. Verify both
// sides before publishing links or replacing the previous distinct version.
func checkUpgradeVersions(name string, old, next packageRecord) (bool, error) {
	binary, err := nix.Locate()
	if err != nil {
		return false, err
	}
	readVersion := func(record packageRecord) (string, error) {
		version, missing, err := evalNixString(context.Background(), binary, record.Revision, packageAttribute(name, record), "version")
		if err != nil {
			return "", err
		}
		if missing || version == "" {
			console.Debugf("Missing package version at nixpkgs %s\n", record.Revision)
			return "", errors.New("the package has no version information." + console.DetailHint())
		}
		return version, nil
	}
	current, err := readVersion(old)
	if err != nil {
		return false, fmt.Errorf("could not verify the installed version: %w", err)
	}
	candidate, err := readVersion(next)
	if err != nil {
		return false, fmt.Errorf("could not verify the candidate version: %w", err)
	}
	cmp, ok := versions.Compare(candidate, current)
	if !ok {
		return false, fmt.Errorf("cannot safely compare installed version %q with candidate %q", current, candidate)
	}
	if cmp < 0 {
		return false, fmt.Errorf("Upgrade candidate %s is older than the current version %s. NixMug will not downgrade it. Only an explicit rollback can restore an earlier version.", candidate, current)
	}
	return cmp == 0, nil
}
