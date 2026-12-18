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
	current.Previous = nil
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

// Keep two prior versions. A rollback returns the displaced version to the
// first slot and keeps the other available version without linking a cycle.
func cliHistory(current, next packageRecord) *packageVersionRecord {
	head := versionRecordFrom(current)
	for older := current.Previous; older != nil; older = older.Previous {
		// Re-upgrading after rollback can recreate a retained output under
		// another root. Keep a distinct version or configuration in slot two.
		candidate := packageRecordFromVersion(current, *older)
		if candidate.Root == next.Root || candidate.Output == next.Output && candidate.VersionSpec == next.VersionSpec &&
			packageNixpkgsRef(candidate) == packageNixpkgsRef(next) {
			continue
		}
		head.Previous = versionRecordFrom(candidate)
		break
	}
	return head
}

func releaseExpiredCLI(paths userPaths, name string, old, next packageRecord) bool {
	kept := next.Previous.Previous
	for v := old.Previous; v != nil; v = v.Previous {
		if v.Root == next.Root || kept != nil && v.Root == kept.Root {
			continue
		}
		if err := forgetRoot(paths, v.Root, v.Output); err != nil {
			reportRootCleanupFailure(paths, name, packageRecordFromVersion(old, *v), err)
			return false
		}
	}
	return true
}

func rollbackGeneration(args []string) int {
	if len(args) == 0 || !validTarget(args[0]) {
		return -1
	}
	if len(args) == 1 {
		return 1
	}
	return console.RestoreGeneration(args[1:])
}

func rollbackPackage(name string, generation int) int {
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()
	return rollbackSelected(paths, state, name, generation)
}

func rollbackSelected(paths userPaths, state lockState, name string, generation int) int {
	targets, err := resolvePackages(state, []string{name})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	name = targets[0]
	fmt.Println(paths.scope())
	current := state.Packages[name]
	if current.Previous == nil {
		console.Error(name+" has no previous version to restore", errors.New("No successful upgrade to a different version is recorded"))
		return 1
	}
	if err := verifyPackageRoot(paths, name, current); err != nil {
		reportRootFailure(name, err)
		return 1
	}
	target := current.Previous
	if generation == 2 {
		target = target.Previous
		if target == nil {
			fmt.Fprintln(os.Stderr, "No second generation is available. Check the saved versions with list -v.")
			return 1
		}
	}
	previous := packageRecordFromVersion(current, *target)
	nextConfig, err := rollbackConfig(paths.config, name, current, previous)
	if err != nil {
		console.Error("Restore canceled for "+name, err)
		return 1
	}
	rootPath := packageRootForRecord(paths, previous)
	createdRoot := false
	if _, err := os.Lstat(rootPath); errors.Is(err, os.ErrNotExist) {
		if err := nix.Require(); err != nil {
			console.Error("Nix is required to rebuild the recorded previous version", err)
			return 1
		}
		built, buildErr := rebuildRecordedPackage(paths, name, previous)
		if buildErr != nil {
			console.Error("Could not rebuild the previous version of "+name, buildErr)
			return 1
		}
		previous = built
		createdRoot = true
	} else if err != nil {
		reportRootFailure("the previous version of "+name, err)
		return 1
	} else if err := verifyPackageRoot(paths, name, previous); err != nil {
		reportRootFailure("the previous version of "+name, err)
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
	previous.Previous = cliHistory(current, previous)
	rollback, err := applyPackageLinks(paths, name, &current, previous, false)
	if err != nil {
		if createdRoot {
			_ = forgetRoot(paths, previous.Root, previous.Output)
		}
		console.Error("Restore canceled for "+name, err)
		return 1
	}
	updated := cloneState(state)
	updated.Packages[name] = previous
	if err := saveConfigAndState(paths, updated, nextConfig); err != nil {
		if rollbackErr := rollback(); rollbackErr != nil {
			console.Error("Failed to roll back command links", rollbackErr)
		}
		console.Error("Could not save user state", err)
		if createdRoot {
			_ = forgetRoot(paths, previous.Root, previous.Output)
		}
		return 1
	}
	fmt.Printf("✓ %s restored  %s → %s\n", name, current.listVersion(), previous.listVersion())
	console.Debugf("  Revision  %s → %s\n  %s\n", current.Revision, previous.Revision, previous.Output)
	if err := diagnosePath(paths, previous.Commands); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return 0
}

func rollbackConfig(cfg *userConfig, name string, current, previous packageRecord) (*userConfig, error) {
	if cfg == nil {
		return nil, nil
	}
	declared, ok := cfg.packages[name]
	before, after := fromRecord(name, current), fromRecord(name, previous)
	if !ok || declared == after || before == after {
		return cfg, nil
	}
	if declared != before || !after.canReplace(before) {
		return nil, errors.New("review the pending declaration in config.toml before rolling back")
	}
	section := "packages"
	if after.Alias != "" {
		section = "aliases"
	}
	return cfg.edit(section, name, after.line(cfg.channel))
}
