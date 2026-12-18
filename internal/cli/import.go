package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/nix"
)

// Read only the root's nixpkgs pin. Never evaluate a user's system flake
// or treat a different repository as a nixpkgs package source.
func importRevision(paths userPaths) (string, error) {
	var lock flakeLockFile
	if err := inventoryJSONLimit(filepath.Join(paths.Home, ".config", "nix", "flake.lock"), &lock, 4<<20); err != nil {
		return "", err
	}
	var key string
	if lock.Root == "" || json.Unmarshal(lock.Nodes[lock.Root].Inputs["nixpkgs"], &key) != nil || key == "" {
		return "", errors.New("expected a direct nixpkgs input in ~/.config/nix/flake.lock")
	}
	src := lock.Nodes[key].Locked
	if src.Type != "github" || src.Owner != "NixOS" || src.Repo != "nixpkgs" || !nix.ValidRevision(src.Rev) {
		return "", errors.New("expected a pinned github:NixOS/nixpkgs input")
	}
	return src.Rev, nil
}

func verifyImportCommands(paths userPaths, state lockState, output string, commands []string) error {
	if err := diagnosePath(paths, commands); err != nil {
		return err
	}
	for _, cmd := range commands {
		_, owned := findCommandOwner(state, cmd)
		_, err := os.Lstat(filepath.Join(paths.BinDir, cmd))
		if owned || !os.IsNotExist(err) || cmd == "mug" || cmd == "nixmug" {
			return fmt.Errorf("%s is reserved or already in use", cmd)
		}
		// Store optimization can hard-link identical bytes across closures.
		active, err := filepath.EvalSymlinks(firstPathCandidate(paths, cmd))
		target, targetErr := filepath.EvalSymlinks(filepath.Join(output, "bin", cmd))
		if err != nil || targetErr != nil || active != target {
			return fmt.Errorf("%s on PATH does not match the locked executable", cmd)
		}
	}
	return nil
}

func importPackage(paths userPaths, state lockState, name, rev string, apply bool) (err error) {
	if !validNixAttribute(name) {
		return errors.New("expected a nixpkgs attribute")
	}
	if _, exists := state.Packages[name]; exists {
		return errors.New("already managed")
	}
	record := packageRecord{Revision: rev}
	if paths.config != nil && paths.config.channel != defaultChannel {
		record.NixpkgsRef = paths.config.channel
	}
	if err := paths.config.checkRecord(name, record); err != nil {
		return err
	}
	ref := "github:NixOS/nixpkgs/" + rev + "#" + legacyAarch64DarwinPackageSet + "." + name + ".outPath"
	raw, err := nix.Command("eval", "--offline", "--raw", "--option", "allow-import-from-derivation", "false", ref).Output()
	output := strings.TrimSpace(string(raw))
	if err != nil || !storePathPattern.MatchString(output) {
		return errors.New("cannot resolve this package from the local nixpkgs pin")
	}
	record.Output = output
	return importOutput(paths, state, name, record, apply)
}

func importOutput(paths userPaths, state lockState, name string, record packageRecord, apply bool) (err error) {
	output := record.Output
	commands, err := packageCommands(output)
	if err != nil {
		return err
	}
	if err := verifyImportCommands(paths, state, output, commands); err != nil {
		return err
	}
	if !apply {
		fmt.Printf("  Import  %s  %s (%d commands)\n", name, record.listVersion(), len(commands))
		console.Debugf("  %s\n", output)
		state.Packages[name] = packageRecord{Commands: commands}
		return nil
	}
	root, err := uniqueRootName(paths, name, record.Revision)
	if err != nil {
		return err
	}
	record.Root, record.Output, record.Commands = root, output, commands
	// Pin only this existing store path. Rebuilding the attribute could
	// realize unrelated outputs or a different package on another system.
	keepRoot := false
	defer func() {
		if !keepRoot {
			err = errors.Join(err, forgetRoot(paths, record.Root, record.Output))
		}
	}()
	if err := nix.Command("build", "--offline", "--out-link", packageRootForRecord(paths, record), output).Run(); err != nil {
		return fmt.Errorf("could not pin the local Nix output: %w", err)
	}
	if err := verifyPackageRoot(paths, name, record); err != nil {
		return err
	}
	if current, err := packageCommands(output); err != nil || !slices.Equal(current, commands) {
		return errors.New("package commands changed during import")
	}
	if err := verifyImportCommands(paths, state, output, commands); err != nil {
		return err
	}
	undo, err := applyPackageLinks(paths, name, nil, record, false)
	if err != nil {
		return err
	}
	state.Packages[name] = record
	if err := savePackageChange(paths, state, name); err != nil {
		delete(state.Packages, name)
		undoErr := undo()
		keepRoot = undoErr != nil
		return errors.Join(err, undoErr)
	}
	keepRoot = true
	fmt.Printf("  Imported  %s (%d commands)\n", name, len(commands))
	return nil
}

func importPackages(args []string) int {
	apply := len(args) > 0 && args[len(args)-1] == "--apply"
	if apply {
		args = args[:len(args)-1]
	}
	if len(args) == 3 && (args[1] == "--store" || args[1] == "--flake") {
		name, source := args[0], args[2]
		if !validPackageName(name) || name == "mug" || name == "nixmug" || !validPackageSource(strings.TrimPrefix(args[1], "--"), source) {
			return console.UsageError("mug import NAME (--flake REF#ATTR | --store /nix/store/OUTPUT) [--apply]")
		}
		paths, unlock, state, code := openPackages(!apply)
		if code != 0 {
			return code
		}
		defer unlock()
		if _, ok := state.Packages[name]; ok {
			fmt.Fprintln(os.Stderr, "Already managed:", name)
			return 1
		}
		if err := paths.config.checkRecord(name, packageRecord{Source: source}); err != nil {
			console.Error("Cannot import "+name, err)
			return 1
		}
		record, err := resolveCustomRecord(context.Background(), source, true)
		if err == nil {
			err = importOutput(paths, state, name, record, apply)
		}
		if err != nil {
			console.Error("Cannot import "+name, err)
			return 1
		}
		if !apply {
			fmt.Println("Preview only. Add --apply to pin the matching output.")
		}
		return 0
	}
	names, invalid := uniqueValidNames(args)
	if len(names) == 0 || invalid {
		return console.UsageError("usage: mug import NAME... [--apply]")
	}
	paths, unlock, state, code := openPackages(!apply)
	if code != 0 {
		return code
	}
	defer unlock()
	rev, err := importRevision(paths)
	if err != nil {
		console.Error("Cannot read the nixpkgs pin", err)
		return 1
	}
	if !apply {
		fmt.Println("Preview only. Use --apply to link matching tools. Your system flake stays unchanged.")
	}
	failed := false
	for _, name := range names {
		if err := importPackage(paths, state, name, rev, apply); err != nil {
			console.Error("Skipped "+name, err)
			failed = true
		}
	}
	return exitCode(failed)
}
