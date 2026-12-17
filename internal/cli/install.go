package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/nix"
)

func install(names []string) int {
	if len(names) == 0 {
		return console.UsageError("install requires at least one package name")
	}
	requests, parseFailures := parseInstallRequests(names)
	for _, parseErr := range parseFailures {
		fmt.Fprintf(os.Stderr, "%v\n", parseErr)
	}
	if len(parseFailures) != 0 || len(requests) == 0 {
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

	return installRequests(paths, state, requests, false)
}

func installRequests(paths userPaths, state lockState, requests []installRequest, syncing bool) int {
	config := configPath(paths)
	if paths.project != nil {
		config = projectConfig
	}
	failed := false
	var added []string
	if !syncing {
		fmt.Println(paths.scope())
	}
	retryNames := make([]string, 0)
	revisions := map[string]string{}
	failures := map[string]error{}
	for _, request := range requests {
		condition := request.Condition
		name := installIdentity(request)
		retry := condition.Name + condition.Requested
		if request.Alias != "" {
			retry += " --as " + request.Alias
		}
		old, exists := state.Packages[name]
		spec := paths.config.requested(request)
		replace := syncing && exists && spec.canReplace(fromRecord(name, old))
		pin := paths.project.pin(name, spec)
		if pin != nil && exists && !sameProjectRecord(old, *pin) {
			replace = true
		}
		if spec.installRequest != request {
			fmt.Fprintf(os.Stderr, "%s is already configured. Edit %s and preview with %s sync --dry-run.\n", name, config, paths.mug())
			failed = true
			continue
		}
		if exists && !replace && paths.config.checkRecord(name, old) != nil {
			fmt.Fprintf(os.Stderr, "%s conflicts with %s. Review %s sync --dry-run before installing.\n", name, config, paths.mug())
			failed = true
			continue
		}
		if exists {
			if !replace && (old.VersionSpec != condition.Requested || old.Alias != request.Alias || (request.Alias != "" && old.PackageName != condition.Name)) {
				fmt.Fprintf(os.Stderr, "%s is already installed with different options. ", name)
				if paths.project == nil && paths.config == nil {
					fmt.Fprint(os.Stderr, "Run mug config init first. ")
				}
				fmt.Fprintf(os.Stderr, "Edit %s and preview with %s sync --dry-run.\n", config, paths.mug())
				failed = true
				continue
			}
			if err := verifyPackageRoot(paths, name, old); err != nil {
				reportRootFailure(name, err)
				failed = true
				retryNames = append(retryNames, retry)
				continue
			}
		}
		ref := spec.channel
		build := !exists || replace
		if build && pin == nil && spec.source == "" && revisions[ref] == "" && failures[ref] == nil {
			stop := console.WaitNotice("Checking available packages…")
			revisions[ref], failures[ref] = nix.LatestRevisionForRef(ref)
			stop()
			if failures[ref] != nil {
				console.Error("Cannot check for packages", failures[ref])
			}
		}
		latest := revisions[ref]
		if build && pin == nil && failures[ref] != nil {
			failed = true
			retryNames = append(retryNames, retry)
			continue
		}
		newRecord := old
		if !build {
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
				reportRootFailure(name, err)
				failed = true
				retryNames = append(retryNames, retry)
				continue
			}
		} else {
			var buildErr error
			if pin != nil {
				newRecord, buildErr = realizeTransfer(paths, name, *pin, true)
			} else if spec.source != "" {
				newRecord, buildErr = customRecord(context.Background(), spec.source)
				if buildErr == nil {
					newRecord, buildErr = buildCustom(paths, name, newRecord)
				}
			} else if condition.Kind == versionConditionNone && replace {
				var root string
				root, buildErr = uniqueRootName(paths, name, latest)
				if buildErr == nil {
					newRecord, buildErr = buildPackageAt(paths, name, latest, root, "")
				}
			} else if condition.Kind == versionConditionNone {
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
						if !hasAliasTarget(newRecord) {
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
				if !errors.Is(buildErr, errMissingPackage) {
					retryNames = append(retryNames, retry)
				}
				continue
			}
		}
		if build && ref != defaultChannel {
			newRecord.NixpkgsRef = ref
		}
		if replace {
			newRecord.Previous = versionRecordFrom(old)
		}
		if exists && old.Migration != nil {
			newRecord.Migration = old.Migration
		}
		if paths.project != nil && paths.project.staged != nil {
			// Sync validates the complete command set before switching any
			// links, including commands changing owners within this project.
			paths.project.staged.Packages[name] = newRecord
			continue
		}
		commands := newRecord.Commands
		if build {
			var err error
			if old.Migration != nil {
				err = checkMigratedPackageUpgrade(paths, name, old, commands, state)
			} else {
				err = checkPackageConflicts(paths, name, commands, state)
			}
			if err != nil {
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
		if err := savePackageChange(paths, updated, name); err != nil {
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
		detail := fmt.Sprintf("%s  %s  →  %s", packageRecordPackageName(name, newRecord), newRecord.listVersion(), commandSummary(name, newRecord))
		if console.Verbose {
			fmt.Printf("  %s  %s\n  %s\n", name, newRecord.Revision, newRecord.Output)
		}
		if replace {
			fmt.Printf("✓ %s  ·  Restore with %s rollback %s\n", detail, paths.mug(), name)
			if old.Previous != nil {
				obsolete := packageRecordFromVersion(old, *old.Previous)
				if err := forgetRoot(paths, obsolete.Root, obsolete.Output); err != nil {
					reportRootCleanupFailure(paths, name, obsolete, err)
					failed = true
				}
			}
		} else if exists {
			fmt.Printf("✓ %s  ·  Already installed\n", detail)
		} else {
			fmt.Printf("✓ %s\n", detail)
			added = append(added, name)
		}
	}
	if len(added) > 0 && !syncing {
		label := "package"
		if len(added) > 1 {
			label += "s"
		}
		fmt.Printf("\nInstalled %d %s.\n", len(added), label)
		for _, name := range added {
			r := state.Packages[name]
			if len(r.Commands) == 1 {
				cmd := r.Commands[0]
				if paths.project != nil {
					fmt.Printf("  Try %s run %s --version\n", paths.mug(), cmd)
				} else if inPath, other := pathStatus(paths, cmd); inPath && other == "" {
					fmt.Printf("  Try %s --version\n", cmd)
				} else {
					fmt.Printf("  Check with mug doctor %s\n", cmd)
				}
			} else {
				fmt.Printf("  Commands: %s\n", strings.Join(r.Commands, ", "))
			}
		}
	}
	if syncing && len(retryNames) > 0 {
		paths.reportRetry("sync", nil)
	} else {
		paths.reportRetry("install", retryNames)
	}
	return exitCode(failed)
}

func installIdentity(request installRequest) string {
	if request.Alias != "" {
		return request.Alias
	}
	return request.Condition.Name
}
