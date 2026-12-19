package cli

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"

	"nixmug/internal/console"
	"nixmug/internal/nix"
	"nixmug/internal/userdir"
	"nixmug/internal/versions"
)

const migrationHelp = `Move software to NixMug

Home Manager
  mug migrate --home-manager [--host HOST] (--all | NAME...) [--apply]
  After mug import, run mug config init if there is no config.toml.
  Remove verified CLI entries. The preview evaluates the
  before and after package lists. System activation is a separate step.

Homebrew
  mug migrate --brew                      Preview installed Casks
  mug migrate --brew NAME... --apply      Verify each transfer before confirmation
  mug migrate --brew --all --apply        Check each installed Cask in turn
  mug migrate --brew NAME --from ARCHIVE --apply
  mug migrate --brew NAME --snapshot --apply
  mug migrate --brew --recover NAME [--apply]  Undo an interrupted transfer

Use --snapshot only to retain a verified local copy of an existing app.
This does not verify a publisher release or replay custom installation steps.

Use an exact DMG, ZIP or HTTPS URL for an older app. Eligible apps stay
in place. The old Cask record moves to a private backup after verification.
No uninstaller runs. See the Mac apps guide for supported installations.

Global npm

  mug migrate COMMAND [--from PATH] [--to PACKAGE] [--apply]

Start with a preview
  mug migrate example
  mug doctor example

Use the name you type in the terminal. The preview reads local files
without running npm or the command. It makes no changes.

  --from PATH    Select the absolute npm link path shown in the preview.
  --to PACKAGE   Use this Nix package if its name differs from the command.
  --apply        Ask for confirmation before switching the selected link.
                 Requires --from. A known downgrade needs another confirmation.

The Nix package must provide exactly one command with the same name.
The npm package, its settings, and other copies stay in place.
`

type npmMigrationCandidate struct {
	path     string
	metadata candidateMetadata
}

func migrateCommand(args []string) int {
	if len(args) > 0 && args[0] == "--home-manager" {
		return migrateHome(args[1:])
	}
	if len(args) > 0 && args[0] == "--brew" {
		return migrateBrew(args[1:])
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Print(migrationHelp)
		return 0
	}
	command, fromPath, nixAttribute, apply, err := parseMigrationArgs(args)
	if err != nil {
		return console.UsageError(err.Error())
	}
	paths, err := pathsForUser()
	if err != nil {
		console.Error("Cannot locate the NixMug state directory", err)
		return 1
	}
	state, err := loadState(paths)
	if err != nil {
		console.Error("Could not read NixMug state", err)
		return 1
	}
	code := previewMigration(paths, state, command, fromPath, nixAttribute)
	if code != 0 || !apply {
		return code
	}
	if fromPath == "" {
		fmt.Fprintln(os.Stderr, "Use --from to select the npm executable to migrate. No changes were made.")
		return 1
	}
	confirmation := bufio.NewReader(os.Stdin)
	if !confirmMigration(confirmation) {
		fmt.Println("Migration canceled. No changes were made.")
		return 0
	}
	return applyMigration(command, fromPath, nixAttribute, confirmation)
}

func parseMigrationArgs(args []string) (command, fromPath, nixAttribute string, apply bool, err error) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		return "", "", "", false, errors.New("migrate requires a valid command name")
	}
	command = args[0]
	if !validCommand(command) {
		return "", "", "", false, errors.New("migrate requires a valid command name")
	}
	seen := map[string]bool{}
	for i := 1; i < len(args); i++ {
		flag := args[i]
		if flag == "--apply" {
			if seen[flag] {
				return "", "", "", false, errors.New("--apply can only be specified once")
			}
			seen[flag] = true
			apply = true
			continue
		}
		if flag != "--from" && flag != "--to" {
			return "", "", "", false, fmt.Errorf("invalid migrate option: %s", flag)
		}
		if seen[flag] || i+1 >= len(args) {
			return "", "", "", false, fmt.Errorf("%s requires one value", flag)
		}
		seen[flag] = true
		i++
		value := args[i]
		switch flag {
		case "--from":
			if !filepath.IsAbs(value) || filepath.Clean(value) != value || filepath.Base(value) != command {
				return "", "", "", false, errors.New("--from requires an absolute path that ends with the command name")
			}
			fromPath = value
		case "--to":
			if !userdir.ValidName(value) {
				return "", "", "", false, errors.New("--to requires a valid Nix attribute")
			}
			nixAttribute = value
		}
	}
	if nixAttribute == "" {
		nixAttribute = command
	}
	return command, fromPath, nixAttribute, apply, nil
}

