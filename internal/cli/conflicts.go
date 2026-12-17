package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"nixmug/internal/console"
)

func checkPackageConflicts(paths userPaths, packageName string, commands []string, state lockState) error {
	for _, command := range commands {
		if command == "mug" || command == "nixmug" {
			return fmt.Errorf("%s is reserved by NixMug", command)
		}
		for owner, record := range state.Packages {
			if owner == packageName {
				continue
			}
			if slices.Contains(record.Commands, command) {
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
	if paths.project != nil {
		return
	}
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
			fmt.Fprintf(os.Stderr, "npm CLI migration preview: mug migrate %s --from %s --to %s\n", console.ShellQuote(command), console.ShellQuote(binPath), console.ShellQuote(nixAttribute))
		}
	}
}

func findCommandOwner(state lockState, command string) (string, bool) {
	for owner, record := range state.Packages {
		if slices.Contains(record.Commands, command) {
			return owner, true
		}
	}
	return "", false
}
