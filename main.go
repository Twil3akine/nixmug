package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const usage = `NixMug manages CLI tools with Nix and checks for updates across your Mac.
Use mug or nixmug. Both commands use the same per-user package records.

Inspect software
  mug list                              Show managed packages and their commands
  mug list --all [--json] [NAME...]     Include other sources on this Mac
  mug doctor COMMAND                    Find the executable selected by PATH
  mug update [--all | NAME...]          Check for updates without applying them
             [--offline | --registries] [--json]

Manage CLI tools
  mug setup                             Check Nix or ask before installing it
  mug install NAME... [--as COMMAND]    Install packages or alias a version
  mug upgrade [NAME... | --all]         Update managed CLI tools, except pins
  mug rollback NAME                     Switch to the previous recorded version
  mug sync                              Rebuild recorded commands and check apps
  mug run NAME [ARGS...]                Run the recorded package through Nix
  mug remove NAME...                    Remove managed CLI tools

Migrate a global npm command
  mug migrate COMMAND [--from ABSOLUTE_BIN_PATH] [--to NIX_ATTRIBUTE] [--apply]
  Preview by default. Switching requires --from, --apply, and confirmation.

Manage macOS apps
  mug app help                          Install, import, adopt, sync, or restore

Examples
  mug doctor codex
  mug update codex rg
  mug install nodejs@22 --as node22
  mug upgrade ripgrep fd

Run mug help to show this page.
`

func main() {
	os.Exit(runCLI(os.Args[1:]))
}

func runCLI(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		if len(args) > 1 {
			return usageError("help takes no arguments")
		}
		fmt.Print(usage)
		return 0
	}

	switch args[0] {
	case "setup":
		if len(args) != 1 {
			return usageError("setup takes no arguments")
		}
		return setupNix()
	case "install":
		return install(args[1:])
	case "upgrade":
		return upgrade(args[1:])
	case "rollback":
		if len(args) != 2 || !validName(args[1]) {
			return usageError("rollback requires one valid package name")
		}
		return rollbackPackage(args[1])
	case "list":
		if len(args) > 1 && args[1] == "--all" {
			return inventoryCLI(false, args[2:])
		}
		if len(args) != 1 {
			return usageError("list takes no arguments")
		}
		return listPackages()
	case "update":
		return inventoryCLI(true, args[1:])
	case "doctor":
		if len(args) != 2 || !validCommand(args[1]) {
			return usageError("doctor requires one valid command name")
		}
		return doctorCommand(args[1])
	case "migrate":
		return migrateCommand(args[1:])
	case "remove":
		return removePackages(args[1:])
	case "sync":
		if len(args) != 1 {
			return usageError("sync takes no arguments")
		}
		return syncPackages()
	case "app":
		return runAppCommand(args[1:])
	case "run":
		return runPackageCLI(args[1:])
	default:
		return usageError("unknown command: " + args[0])
	}
}

