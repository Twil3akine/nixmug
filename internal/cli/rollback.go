package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"

	"nixmug/internal/console"
	"nixmug/internal/nix"
)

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
		console.Error(name+" has no previous version to restore", errors.New("No successful upgrade to a different version is recorded"))
		return 1
	}
	if err := verifyPackageRoot(paths, name, current); err != nil {
		console.Error("Could not verify the current version's GC root for "+name, err)
		return 1
	}
	previous := packageRecordFromVersion(current, *current.Previous)
	rootPath := packageRootForRecord(paths, previous)
	createdRoot := false
	if _, err := os.Lstat(rootPath); errors.Is(err, os.ErrNotExist) {
		if err := nix.Require(); err != nil {
			console.Error("Nix is required to rebuild the recorded previous version", err)
			return 1
		}
		rootName, rootErr := uniqueRootName(paths, name, previous.Revision)
		if rootErr != nil {
			console.Error("Could not create a GC root for restoring "+name, rootErr)
			return 1
		}
		built, buildErr := buildPackageAtAttribute(paths, name, packageAttribute(name, previous), previous.Revision, rootName, previous.Output)
		if buildErr != nil {
			if cleanupErr := forgetRoot(paths, rootName, previous.Output); cleanupErr != nil {
				reportRootCleanupFailure(paths, name, packageRecord{Root: rootName, Output: previous.Output}, cleanupErr)
			}
			console.Error("Could not rebuild the previous version of "+name, buildErr)
			return 1
		}
		createdRoot = true
		built.NixpkgsRef = previous.NixpkgsRef
		built.Attribute, built.VersionSpec = previous.Attribute, previous.VersionSpec
		built.ResolvedVersion, built.MainProgram = previous.ResolvedVersion, previous.MainProgram
		if previous.Alias != "" && !slices.Contains(built.Commands, previous.MainProgram) {
			_ = forgetRoot(paths, built.Root, built.Output)
			console.Error("Could not restore the previous version of "+name, errors.New("The built output does not contain the alias's main command"))
			return 1
		}
		if previous.Alias != "" {
			built.Commands = append([]string(nil), previous.Commands...)
		}
		previous = packageRecordFromVersion(previous, *versionRecordFrom(built))
		previous.Root = rootName
	} else if err != nil {
		console.Error("Could not verify the previous version's GC root for "+name, err)
		return 1
	} else if err := verifyPackageRoot(paths, name, previous); err != nil {
		console.Error("Could not verify the previous version's GC root for "+name, err)
		return 1
	}
	commands, err := packageCommands(packageRootForRecord(paths, previous))
	if err != nil {
		if createdRoot {
			_ = forgetRoot(paths, previous.Root, previous.Output)
		}
		console.Error("Could not verify the previous version of "+name, err)
		return 1
	}
	for _, command := range previous.Commands {
		actual := command
		if previous.Alias != "" && command == previous.Alias {
			actual = previous.MainProgram
		}
		if !slices.Contains(commands, actual) {
			if createdRoot {
				_ = forgetRoot(paths, previous.Root, previous.Output)
			}
			console.Error("Could not verify the previous version of "+name, fmt.Errorf("Command is missing from the build output: %s", actual))
			return 1
		}
	}
	previous.Previous = versionRecordFrom(current)
	rollback, err := applyPackageLinks(paths, name, &current, previous, false)
	if err != nil {
		console.Error("Restore canceled for "+name, err)
		return 1
	}
	updated := cloneState(state)
	updated.Packages[name] = previous
	if err := saveState(paths, updated); err != nil {
		if rollbackErr := rollback(); rollbackErr != nil {
			console.Error("Failed to roll back command links", rollbackErr)
		}
		console.Error("Could not save user state", err)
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
