package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"nixmug/internal/console"
	"nixmug/internal/nix"
)

func install(names []string) int {
	if len(names) == 0 {
		return console.UsageError("install requires at least one package name")
	}
	requests, parseFailures := parseInstallRequests(names)
	failed := len(parseFailures) != 0
	for _, parseErr := range parseFailures {
		fmt.Fprintf(os.Stderr, "%v\n", parseErr)
	}
	retryNames := make([]string, 0)
	if len(requests) == 0 {
		return 1
	}
	if _, err := nix.Ensure(); err != nil {
		console.Error("Installation stopped because Nix is unavailable", err)
		return 1
	}
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()

	needLatest := false
	for _, request := range requests {
		if _, exists := state.Packages[installIdentity(request)]; !exists {
			needLatest = true
		}
	}
	latest := ""
	var latestErr error
	if needLatest {
		latest, latestErr = nix.LatestRevision()
		if latestErr != nil {
			console.Error("Could not fetch the latest nixpkgs revision", latestErr)
			failed = true
		}
	}

	for _, request := range requests {
		condition := request.Condition
		name := installIdentity(request)
		retry := condition.Name + condition.Requested
		if request.Alias != "" {
			retry += " --as " + request.Alias
		}
		old, exists := state.Packages[name]
		if exists {
			if old.VersionSpec != condition.Requested || old.Alias != request.Alias || (request.Alias != "" && old.PackageName != condition.Name) {
				console.Error(name+" is already managed with different options and was not installed", errors.New("The requested options differ from the existing NixMug record. Remove the current package and try again."))
				failed = true
				retryNames = append(retryNames, retry)
				continue
			}
			if err := verifyPackageRoot(paths, name, old); err != nil {
				console.Error("Could not verify the GC root for "+name, err)
				failed = true
				retryNames = append(retryNames, retry)
				continue
			}
		}
		if !exists && latestErr != nil {
			retryNames = append(retryNames, retry)
			continue
		}
		newRecord := old
		if exists {
			rootPath := packageRootForRecord(paths, old)
			if _, err := os.Lstat(rootPath); errors.Is(err, os.ErrNotExist) {
				newRecord, err = rebuildRecordedPackage(paths, name, old)
				if err != nil {
					console.Error("Failed to build "+name, err)
					failed = true
					retryNames = append(retryNames, retry)
					continue
				}
			} else if err != nil {
				console.Error("Could not verify the GC root for "+name, err)
				failed = true
				retryNames = append(retryNames, retry)
				continue
			}
		} else {
			var buildErr error
			if condition.Kind == versionConditionNone {
				newRecord, buildErr = buildPackage(paths, name, latest)
			} else {
				var resolved resolvedPackageVersion
				binary, binaryErr := nix.Locate()
				if binaryErr != nil {
					buildErr = binaryErr
				} else {
					resolved, buildErr = resolvePackageVersion(context.Background(), binary, latest, condition)
				}
				if buildErr == nil {
					newRecord, buildErr = buildResolvedPackage(paths, name, resolved)
					if buildErr == nil && request.Alias != "" {
						if resolved.MainProgram == "" || resolved.MainProgram == "mug" || resolved.MainProgram == "nixmug" || !slices.Contains(newRecord.Commands, resolved.MainProgram) {
							buildErr = errors.New("Could not register the alias because the package's main command could not be verified")
							_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
						} else {
							newRecord.PackageName = condition.Name
							newRecord.Alias = request.Alias
							newRecord.Commands = []string{request.Alias}
						}
					}
				}
			}
			if buildErr != nil {
				console.Error("Failed to install "+name, buildErr)
				failed = true
				retryNames = append(retryNames, retry)
				continue
			}
		}
		if exists && old.Migration != nil {
			newRecord.Migration = old.Migration
		}
		commands := newRecord.Commands
		if !exists {
			if err := checkPackageConflicts(paths, name, commands, state); err != nil {
				console.Error(name+" was not registered", err)
				printMigrationHints(paths, state, name, commands)
				failed = true
				retryNames = append(retryNames, retry)
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
				continue
			}
		}
		if err := diagnosePath(paths, commands); err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", err)
		}
		rollback, err := applyPackageLinks(paths, name, optionalRecord(old, exists), newRecord, false)
		if err != nil {
			console.Error("Could not publish commands for "+name, err)
			failed = true
			retryNames = append(retryNames, retry)
			if !exists || newRecord.Root != old.Root {
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			}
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
			retryNames = append(retryNames, retry)
			if !exists || newRecord.Root != old.Root {
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			}
			continue
		}
		state = updated
		rev := newRecord.Revision
		if exists {
			fmt.Printf("%s is already installed (%s)\n", name, shortRevision(rev))
		} else {
			fmt.Printf("%s added (%s)\n", name, shortRevision(rev))
		}
	}
	reportRetry("install", retryNames)
	return exitCode(failed)
}

func installIdentity(request installRequest) string {
	if request.Alias != "" {
		return request.Alias
	}
	return request.Condition.Name
}