func confirmMigration(input *bufio.Reader) bool {
	fmt.Fprint(os.Stderr, "Switch the selected npm command to NixMug as shown above? [yes/no] ")
	return confirmMigrationPrompt(input)
}

func confirmOlderMigration(input *bufio.Reader, npmVersion, nixVersion string) bool {
	fmt.Fprintf(os.Stderr, "Warning: Nix version %s is older than npm version %s. Switch to the older version? [yes/no] ", nixVersion, npmVersion)
	return confirmMigrationPrompt(input)
}

func confirmMigrationPrompt(input *bufio.Reader) bool {
	answer, err := input.ReadString('\n')
	return (err == nil || errors.Is(err, io.EOF)) && strings.EqualFold(strings.TrimSpace(answer), "yes")
}

func previewMigration(paths userPaths, state lockState, command, fromPath, nixAttribute string) int {
	if fromPath != "" {
		if canonical, err := canonicalBinPath(fromPath); err == nil {
			fromPath = canonical
		}
	}
	candidates := pathCandidates(command)
	npmCandidates := make([]npmMigrationCandidate, 0)
	for _, candidate := range candidates {
		normalized, err := normalizeCandidatePath(candidate)
		if err != nil {
			continue
		}
		metadata := inspectPathCandidate(paths, state, normalized)
		if metadata.Owner != ownerNPM {
			continue
		}
		absolute := normalized.path
		duplicate := false
		for _, previous := range npmCandidates {
			if previous.path == absolute {
				duplicate = true
				break
			}
		}
		if !duplicate {
			npmCandidates = append(npmCandidates, npmMigrationCandidate{path: absolute, metadata: metadata})
		}
	}

	fmt.Printf("Migration preview for the global npm command %s\n", command)
	if console.Verbose {
		fmt.Printf("Nix attribute: %s\n", nixAttribute)
		fmt.Printf("New command path: %s\n", filepath.Join(paths.BinDir, command))
		fmt.Println("This preview reads files and records without running npm or the command.")
	} else {
		fmt.Printf("New package: %s\n", nixAttribute)
	}
	fmt.Println("NixMug will keep the npm package and its settings and switch only the selected command link.")
	if len(npmCandidates) == 0 {
		fmt.Println("Global npm candidates: none found on PATH")
		fmt.Println("No changes were made. Check PATH and run mug doctor for this command.")
		return 1
	}

	selected := -1
	if fromPath != "" {
		for i, candidate := range npmCandidates {
			if candidate.path == fromPath {
				selected = i
				break
			}
		}
		if selected < 0 {
			fmt.Printf("The --from path does not match a verified npm candidate: %s\n", fromPath)
			fmt.Println("No changes were made. Use the absolute path of a listed npm candidate.")
			return 1
		}
	} else if len(npmCandidates) == 1 {
		selected = 0
	}

	for i, candidate := range npmCandidates {
		label := "keep"
		if i == selected {
			label = "selected"
		}
		if console.Verbose {
			prefix := filepath.Dir(filepath.Dir(candidate.path))
			fmt.Printf("npm candidate #%d (%s): %s\n", i+1, label, candidate.path)
			fmt.Printf("  prefix: %s / package: %s / version: %s\n", prefix, candidate.metadata.Package, candidate.metadata.Version)
		} else {
			fmt.Printf("  %s  %s  %s  %s\n", label, candidate.metadata.Package, candidate.metadata.Version, candidate.path)
		}
	}
	if selected < 0 {
		fmt.Println("Migration source: none selected. Choose one with --from.")
		fmt.Println("No changes were made. To select a different source, run the preview again with --from.")
		return 0
	}

	chosen := npmCandidates[selected]
	future, explanation := migrationPathWinner(paths, command, chosen.path)
	destination := filepath.Join(paths.BinDir, command)
	destinationBlocked := false
	if _, err := os.Lstat(destination); err == nil {
		destinationBlocked = true
		future = "blocked (destination already exists)"
		explanation = "NixMug will not overwrite the existing destination"
	} else if !errors.Is(err, os.ErrNotExist) {
		destinationBlocked = true
		future = "unknown"
		explanation = "Cannot inspect the NixMug destination"
	}
	if console.Verbose {
		fmt.Printf("Migration source: %s\n", chosen.path)
		fmt.Printf("Expected first match on PATH: %s\n", future)
		fmt.Printf("PATH check: %s\n", explanation)
		fmt.Println("Before switching, recheck PATH order, the Nix build output, and the source link.")
		fmt.Println("If the switch fails, NixMug will try to restore the npm link and remove its own link and temporary GC root.")
		fmt.Println("If interrupted after saving state, use mug sync to rebuild NixMug links or mug remove to restore the original npm link.")
	} else if future != destination {
		fmt.Printf("Check before switching: %s (%s).\n", explanation, future)
	}
	if destinationBlocked {
		fmt.Println("Inspect the destination and resolve any conflict before running the preview again.")
	} else {
		fmt.Printf("Apply: mug migrate %s --from %s --to %s --apply\n", console.ShellQuote(command), console.ShellQuote(chosen.path), console.ShellQuote(nixAttribute))
	}
	return 0
}