func install(names []string) int {
	if len(names) == 0 {
		return usageError("install requires at least one package name")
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
	if err := ensureNixForInstall(); err != nil {
		printError("Installation stopped because Nix is unavailable", err)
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
		latest, latestErr = latestRevision()
		if latestErr != nil {
			printError("Could not fetch the latest nixpkgs revision", latestErr)
			failed = true
		}
	}

	for _, request := range requests {
		condition := request.Condition
		name := installIdentity(request)
		old, exists := state.Packages[name]
		if exists {
			if old.VersionSpec != condition.Requested || old.Alias != request.Alias || (request.Alias != "" && old.PackageName != condition.Name) {
				printError(name+" is already managed with different options and was not installed", errors.New("The requested options differ from the existing NixMug record. Remove the current package and try again."))
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
			if err := verifyPackageRoot(paths, name, old); err != nil {
				printError("Could not verify the GC root for "+name, err)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
		}
		if !exists && latestErr != nil {
			retryNames = append(retryNames, name)
			continue
		}
		newRecord := old
		if exists {
			rootPath := packageRootForRecord(paths, old)
			if _, err := os.Lstat(rootPath); errors.Is(err, os.ErrNotExist) {
				newRecord, err = buildPackageForState(paths, name, old)
				if err != nil {
					printError("Failed to build "+name, err)
					failed = true
					retryNames = append(retryNames, name)
					continue
				}
			} else if err != nil {
				printError("Could not verify the GC root for "+name, err)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
		} else {
			var buildErr error
			if condition.Kind == versionConditionNone {
				newRecord, buildErr = buildPackage(paths, name, latest)
			} else {
				var resolved resolvedPackageVersion
				binary, binaryErr := locateNixBinary()
				if binaryErr != nil {
					buildErr = binaryErr
				} else {
					resolved, buildErr = resolvePackageVersion(context.Background(), binary, latest, condition)
				}
				if buildErr == nil {
					newRecord, buildErr = buildResolvedPackage(paths, name, resolved)
					if buildErr == nil && request.Alias != "" {
						if resolved.MainProgram == "" || resolved.MainProgram == "mug" || resolved.MainProgram == "nixmug" || !contains(newRecord.Commands, resolved.MainProgram) {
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
				printError("Failed to install "+name, buildErr)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
		}
		if exists && old.Migration != nil {
			newRecord.Migration = old.Migration
		}
		commands := newRecord.Commands
		if !exists {
			if err := checkPackageConflicts(paths, name, commands, state); err != nil {
				printError(name+" was not registered", err)
				printMigrationHints(paths, state, name, commands)
				failed = true
				retryNames = append(retryNames, name)
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
				continue
			}
		}
		if err := diagnosePath(paths, commands); err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", err)
		}
		rollback, err := applyPackageLinks(paths, name, optionalRecord(old, exists), newRecord, false)
		if err != nil {
			printError("Could not publish commands for "+name, err)
			failed = true
			retryNames = append(retryNames, name)
			if !exists {
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			}
			continue
		}
		updated := cloneState(state)
		updated.Packages[name] = newRecord
		if err := saveState(paths, updated); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				printError("Failed to roll back command links", rollbackErr)
			}
			printError("Could not save user state", err)
			failed = true
			retryNames = append(retryNames, name)
			if !exists {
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

func upgrade(names []string) int {
	all := len(names) == 0
	toValidate := names
	if len(names) > 0 {
		for _, name := range names {
			if name == "--all" {
				if len(names) != 1 {
					return usageError("--all cannot be used with package names")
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
			printError("Could not read the version specification for "+name, err)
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
	if err := requireNix(); err != nil {
		printError("Nix is required. Install Nix and try again. No changes were made.", err)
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
		latest, latestErr := latestRevisionForRef(ref)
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
			printError("Could not check the nixpkgs branch for "+name, latestErrors[ref])
			printManagedPackagePathStatus(paths, state, name)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		if err := verifyPackageRoot(paths, name, old); err != nil {
			printError("Could not verify the GC root for "+name, err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		if err := diagnosePath(paths, old.Commands); err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", err)
		}
		if old.Revision == latest {
			if err := ensurePackageLinks(paths, name, old); err != nil {
				printError("Could not verify commands for "+name, err)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
			fmt.Printf("%s is up to date (%s)\n", name, shortRevision(old.Revision))
			continue
		}
		condition, err := packageRecordCondition(name, old)
		if err != nil {
			printError("Could not read the version specification for "+name, err)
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
			binary, binaryErr := locateNixBinary()
			if binaryErr != nil {
				err = binaryErr
			} else {
				resolved, err = resolvePackageVersion(context.Background(), binary, latest, condition)
			}
			if err == nil && condition.Kind == versionConditionMajor && old.ResolvedVersion != "" {
				var compared int
				compared, err = compareSemver(resolved.Version, old.ResolvedVersion)
				if err == nil && compared < 0 {
					err = fmt.Errorf("Upgrade candidate %s is older than the current version %s. NixMug will not downgrade it", resolved.Version, old.ResolvedVersion)
				}
			}
			if err == nil {
				newRecord, err = buildResolvedPackage(paths, name, resolved)
			}
		}
		if err != nil {
			printError("Failed to upgrade "+name, err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		newRecord.NixpkgsRef = old.NixpkgsRef
		newRecord.Migration = old.Migration
		newRecord.PackageName = old.PackageName
		newRecord.Alias = old.Alias
		if old.Alias != "" {
			if !contains(newRecord.Commands, old.MainProgram) {
				printError("Could not verify the main command for "+name, errors.New("Alias publication was canceled"))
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
			if compared, compareErr := compareSemver(newVersion, oldVersion); compareErr == nil && compared < 0 {
				printError("Upgrade canceled for "+name, fmt.Errorf("Upgrade candidate %s is older than the current version %s. NixMug will not downgrade it. Only an explicit rollback can restore an earlier version.", newVersion, oldVersion))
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
			printError("Upgrade canceled for "+name, conflictErr)
			failed = true
			retryNames = append(retryNames, name)
			_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			continue
		}
		rollback, err := applyPackageLinks(paths, name, &old, newRecord, false)
		if err != nil {
			printError("Upgrade canceled for "+name, err)
			failed = true
			retryNames = append(retryNames, name)
			_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			continue
		}
		updated := cloneState(state)
		updated.Packages[name] = newRecord
		if err := saveState(paths, updated); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				printError("Failed to roll back command links", rollbackErr)
			}
			printError("Could not save user state", err)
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

func versionRecordFrom(record packageRecord) *packageVersionRecord {
	return &packageVersionRecord{Revision: record.Revision, NixpkgsRef: record.NixpkgsRef, Root: record.Root, Output: record.Output,
		Commands: append([]string(nil), record.Commands...), Attribute: record.Attribute,
		VersionSpec: record.VersionSpec, ResolvedVersion: record.ResolvedVersion, MainProgram: record.MainProgram}
}

func packageRecordFromVersion(current packageRecord, version packageVersionRecord) packageRecord {
	current.Revision, current.NixpkgsRef, current.Root, current.Output = version.Revision, version.NixpkgsRef, version.Root, version.Output
	current.Commands = append([]string(nil), version.Commands...)
	current.Attribute, current.VersionSpec = version.Attribute, version.VersionSpec
	current.ResolvedVersion, current.MainProgram = version.ResolvedVersion, version.MainProgram
	return current
}

func samePackageVersion(a, b packageRecord) bool {
	if a.ResolvedVersion != "" && b.ResolvedVersion != "" {
		return a.ResolvedVersion == b.ResolvedVersion && a.Attribute == b.Attribute
	}
	return a.Output == b.Output
}

func rollbackPackage(name string) int {
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()
	current, exists := state.Packages[name]
	if !exists {
		fmt.Fprintf(os.Stderr, "Package is not installed: %s\n", name)
		return 1
	}
	if current.Previous == nil {
		printError(name+" has no previous version to restore", errors.New("No successful upgrade to a different version is recorded"))
		return 1
	}
	if err := verifyPackageRoot(paths, name, current); err != nil {
		printError("Could not verify the current version's GC root for "+name, err)
		return 1
	}
	previous := packageRecordFromVersion(current, *current.Previous)
	rootPath := packageRootForRecord(paths, previous)
	createdRoot := false
	if _, err := os.Lstat(rootPath); errors.Is(err, os.ErrNotExist) {
		if err := requireNix(); err != nil {
			printError("Nix is required to rebuild the recorded previous version", err)
			return 1
		}
		rootName, rootErr := uniqueRootName(paths, name, previous.Revision)
		if rootErr != nil {
			printError("Could not create a GC root for restoring "+name, rootErr)
			return 1
		}
		built, buildErr := buildPackageAtAttribute(paths, name, packageAttribute(name, previous), previous.Revision, rootName, previous.Output)
		if buildErr != nil {
			if cleanupErr := forgetRoot(paths, rootName, previous.Output); cleanupErr != nil {
				reportRootCleanupFailure(paths, name, packageRecord{Root: rootName, Output: previous.Output}, cleanupErr)
			}
			printError("Could not rebuild the previous version of "+name, buildErr)
			return 1
		}
		createdRoot = true
		built.NixpkgsRef = previous.NixpkgsRef
		built.Attribute, built.VersionSpec = previous.Attribute, previous.VersionSpec
		built.ResolvedVersion, built.MainProgram = previous.ResolvedVersion, previous.MainProgram
		if previous.Alias != "" && !contains(built.Commands, previous.MainProgram) {
			_ = forgetRoot(paths, built.Root, built.Output)
			printError("Could not restore the previous version of "+name, errors.New("The built output does not contain the alias's main command"))
			return 1
		}
		if previous.Alias != "" {
			built.Commands = append([]string(nil), previous.Commands...)
		}
		previous = packageRecordFromVersion(previous, *versionRecordFrom(built))
		previous.Root = rootName
	} else if err != nil {
		printError("Could not verify the previous version's GC root for "+name, err)
		return 1
	} else if err := verifyPackageRoot(paths, name, previous); err != nil {
		printError("Could not verify the previous version's GC root for "+name, err)
		return 1
	}
	commands, err := packageCommands(packageRootForRecord(paths, previous))
	if err != nil {
		if createdRoot {
			_ = forgetRoot(paths, previous.Root, previous.Output)
		}
		printError("Could not verify the previous version of "+name, err)
		return 1
	}
	for _, command := range previous.Commands {
		actual := command
		if previous.Alias != "" && command == previous.Alias {
			actual = previous.MainProgram
		}
		if !contains(commands, actual) {
			if createdRoot {
				_ = forgetRoot(paths, previous.Root, previous.Output)
			}
			printError("Could not verify the previous version of "+name, fmt.Errorf("Command is missing from the build output: %s", actual))
			return 1
		}
	}
	previous.Previous = versionRecordFrom(current)
	rollback, err := applyPackageLinks(paths, name, &current, previous, false)
	if err != nil {
		printError("Restore canceled for "+name, err)
		return 1
	}
	updated := cloneState(state)
	updated.Packages[name] = previous
	if err := saveState(paths, updated); err != nil {
		if rollbackErr := rollback(); rollbackErr != nil {
			printError("Failed to roll back command links", rollbackErr)
		}
		printError("Could not save user state", err)
		if current.Previous != nil && current.Previous.Root != previous.Root {
			_ = forgetRoot(paths, previous.Root, previous.Output)
		}
		return 1
	}
	fmt.Printf("%s restored to the previous version (%s)\n", name, shortRevision(previous.Revision))
	if err := diagnosePath(paths, previous.Commands); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return 0
}

func listPackages() int {
	paths, err := pathsForUser()
	if err != nil {
		printError("Cannot locate the NixMug state directory", err)
		return 1
	}
	state, err := loadState(paths)
	if err != nil {
		printError("Could not read NixMug state", err)
		return 1
	}
	names := sortedNames(state.Packages)
	if len(names) == 0 {
		fmt.Println("No packages are installed")
		auditManagedApps()
		return 0
	}
	for _, name := range names {
		record := state.Packages[name]
		fmt.Printf("%s\tNixMug record revision: %s\t%s", name, record.Revision, strings.Join(record.Commands, ","))
		if record.VersionSpec != "" {
			fmt.Printf("\tpackage: %s\trequested: %s\tversion: %s\tNix attribute: %s", packageRecordPackageName(name, record), record.VersionSpec, record.ResolvedVersion, record.Attribute)
		}
		fmt.Println()
		printManagedPackagePathStatus(paths, state, name)
	}
	auditManagedApps()
	return 0
}

func printManagedPackagePathStatus(paths userPaths, state lockState, packageName string) {
	record, exists := state.Packages[packageName]
	if !exists {
		return
	}
	for _, command := range record.Commands {
		candidates := pathCandidates(command)
		selectedMatchesRecord := false
		if len(candidates) == 0 {
			fmt.Printf("\t%s\tPATH candidates: none\n", command)
		} else {
			for i, candidate := range candidates {
				selection := "later"
				if candidate.selected {
					selection = "selected"
				}
				stateLabel := "unknown"
				switch candidate.state {
				case pathCandidateNonExecutable:
					stateLabel = "not executable"
				case pathCandidateExecutable:
					stateLabel = "executable"
				}
				metadata := inspectPathCandidate(paths, state, candidate)
				version := metadata.Version
				if version == "" {
					version = ownerUnknown
				}
				packageName := metadata.Package
				if packageName == "" {
					packageName = ownerUnknown
				}
				fmt.Printf("\t%s\tPATH candidate #%d (%s, %s): %s / source: %s / package: %s / version: %s",
					command, i+1, selection, stateLabel, candidate.path, metadata.Owner, packageName, version)
				if candidate.state == pathCandidateExecutable {
					if candidate.sameAs >= 0 {
						fmt.Printf(" / same executable: #%d", candidate.sameAs+1)
					} else {
						fmt.Printf(" / actual path: %s", candidate.resolvedPath)
					}
				}
				fmt.Println()
				if candidate.selected {
					selectedMatchesRecord = candidate.state == pathCandidateExecutable && metadata.Owner == ownerNixMug && metadata.Package == packageName
				}
			}
		}
		if !selectedMatchesRecord {
			fmt.Printf("\t%s\tMismatch: NixMug record %s (revision %s) does not match the selected executable on PATH. Check both paths\n", command, packageName, record.Revision)
			fmt.Printf("\t%s\tNext step: mug doctor %s\n", command, command)
			fmt.Printf("\t%s\tPATH order: printf '%%s\\n' \"$PATH\"\n", command)
		}
	}
}

func doctorCommand(command string) int {
	paths, err := pathsForUser()
	if err != nil {
		printError("Cannot locate the NixMug state directory", err)
		return 1
	}
	state, err := loadState(paths)
	if err != nil {
		printError("Could not read NixMug state", err)
		return 1
	}

	fmt.Printf("%s diagnostics\n", command)
	recordedPackage, recorded := findCommandOwner(state, command)
	aliasStatus := "unknown (no NixMug record for this command)"
	if recorded {
		record := state.Packages[recordedPackage]
		if record.VersionSpec != "" {
			fmt.Printf("NixMug record: %s (package %s / requested %s / version %s / Nix attribute %s / revision %s / alias: %s)\n", recordedPackage, packageRecordPackageName(recordedPackage, record), record.VersionSpec, record.ResolvedVersion, record.Attribute, record.Revision, record.Alias)
		} else {
			fmt.Printf("NixMug record: %s (revision %s / alias: unknown)\n", recordedPackage, record.Revision)
		}
		aliasStatus = "unknown (no alias information in the record)"
	} else {
		fmt.Println("NixMug record: none (command is not registered)")
	}

	candidates := pathCandidates(command)
	if len(candidates) == 0 {
		fmt.Println("PATH candidates: none")
		fmt.Printf("Next step: printf '%%s\\n' \"$PATH\"\n")
		if recorded {
			fmt.Printf("Mismatch: no PATH candidate corresponds to NixMug record %s\n", recordedPackage)
			fmt.Printf("Next step: printf '%%s\\n' \"$PATH\" to check the order, and adjust your shell PATH if needed\n")
		}
		return 0
	}

	selectedOwner := ownerUnknown
	selectedPackage := ""
	distinctExecutables := 0
	for i, candidate := range candidates {
		selected := "later on PATH"
		if candidate.selected {
			selected = "selected"
		}
		fmt.Printf("PATH candidate #%d (%s): %s\n", i+1, selected, candidate.path)
		switch candidate.state {
		case pathCandidateUnknown:
			fmt.Println("  executable status and actual path: unknown")
		case pathCandidateNonExecutable:
			fmt.Printf("  executable: not executable / actual path: %s\n", candidate.resolvedPath)
		case pathCandidateExecutable:
			if candidate.sameAs >= 0 {
				fmt.Printf("  actual path: same executable (#%d)\n", candidate.sameAs+1)
			} else {
				distinctExecutables++
				fmt.Printf("  actual path: %s\n", candidate.resolvedPath)
			}
		}

		metadata := inspectPathCandidate(paths, state, candidate)
		version := metadata.Version
		if version == "" {
			version = ownerUnknown
		}
		packageName := metadata.Package
		if packageName == "" {
			packageName = ownerUnknown
		}
		fmt.Printf("  Source: %s / package: %s / alias: %s / version: %s\n", metadata.Owner, packageName, aliasStatus, version)
		fmt.Printf("  Evidence: %s\n", metadata.Evidence)
		fmt.Printf("  Next step: %s\n", candidateCheckCommand(metadata, candidate))
		if candidate.selected {
			selectedOwner = metadata.Owner
			selectedPackage = metadata.Package
		}
	}

	if distinctExecutables > 1 {
		fmt.Println("Conflict: multiple distinct executables are available on PATH")
	}
	if recorded && (selectedOwner != ownerNixMug || selectedPackage != recordedPackage) {
		fmt.Printf("Mismatch: NixMug record %s does not match the selected PATH candidate\n", recordedPackage)
		fmt.Printf("Next step: printf '%%s\\n' \"$PATH\" to check the order, and adjust your shell PATH if needed\n")
	}
	return 0
}

func candidateCheckCommand(metadata candidateMetadata, candidate pathCandidate) string {
	switch metadata.Owner {
	case ownerNixMug:
		return "mug list"
	case ownerNixProfile:
		return "nix profile list"
	case ownerHomeManager:
		return "home-manager generations"
	case ownerHomebrew:
		if metadata.Package != "" {
			return "brew list --versions " + shellQuote(metadata.Package)
		}
	case ownerNPM:
		if metadata.Package != "" {
			return "npm ls -g --depth=0 " + shellQuote(metadata.Package)
		}
	}
	path := candidate.path
	if !filepath.IsAbs(path) && !strings.HasPrefix(path, "./") {
		path = filepath.Join(".", path)
	}
	return "ls -l " + shellQuote(path)
}

func removePackages(names []string) int {
	if len(names) == 0 {
		return usageError("remove requires at least one package name")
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
			printError("Could not verify the GC root for "+name, err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		if old.Migration != nil {
			_, err := ensureMigrationSourceRestored(*old.Migration, os.Geteuid())
			if err != nil {
				printError("Cannot safely restore the original npm link for "+name, err)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
		}
		rollback, err := applyPackageLinks(paths, name, &old, packageRecord{}, true)
		if err != nil {
			printError("Could not remove the published commands for "+name, err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		updated := cloneState(state)
		delete(updated.Packages, name)
		if err := saveState(paths, updated); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				printError("Failed to roll back command links", rollbackErr)
			}
			printError("Could not save user state", err)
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

func syncPackages() int {
	fmt.Println("Managed app state (read-only, sync preserves installed apps):")
	auditManagedApps()
	fmt.Println("Nix CLI package sync:")
	if err := requireNix(); err != nil {
		printError("Nix is required. Install Nix and try again. No changes were made.", err)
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
			printError("Could not verify the GC root for "+name, err)
			failed = true
			failedPackages = true
			continue
		}
		if err := diagnosePath(paths, record.Commands); err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", err)
		}
		rootName, err := uniqueRootName(paths, name, record.Revision)
		if err != nil {
			printError("Could not create a GC root name for "+name, err)
			failed = true
			failedPackages = true
			continue
		}
		newRecord, err := buildPackageAtAttribute(paths, name, packageAttribute(name, record), record.Revision, rootName, record.Output)
		if err != nil {
			printError("Failed to build "+name, err)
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
			if !contains(newRecord.Commands, record.MainProgram) {
				printError("Could not verify the main command for "+name, errors.New("Alias publication was canceled"))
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
			printError("Could not restore commands for "+name, err)
			failed = true
			failedPackages = true
			_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			continue
		}
		updated := cloneState(state)
		updated.Packages[name] = newRecord
		if err := saveState(paths, updated); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				printError("Failed to roll back command links", rollbackErr)
			}
			printError("Could not save user state", err)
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

func runPackageCLI(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		return usageError("run requires a package name")
	}
	name := args[0]
	if !validName(name) {
		fmt.Fprintf(os.Stderr, "Invalid package name: %s\n", name)
		return 1
	}
	paths, err := pathsForUser()
	if err != nil {
		printError("Cannot locate the NixMug state directory", err)
		return 1
	}
	state, err := loadState(paths)
	if err != nil {
		printError("Could not read NixMug state", err)
		return 1
	}
	record, exists := state.Packages[name]
	if !exists {
		fmt.Fprintf(os.Stderr, "Package is not installed: %s\n", name)
		return 1
	}
	if err := runPackage(packageAttribute(name, record), record.Revision, args[1:]); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			if exitErr.ExitCode() < 0 {
				return 1
			}
			return exitErr.ExitCode()
		}
		printError("Could not run "+name, err)
		return 1
	}
	return 0
}

func beginMutation() (userPaths, func(), lockState, int) {
	paths, err := pathsForUser()
	if err != nil {
		printError("Cannot locate the NixMug state directory", err)
		return userPaths{}, nil, lockState{}, 1
	}
	unlock, err := lockUser(paths)
	if err != nil {
		printError("Could not lock user state", err)
		return userPaths{}, nil, lockState{}, 1
	}
	state, err := loadState(paths)
	if err != nil {
		unlock()
		printError("Could not read NixMug state", err)
		return userPaths{}, nil, lockState{}, 1
	}
	return paths, unlock, state, 0
}

func requireNix() error {
	status := inspectNix()
	switch status.kind {
	case nixAvailable:
		return nil
	case nixMissing:
		return errors.New("Nix was not found. Run mug setup for the initial installation")
	case nixPartial, nixUnknown:
		return fmt.Errorf("%s. Do not reinstall with mug setup. See the official recovery instructions: https://nix.dev/manual/nix/2.36/installation/uninstall.html", status.detail)
	default:
		return errors.New("Nix status is unknown")
	}
}

func setupNix() int {
	_, err := ensureNix()
	if err != nil {
		printError("Could not finish preparing Nix", err)
		return 1
	}
	fmt.Println("Using the existing Nix installation")
	return 0
}

func ensureNixForInstall() error {
	_, err := ensureNix()
	return err
}

func ensureNix() (string, error) {
	status := inspectNix()
	switch status.kind {
	case nixAvailable:
		return status.binary, nil
	case nixPartial, nixUnknown:
		return "", fmt.Errorf("Could not safely determine the Nix status. Do not reinstall.%s\nRecovery instructions: https://nix.dev/manual/nix/2.36/installation/uninstall.html", status.detail)
	case nixMissing:
		if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
			return "", errors.New("Nix was not found. This installation method is for Apple Silicon Macs only")
		}
		if err := installNixAfterConsent(os.Stdin, os.Stdout); err != nil {
			return "", err
		}
		binary, err := locateNixBinary()
		if err != nil {
			return "", errors.New("The installer finished, but the Nix CLI was not found. Do not rerun it. See the official recovery instructions")
		}
		if err := clearNixInstallCheckpoint(); err != nil {
			return "", fmt.Errorf("Nix was found, but its installation records could not be cleaned up: %w", err)
		}
		return binary, nil
	default:
		return "", errors.New("Nix status is unknown")
	}
}

func confirmNixInstall(input io.Reader, output io.Writer) error {
	fmt.Fprintln(output, "Nix is not installed. The official multi-user installer will change the following system settings.")
	fmt.Fprintln(output, "  • Create an APFS volume and Nix store at /nix")
	fmt.Fprintln(output, "  • Add mount settings to /etc/synthetic.conf and /etc/fstab")
	fmt.Fprintln(output, "  • Configure Nix build users and group, and a launchd daemon")
	fmt.Fprintln(output, "  • Administrator authentication is required. NixMug does not run sudo for you")
	fmt.Fprintln(output, "Details: https://nix.dev/manual/nix/2.36/installation/installing-binary")
	fmt.Fprint(output, "Type yes to continue: ")
	line, err := bufio.NewReader(input).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "yes" {
		return errors.New("Consent was not confirmed. No changes were made.")
	}
	return nil
}

func optionalRecord(record packageRecord, exists bool) *packageRecord {
	if !exists {
		return nil
	}
	return &record
}

func uniqueValidNames(names []string) ([]string, bool) {
	seen := make(map[string]bool)
	valid := make([]string, 0, len(names))
	failed := false
	for _, name := range names {
		if !validName(name) {
			fmt.Fprintf(os.Stderr, "Invalid package name: %s\n", name)
			failed = true
			continue
		}
		if !seen[name] {
			seen[name] = true
			valid = append(valid, name)
		}
	}
	return valid, failed
}

func checkPackageConflicts(paths userPaths, packageName string, commands []string, state lockState) error {
	for _, command := range commands {
		if command == "mug" || command == "nixmug" {
			return fmt.Errorf("%s is reserved by NixMug", command)
		}
		for owner, record := range state.Packages {
			if owner == packageName {
				continue
			}
			if contains(record.Commands, command) {
				return fmt.Errorf("%s is already managed by package %s", command, owner)
			}
		}
		if _, owned := findCommandOwner(state, command); owned {
			continue
		}
		if _, err := os.Lstat(filepath.Join(paths.BinDir, command)); err == nil {
			return fmt.Errorf("%s already exists as a file or link: %s. Check its owner before taking action", command, filepath.Join(paths.BinDir, command))
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("Could not verify the publication path for %s: %w", command, err)
		}
		if conflict := pathConflict(paths, command); conflict != "" {
			return fmt.Errorf("%s conflicts with an existing command on PATH: %s. Check the conflicting command before taking action", command, conflict)
		}
	}
	return nil
}

func checkMigratedPackageUpgrade(paths userPaths, packageName string, old packageRecord, commands []string, state lockState) error {
	if old.Migration == nil || len(old.Commands) != 1 || len(commands) != 1 || commands[0] != old.Commands[0] || filepath.Base(old.Migration.Path) != commands[0] {
		return errors.New("The commands provided by this package have changed since migration. Upgrade stopped")
	}
	command := commands[0]
	if command == "mug" || command == "nixmug" {
		return fmt.Errorf("%s is a reserved command name", command)
	}
	if owner, exists := findCommandOwner(state, command); exists && owner != packageName {
		return fmt.Errorf("%s is managed by package %s", command, owner)
	}
	publicPath := filepath.Join(paths.BinDir, command)
	current, err := os.Readlink(publicPath)
	if err != nil || current != commandTarget(paths, packageName, old, command) {
		return fmt.Errorf("Could not verify ownership of the NixMug public link: %s", publicPath)
	}
	return nil
}

func printMigrationHints(paths userPaths, state lockState, nixAttribute string, commands []string) {
	for _, command := range commands {
		seen := map[string]bool{}
		for _, candidate := range pathCandidates(command) {
			normalized, err := normalizeCandidatePath(candidate)
			if err != nil {
				continue
			}
			metadata := inspectPathCandidate(paths, state, normalized)
			if metadata.Owner != ownerNPM {
				continue
			}
			binPath := normalized.path
			if seen[binPath] {
				continue
			}
			seen[binPath] = true
			fmt.Fprintf(os.Stderr, "npm CLI migration preview: mug migrate %s --from %s --to %s\n", shellQuote(command), shellQuote(binPath), shellQuote(nixAttribute))
		}
	}
}

func findCommandOwner(state lockState, command string) (string, bool) {
	for owner, record := range state.Packages {
		if contains(record.Commands, command) {
			return owner, true
		}
	}
	return "", false
}

func diagnosePath(paths userPaths, commands []string) error {
	var messages []string
	for _, command := range commands {
		inPath, other := pathStatus(paths, command)
		if other != "" {
			messages = append(messages, fmt.Sprintf("%s: another command is selected first on PATH (%s). Check PATH order", command, other))
		} else if !inPath {
			messages = append(messages, fmt.Sprintf("%s: %s is not on PATH. Add it to PATH to use it in a new shell", command, paths.BinDir))
		}
	}
	if len(messages) == 0 {
		return nil
	}
	return errors.New(strings.Join(messages, "\n"))
}

func pathConflict(paths userPaths, command string) string {
	return firstPathCandidate(paths, command)
}

func pathStatus(paths userPaths, command string) (bool, string) {
	pathDirs := filepath.SplitList(os.Getenv("PATH"))
	binIndex := -1
	for i, dir := range pathDirs {
		if filepath.Clean(dir) == paths.BinDir {
			binIndex = i
			break
		}
	}
	if binIndex < 0 {
		return false, firstPathCandidate(paths, command)
	}
	for _, dir := range pathDirs[:binIndex] {
		if candidate := executableAt(dir, command); candidate != "" {
			return true, candidate
		}
	}
	return true, ""
}

func firstPathCandidate(paths userPaths, command string) string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.Clean(dir) == paths.BinDir {
			continue
		}
		if candidate := executableAt(dir, command); candidate != "" {
			return candidate
		}
	}
	return ""
}

func executableAt(dir, command string) string {
	if dir == "" {
		dir = "."
	}
	path := filepath.Join(dir, command)
	info, err := os.Stat(path)
	if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
		return path
	}
	return ""
}

type pathCandidateState uint8

const (
	pathCandidateUnknown pathCandidateState = iota
	pathCandidateNonExecutable
	pathCandidateExecutable
)

type pathCandidate struct {
	path         string
	resolvedPath string
	state        pathCandidateState
	sameAs       int
	selected     bool
	fileInfo     os.FileInfo
}

func pathCandidates(command string) []pathCandidate {
	candidates := make([]pathCandidate, 0)
	selected := false
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		path := filepath.Join(dir, command)
		_, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		candidate := pathCandidate{path: path, state: pathCandidateUnknown, sameAs: -1}
		if err != nil {
			candidates = append(candidates, candidate)
			continue
		}

		absolutePath, err := filepath.Abs(path)
		if err != nil {
			candidates = append(candidates, candidate)
			continue
		}
		resolvedPath, err := filepath.EvalSymlinks(absolutePath)
		if err != nil {
			candidates = append(candidates, candidate)
			continue
		}
		resolvedInfo, err := os.Stat(resolvedPath)
		if err != nil {
			candidates = append(candidates, candidate)
			continue
		}
		candidate.resolvedPath = resolvedPath
		candidate.fileInfo = resolvedInfo
		if !resolvedInfo.Mode().IsRegular() || resolvedInfo.Mode().Perm()&0o111 == 0 {
			candidate.state = pathCandidateNonExecutable
			candidates = append(candidates, candidate)
			continue
		}

		candidate.state = pathCandidateExecutable
		if !selected {
			candidate.selected = true
			selected = true
		}
		for previous := range candidates {
			if candidates[previous].fileInfo != nil && os.SameFile(candidates[previous].fileInfo, resolvedInfo) {
				candidate.sameAs = previous
				break
			}
		}
		candidates = append(candidates, candidate)
	}
	return candidates
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func printError(message string, err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", message, err)
	} else {
		fmt.Fprintln(os.Stderr, message)
	}
}

func usageError(message string) int {
	fmt.Fprintf(os.Stderr, "%s\n\n%s", message, usage)
	return 2
}

func exitCode(failed bool) int {
	if failed {
		return 1
	}
	return 0
}

func reportRetry(command string, names []string) {
	if command == "sync" {
		fmt.Fprintln(os.Stderr, "Retry: nixmug sync")
		return
	}
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "Retry: nixmug %s %s\n", command, strings.Join(names, " "))
}

func reportRootCleanupFailure(paths userPaths, name string, record packageRecord, err error) {
	root := packageRootForRecord(paths, record)
	printError("GC root remains: "+root, err)
	fmt.Fprintf(os.Stderr, "Check Nix references: nix-store --query --roots %s\n", shellQuote(record.Output))
	fmt.Fprintf(os.Stderr, "After checking the references and link target, remove only this managed link: rm %s\n", shellQuote(root))
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