func applyMigration(command, fromPath, nixAttribute string, confirmation *bufio.Reader) int {
	canonicalSource, err := canonicalBinPath(fromPath)
	if err != nil {
		console.Error("Cannot inspect the selected npm bin directory", err)
		return 1
	}
	fromPath = canonicalSource
	if err := nix.Require(); err != nil {
		console.Error("Nix is required. No changes were made", err)
		return 1
	}
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()
	if _, exists := state.Packages[nixAttribute]; exists {
		fmt.Fprintf(os.Stderr, "NixMug already manages %s. No changes were made.\n", nixAttribute)
		return 1
	}
	if _, exists := findCommandOwner(state, command); exists {
		fmt.Fprintf(os.Stderr, "Another NixMug package already manages %s. No changes were made.\n", command)
		return 1
	}
	if winner, _ := migrationPathWinner(paths, command, fromPath); winner != filepath.Join(paths.BinDir, command) {
		fmt.Fprintf(os.Stderr, "Another executable would still take precedence on PATH (%s). Check PATH. No changes were made.\n", winner)
		return 1
	}
	backup, _, err := verifyMigrationSource(paths, state, command, fromPath)
	if err != nil {
		console.Error("Cannot safely switch the selected npm command. No changes were made", err)
		return 1
	}
	if _, err := os.Lstat(filepath.Join(paths.BinDir, command)); err == nil {
		fmt.Fprintf(os.Stderr, "A file or link already exists at the NixMug destination %s. No changes were made.\n", filepath.Join(paths.BinDir, command))
		return 1
	} else if !errors.Is(err, os.ErrNotExist) {
		console.Error("Cannot inspect the NixMug destination. No changes were made", err)
		return 1
	}
	original, err := os.ReadFile(paths.LockFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		console.Error("Cannot inspect the NixMug state file. No changes were made", err)
		return 1
	}

	spec := paths.config.requested(installRequest{Condition: packageVersionCondition{Name: nixAttribute}})
	if spec.Alias != "" || spec.Condition.Requested != "" {
		fmt.Fprintln(os.Stderr, "The version or alias in config.toml conflicts with this migration.")
		return 1
	}
	revision, err := nix.LatestRevisionForRef(spec.channel)
	if err != nil {
		console.Error("Could not fetch the latest nixpkgs revision. No changes were made", err)
		return 1
	}
	rootName, err := uniqueRootName(paths, nixAttribute, revision)
	if err != nil {
		console.Error("Cannot allocate a temporary GC root name. No changes were made", err)
		return 1
	}
	newRecord, err := buildPackageAt(paths, nixAttribute, revision, rootName, "")
	if err != nil {
		console.Error("Failed to prepare the Nix package. The npm command link is unchanged", err)
		return 1
	}
	if len(newRecord.Commands) != 1 || newRecord.Commands[0] != command {
		discardMigrationRoot(paths, nixAttribute, newRecord)
		fmt.Fprintf(os.Stderr, "Migration requires the Nix package %s to provide exactly one command named %s. The npm installation is unchanged.\n", nixAttribute, command)
		return 1
	}
	nixVersion := newRecord.displayVersion()
	fmt.Printf("Version check: npm %s → Nix %s\n", migrationVersionLabel(backup.Version), migrationVersionLabel(nixVersion))
	if older, comparable := migrationNixVersionIsOlder(backup.Version, nixVersion); comparable && older {
		if !confirmOlderMigration(confirmation, backup.Version, nixVersion) {
			discardMigrationRoot(paths, nixAttribute, newRecord)
			fmt.Println("Downgrade canceled. The npm link and NixMug state are unchanged.")
			return 0
		}
	}
	if err := checkMigrationConflicts(paths, nixAttribute, command, state, fromPath); err != nil {
		discardMigrationRoot(paths, nixAttribute, newRecord)
		console.Error("Migration aborted. The npm command link is unchanged", err)
		return 1
	}
	backup, _, err = verifyMigrationSource(paths, state, command, fromPath)
	if err != nil {
		discardMigrationRoot(paths, nixAttribute, newRecord)
		console.Error("The selected npm command changed during preparation. No changes were made", err)
		return 1
	}
	publicPath := filepath.Join(paths.BinDir, command)
	target := commandTarget(paths, nixAttribute, newRecord, command)
	if spec.channel != defaultChannel {
		newRecord.NixpkgsRef = spec.channel
	}
	newRecord.Migration = &backup
	updated := cloneState(state)
	updated.Version = lockVersion
	updated.Packages[nixAttribute] = newRecord
	var previousConfig []byte
	if paths.config != nil {
		previousConfig = paths.config.raw
	}
	if err := savePackageChange(paths, updated, nixAttribute); err != nil {
		discardMigrationRoot(paths, nixAttribute, newRecord)
		console.Error("Failed to save NixMug state. The npm installation is unchanged", err)
		return 1
	}
	undoMigration := func() error {
		if err := rollbackMigration(paths, original, updated, newRecord, publicPath, target); err != nil {
			return err
		}
		if paths.config != nil && !bytes.Equal(paths.config.raw, previousConfig) {
			return writeConfig(paths, paths.config.raw, previousConfig)
		}
		return nil
	}
	if err := os.Symlink(target, publicPath); err != nil {
		rollbackErr := undoMigration()
		if rollbackErr != nil {
			console.Error("Could not create the NixMug link. Automatic recovery was incomplete", errors.Join(err, rollbackErr))
		} else {
			console.Error("Could not create the NixMug link. Changes were rolled back", err)
		}
		return 1
	}

	if err := removeMigrationSource(backup, os.Geteuid()); err != nil {
		if verifyMigrationSourceIdentity(backup, os.Geteuid()) == nil {
			rollbackErr := undoMigration()
			if rollbackErr != nil {
				console.Error("Could not switch the selected npm link. Automatic recovery was incomplete", errors.Join(err, rollbackErr))
			} else {
				console.Error("Could not switch the selected npm link. Changes were rolled back", err)
			}
		} else {
			fmt.Fprintf(os.Stderr, "Could not recheck the original npm link. NixMug kept its link and recovery record. Check the npm path %s and the NixMug path %s. Once recovered, run mug remove %s. Switch error: %v\n", backup.Path, publicPath, console.ShellQuote(nixAttribute), err)
		}
		return 1
	}
	selected, err := migrationSelectedNix(paths, nixAttribute, command, newRecord)
	if err != nil || !selected {
		restoreErr := restoreMigrationSource(backup, os.Geteuid())
		if restoreErr != nil {
			fmt.Fprintf(os.Stderr, "Verification failed after switching. NixMug could not restore the npm link and kept its own link and recovery record. Check the npm path %s and the NixMug path %s. Once recovered, run mug remove %s. Restore error: %v\n", backup.Path, publicPath, console.ShellQuote(nixAttribute), restoreErr)
			return 1
		}
		rollbackErr := undoMigration()
		if rollbackErr != nil {
			fmt.Fprintf(os.Stderr, "Verification failed after switching. The original link was restored, but NixMug could not finish rolling back. Check the link at %s and the recovery record at %s. Rollback error: %v\n", publicPath, paths.LockFile, rollbackErr)
			return 1
		}
		fmt.Fprintln(os.Stderr, "NixMug was not first on PATH after the switch. Changes were rolled back.")
		return 1
	}
	fmt.Printf("Switched %s to NixMug. npm %s → NixMug %s. The npm package and settings are unchanged.\n", command, migrationVersionLabel(backup.Version), migrationVersionLabel(nixVersion))
	console.Debugf("Nixpkgs revision: %s\n", revision)
	fmt.Printf("To undo, run mug remove %s. NixMug can restore the original npm link if its path is free and ownership can be verified.\n", console.ShellQuote(nixAttribute))
	return 0
}

func migrationVersionLabel(version string) string {
	if version == "" {
		return "unknown"
	}
	return version
}

// Compare stable numeric releases only. Some Nix packages use a two-part
// version (for example, 24.09) while npm uses three parts.
func migrationNixVersionIsOlder(npmVersion, nixVersion string) (older, comparable bool) {
	for _, version := range []string{npmVersion, nixVersion} {
		parts := strings.Split(version, ".")
		if len(parts) < 2 || len(parts) > 3 {
			return false, false
		}
		for _, part := range parts {
			if !versions.IsNumeric(part) {
				return false, false
			}
		}
	}
	cmp, ok := versions.Compare(nixVersion, npmVersion)
	return cmp < 0, ok
}

func checkMigrationConflicts(paths userPaths, nixAttribute, command string, state lockState, sourcePath string) error {
	if command == "mug" || command == "nixmug" {
		return fmt.Errorf("%s is a reserved command name", command)
	}
	if _, exists := state.Packages[nixAttribute]; exists {
		return fmt.Errorf("NixMug already manages Nix attribute %s", nixAttribute)
	}
	if owner, exists := findCommandOwner(state, command); exists {
		return fmt.Errorf("%s is managed by package %s", command, owner)
	}
	future, _ := migrationPathWinner(paths, command, sourcePath)
	if future != filepath.Join(paths.BinDir, command) {
		return fmt.Errorf("another executable would still take precedence on PATH (%s)", future)
	}
	if _, err := os.Lstat(filepath.Join(paths.BinDir, command)); err == nil {
		return fmt.Errorf("the NixMug destination already exists: %s", filepath.Join(paths.BinDir, command))
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func verifyMigrationSource(paths userPaths, state lockState, command, sourcePath string) (npmMigrationBackup, candidateMetadata, error) {
	if !filepath.IsAbs(sourcePath) || filepath.Clean(sourcePath) != sourcePath || filepath.Base(sourcePath) != command {
		return npmMigrationBackup{}, candidateMetadata{}, errors.New("invalid migration source path")
	}
	var selected *pathCandidate
	for _, candidate := range pathCandidates(command) {
		absolute, err := canonicalBinPath(candidate.path)
		if err == nil && filepath.Clean(absolute) == sourcePath {
			copy, normalizeErr := normalizeCandidatePath(candidate)
			if normalizeErr != nil {
				continue
			}
			selected = &copy
			break
		}
	}
	if selected == nil {
		return npmMigrationBackup{}, candidateMetadata{}, errors.New("the selected source is no longer on PATH")
	}
	metadata := inspectPathCandidate(paths, state, *selected)
	if metadata.Owner != ownerNPM || metadata.Package == "" || metadata.Version == "" {
		return npmMigrationBackup{}, candidateMetadata{}, errors.New("cannot verify the npm owner, package, or version")
	}
	linkInfo, err := os.Lstat(sourcePath)
	if err != nil || linkInfo.Mode()&os.ModeSymlink == 0 {
		return npmMigrationBackup{}, candidateMetadata{}, errors.New("the selected source is not a standard symlink")
	}
	if err := userdir.VerifyFileOwner(linkInfo, sourcePath); err != nil {
		return npmMigrationBackup{}, candidateMetadata{}, err
	}
	if err := verifyNPMInstallOwner(sourcePath, metadata.Package, os.Geteuid()); err != nil {
		return npmMigrationBackup{}, candidateMetadata{}, err
	}
	linkTarget, err := os.Readlink(sourcePath)
	if err != nil {
		return npmMigrationBackup{}, candidateMetadata{}, err
	}
	resolvedTarget, err := filepath.EvalSymlinks(sourcePath)
	if err != nil || filepath.Clean(resolvedTarget) != filepath.Clean(selected.resolvedPath) {
		return npmMigrationBackup{}, candidateMetadata{}, errors.New("the npm bin symlink points to a different executable than the one identified earlier")
	}
	return npmMigrationBackup{Path: sourcePath, Target: linkTarget, ResolvedTarget: filepath.Clean(resolvedTarget), Package: metadata.Package, Version: metadata.Version}, metadata, nil
}

func removeMigrationSource(backup npmMigrationBackup, uid int) error {
	if err := verifyMigrationSourceIdentity(backup, uid); err != nil {
		return err
	}
	return os.Remove(backup.Path)
}

func verifyMigrationSourceIdentity(backup npmMigrationBackup, uid int) error {
	info, err := os.Lstat(backup.Path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return errors.New("refusing to modify the npm bin path because it is not a symlink")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != uid {
		return errors.New("the current user does not own the npm bin symlink")
	}
	if err := verifyNPMInstallOwner(backup.Path, backup.Package, uid); err != nil {
		return err
	}
	target, err := os.Readlink(backup.Path)
	if err != nil || target != backup.Target {
		return errors.New("refusing to modify the npm bin symlink because it changed after inspection")
	}
	resolved, err := filepath.EvalSymlinks(backup.Path)
	if err != nil || filepath.Clean(resolved) != backup.ResolvedTarget {
		return errors.New("refusing to modify the npm bin symlink because its target changed after inspection")
	}
	return verifyNPMBackupPackage(backup)
}

func restoreMigrationSource(backup npmMigrationBackup, uid int) error {
	if _, err := os.Lstat(backup.Path); err == nil {
		return errors.New("refusing to overwrite a file at the original npm bin path")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := verifyNPMBackupPackage(backup); err != nil {
		return err
	}
	if err := os.Symlink(backup.Target, backup.Path); err != nil {
		return err
	}
	if err := verifyMigrationSourceIdentity(backup, uid); err != nil {
		if removeErr := removeOwnedLink(backup.Path, backup.Target); removeErr != nil {
			return errors.Join(err, removeErr)
		}
		return err
	}
	return nil
}

func needsMigrationRestore(backup npmMigrationBackup, uid int) (bool, error) {
	_, err := os.Lstat(backup.Path)
	if err == nil {
		if err := verifyMigrationSourceIdentity(backup, uid); err != nil {
			return false, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return errors.Is(err, os.ErrNotExist), verifyNPMBackupPackage(backup)
}

func ensureMigrationSourceRestored(backup npmMigrationBackup, uid int) (bool, error) {
	needed, err := needsMigrationRestore(backup, uid)
	if err != nil || !needed {
		return false, err
	}
	if err := restoreMigrationSource(backup, uid); err != nil {
		return false, err
	}
	return true, nil
}

func verifyNPMBackupPackage(backup npmMigrationBackup) error {
	if err := verifyNPMInstallOwner(backup.Path, backup.Package, os.Geteuid()); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(backup.ResolvedTarget)
	if err != nil || filepath.Clean(resolved) != backup.ResolvedTarget {
		return errors.New("cannot restore the link because the original npm package executable is missing")
	}
	candidate := pathCandidate{path: backup.Path, resolvedPath: backup.ResolvedTarget, state: pathCandidateExecutable, sameAs: -1}
	metadata, ok := npmMetadata(filepath.Base(backup.Path), candidate)
	if !ok || metadata.Owner != ownerNPM || metadata.Package != backup.Package || metadata.Version != backup.Version {
		return errors.New("cannot restore the link because the identity of the original npm package could not be verified")
	}
	return nil
}

func verifyNPMInstallOwner(binPath, packageName string, uid int) error {
	binDir := filepath.Dir(binPath)
	binInfo, err := os.Lstat(binDir)
	if err != nil || !binInfo.IsDir() || binInfo.Mode()&os.ModeSymlink != 0 {
		return errors.New("cannot inspect the global npm bin directory")
	}
	stat, ok := binInfo.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != uid {
		return errors.New("the current user does not own the global npm bin directory")
	}
	prefix := filepath.Dir(binDir)
	for _, modules := range []string{filepath.Join(prefix, "lib", "node_modules"), filepath.Join(prefix, "node_modules")} {
		resolvedModules, err := filepath.EvalSymlinks(modules)
		if err != nil {
			continue
		}
		packageRoot := filepath.Join(resolvedModules, filepath.FromSlash(packageName))
		info, err := os.Lstat(packageRoot)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		packageStat, ok := info.Sys().(*syscall.Stat_t)
		if ok && int(packageStat.Uid) == uid {
			return nil
		}
	}
	return errors.New("cannot verify that the current user owns the global npm package")
}

func removeOwnedLink(path, target string) error {
	current, err := os.Readlink(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || current != target {
		return errors.New("refusing to remove the link because its ownership changed")
	}
	return os.Remove(path)
}

func discardMigrationRoot(paths userPaths, name string, record packageRecord) {
	if err := forgetRoot(paths, record.Root, record.Output); err != nil {
		reportRootCleanupFailure(paths, name, record, err)
	}
}

func rollbackMigration(paths userPaths, original []byte, committedState lockState, record packageRecord, publicPath, publicTarget string) error {
	currentState, err := loadState(paths)
	if err != nil {
		return fmt.Errorf("cannot inspect current state: %w", err)
	}
	if !reflect.DeepEqual(currentState, committedState) {
		return errors.New("refusing to overwrite state that changed after migration")
	}
	if err := removeOwnedLink(publicPath, publicTarget); err != nil {
		return fmt.Errorf("cannot roll back the NixMug command link: %w", err)
	}
	if original != nil {
		if err := writeStateFile(paths, original); err != nil {
			return fmt.Errorf("cannot restore the previous state: %w", err)
		}
	} else {
		info, err := os.Lstat(paths.LockFile)
		if err != nil {
			return fmt.Errorf("cannot inspect the state file: %w", err)
		} else if err := userdir.VerifyFileOwner(info, paths.LockFile); err != nil {
			return err
		} else if err := os.Remove(paths.LockFile); err != nil {
			return fmt.Errorf("cannot remove the newly created state file: %w", err)
		}
	}
	if err := forgetRoot(paths, record.Root, record.Output); err != nil {
		return fmt.Errorf("cannot remove the GC root: %w", err)
	}
	return nil
}

func migrationSelectedNix(paths userPaths, name, command string, record packageRecord) (bool, error) {
	for _, candidate := range pathCandidates(command) {
		if candidate.selected {
			normalized, err := normalizeCandidatePath(candidate)
			if err != nil {
				return false, err
			}
			metadata := inspectPathCandidate(paths, lockState{Version: lockVersion, Packages: map[string]packageRecord{name: record}}, candidate)
			proposed, err := canonicalBinPath(filepath.Join(paths.BinDir, command))
			return err == nil && normalized.path == proposed && metadata.Owner == ownerNixMug && metadata.Package == name, err
		}
	}
	return false, errors.New("no executable found on PATH")
}

func migrationPathWinner(paths userPaths, command, selectedSource string) (string, string) {
	proposed := filepath.Join(paths.BinDir, command)
	proposedCanonical, err := canonicalBinPath(proposed)
	if err != nil {
		return "unknown", "cannot inspect the NixMug bin directory"
	}
	selectedCanonical, err := canonicalBinPath(selectedSource)
	if err != nil {
		return "unknown", "Cannot inspect the selected npm bin directory"
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		path, err := canonicalBinPath(filepath.Join(dir, command))
		if err != nil {
			return "unknown", "cannot determine the absolute path of a PATH entry"
		}
		path = filepath.Clean(path)
		if path == selectedCanonical {
			continue
		}
		if filepath.Clean(filepath.Dir(path)) == filepath.Clean(filepath.Dir(proposedCanonical)) {
			return proposed, "NixMug will put the command here"
		}
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "unknown", "cannot inspect the PATH candidate at " + path
		}
		if info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return path, "another executable would still take precedence after removing the selected link"
		}
	}
	return "none", "~/.local/bin is missing from PATH"
}

func canonicalBinPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(absolute)
	suffix := make([]string, 0)
	for {
		resolved, resolveErr := filepath.EvalSymlinks(dir)
		if resolveErr == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return filepath.Join(resolved, filepath.Base(absolute)), nil
		}
		if !errors.Is(resolveErr, os.ErrNotExist) {
			return "", resolveErr
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", resolveErr
		}
		suffix = append(suffix, filepath.Base(dir))
		dir = parent
	}
}

func normalizeCandidatePath(candidate pathCandidate) (pathCandidate, error) {
	canonical, err := canonicalBinPath(candidate.path)
	if err != nil {
		return pathCandidate{}, err
	}
	candidate.path = filepath.Clean(canonical)
	return candidate, nil
}
