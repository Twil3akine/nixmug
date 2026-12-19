package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/nix"
)

func packageNixpkgsRef(record packageRecord) string {
	if record.NixpkgsRef == "" {
		return "nixpkgs-unstable"
	}
	return record.NixpkgsRef
}

func buildPackage(paths userPaths, name, rev string) (packageRecord, error) {
	return buildPackageAtAttribute(paths, name, name, rev, name+"-"+rev, "")
}

// Rebuild the recorded output without replacing its alias, migration or
// rollback history. Nix can choose a suffixed root for a split output.
func rebuildRecordedPackage(paths userPaths, name string, record packageRecord) (packageRecord, error) {
	if record.Source != "" {
		return buildCustom(paths, name, record)
	}
	rootName, err := uniqueRootName(paths, name, record.Revision)
	if err != nil {
		return packageRecord{}, err
	}
	built, err := buildPackageAtAttribute(paths, name, packageAttribute(name, record), record.Revision, rootName, record.Output)
	if err != nil {
		return packageRecord{}, err
	}
	if record.Alias == "" {
		record.Commands = built.Commands
	} else if !slices.Contains(built.Commands, record.MainProgram) {
		_ = forgetRoot(paths, built.Root, built.Output)
		return packageRecord{}, errors.New("the built output does not contain the alias's main command")
	}
	record.Root = built.Root
	return record, nil
}

func buildPackageAt(paths userPaths, name, rev, rootName, expectedOutput string) (packageRecord, error) {
	return buildPackageAtAttribute(paths, name, name, rev, rootName, expectedOutput)
}

// Keep a short progress indicator in normal mode. Stream the complete build
// log in verbose mode without buffering a potentially large build.
func runNixBuild(cmd *exec.Cmd, attribute string) error {
	if console.Verbose {
		cmd.Stdout = os.Stdout
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cannot start nix build: %w", err)
	}
	defer console.WaitNotice("Preparing " + attribute + "…")()
	reader := bufio.NewReader(stderr)
	problem := "could not prepare the package."
	missing, suggestion := false, ""
	for {
		line, err := reader.ReadString('\n')
		console.Debugf("%s", line)
		switch {
		case strings.Contains(line, "error: flake ") && strings.Contains(line, "does not provide attribute"):
			missing = true
		case missing && strings.HasPrefix(strings.TrimSpace(line), "Did you mean "):
			suggestion = strings.TrimSpace(line)
		case strings.Contains(line, "No space left on device"):
			problem = "not enough free disk space."
		case strings.Contains(line, "network unavailable"), strings.Contains(line, "Could not resolve host"), strings.Contains(line, "unable to download"):
			problem = "download failed or network unavailable. Check your connection and retry."
		}
		if err != nil {
			break
		}
	}
	if err := cmd.Wait(); err != nil {
		if missing {
			return missingPackage(attribute, suggestion)
		}
		console.Debugf("nix build failed: %v\n", err)
		return errors.New(problem + console.DetailHint())
	}
	return nil
}

func buildPackageAtAttribute(paths userPaths, name, attribute, rev, rootName, expectedOutput string) (packageRecord, error) {
	if !validPackageName(name) || !nix.ValidRevision(rev) {
		return packageRecord{}, errors.New("invalid package name or revision")
	}
	if err := ensureUserDirs(paths); err != nil {
		return packageRecord{}, err
	}
	if rootName == "" || filepath.Base(rootName) != rootName || !strings.HasPrefix(rootName, name+"-"+rev) {
		return packageRecord{}, errors.New("invalid GC root name")
	}
	root := filepath.Join(paths.StateDir, rootName)
	if info, err := os.Lstat(root); err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			return packageRecord{}, fmt.Errorf("GC root is not a symbolic link: %s", root)
		}
		target, err := os.Readlink(root)
		if err != nil {
			return packageRecord{}, fmt.Errorf("could not inspect GC root output path: %w", err)
		}
		if expectedOutput == "" || target != expectedOutput {
			return packageRecord{}, errors.New("will not replace GC root because it does not point to the registered output")
		}
		if _, err := os.Stat(root); err != nil {
			return packageRecord{}, fmt.Errorf("could not inspect GC root target: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return packageRecord{}, fmt.Errorf("could not inspect GC root: %w", err)
	}
	// nix build names additional outputs ROOT-bin and ROOT-man. A CLI
	// with no "out" output (e.g. ffmpeg) only gets the suffixed links.
	// Never replace a pre-existing sibling or move an indirect GC root.
	for _, suffix := range []string{"-bin", "-man", "-doc", "-info", "-dev"} {
		if _, err := os.Lstat(root + suffix); !errors.Is(err, os.ErrNotExist) {
			return packageRecord{}, fmt.Errorf("aborting build because another output path conflicts: %s", root+suffix)
		}
	}
	cmd := nix.Command("build", "--out-link", root, "github:NixOS/nixpkgs/"+rev+"#"+attribute)
	if err := runNixBuild(cmd, attribute); err != nil {
		return packageRecord{}, err
	}
	for _, suffix := range []string{"-man", "-doc", "-info", "-dev"} {
		// Only remove auxiliary links created for this build. The CLI
		// record owns a single store output.
		if target, readErr := os.Readlink(root + suffix); readErr == nil && strings.HasSuffix(target, suffix) && strings.HasPrefix(target, "/nix/store/") {
			if err := forgetRoot(paths, rootName+suffix, target); err != nil {
				return packageRecord{}, err
			}
		}
	}
	// A build can also return both out and bin. Keep the recorded output
	// when rebuilding, otherwise prefer out if it provides commands.
	if bin, err := os.Readlink(root + "-bin"); err == nil {
		out, readErr := os.Readlink(root)
		useBin := errors.Is(readErr, os.ErrNotExist) || bin == expectedOutput && out != expectedOutput
		if readErr == nil && expectedOutput == "" {
			_, err := packageCommands(root)
			useBin = err != nil
		}
		if useBin {
			if readErr == nil {
				if err := forgetRoot(paths, rootName, out); err != nil {
					return packageRecord{}, err
				}
			}
			root, rootName = root+"-bin", rootName+"-bin"
		} else if err := forgetRoot(paths, rootName+"-bin", bin); err != nil {
			return packageRecord{}, err
		}
	}
	info, err := os.Lstat(root)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return packageRecord{}, fmt.Errorf("nix build did not create a valid GC root: %s", root)
	}
	actualOutput, err := os.Readlink(root)
	if err != nil || !filepath.IsAbs(actualOutput) {
		return packageRecord{}, fmt.Errorf("nix build did not create a valid GC root: %s", root)
	}
	if expectedOutput != "" && actualOutput != expectedOutput {
		_ = forgetRoot(paths, rootName, actualOutput)
		return packageRecord{}, errors.New("GC root for the same revision does not match the recorded output path")
	}
	if _, err := os.Stat(filepath.Join(root, "bin")); err != nil {
		_ = forgetRoot(paths, rootName, actualOutput)
		return packageRecord{}, fmt.Errorf("build result has no bin directory: %w", err)
	}
	commands, err := packageCommands(root)
	if err != nil {
		_ = forgetRoot(paths, rootName, actualOutput)
		return packageRecord{}, err
	}
	return packageRecord{Revision: rev, Root: rootName, Output: actualOutput, Commands: commands}, nil
}

func buildResolvedPackage(paths userPaths, name string, resolved resolvedPackageVersion) (packageRecord, error) {
	condition, err := parsePackageVersionCondition(name + resolved.Requested)
	if !nix.ValidRevision(resolved.Revision) || !validNixAttribute(resolved.Attribute) || err != nil || condition.Kind == versionConditionNone || !condition.matches(resolved.Version) {
		return packageRecord{}, errors.New("invalid resolved package information")
	}
	rootName, err := uniqueRootName(paths, name, resolved.Revision)
	if err != nil {
		return packageRecord{}, err
	}
	record, err := buildPackageAtAttribute(paths, name, resolved.Attribute, resolved.Revision, rootName, "")
	if err != nil {
		return packageRecord{}, err
	}
	record.Attribute = resolved.Attribute
	record.VersionSpec = resolved.Requested
	record.ResolvedVersion = resolved.Version
	record.MainProgram = resolved.MainProgram
	return record, nil
}

func uniqueRootName(paths userPaths, name, rev string) (string, error) {
	if err := ensureUserDirs(paths); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(paths.StateDir, name+"-"+rev+"-sync-*")
	if err != nil {
		return "", fmt.Errorf("could not create temporary GC root name: %w", err)
	}
	path := file.Name()
	if err := file.Close(); err != nil {
		os.Remove(path)
		return "", fmt.Errorf("could not close temporary GC root name: %w", err)
	}
	if err := os.Remove(path); err != nil {
		return "", fmt.Errorf("could not reserve temporary GC root name: %w", err)
	}
	return filepath.Base(path), nil
}

func packageRootForRecord(paths userPaths, record packageRecord) string {
	return filepath.Join(paths.StateDir, record.Root)
}

func verifyPackageRoot(paths userPaths, name string, record packageRecord) error {
	root := packageRootForRecord(paths, record)
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("could not inspect GC root: %w", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return errors.New("GC root is not a symbolic link")
	}
	target, err := os.Readlink(root)
	if err != nil {
		return fmt.Errorf("could not inspect GC root output path: %w", err)
	}
	if target != record.Output {
		return errors.New("GC root does not match the recorded Nix output path")
	}
	if _, err := os.Stat(filepath.Join(root, "bin")); err != nil {
		return fmt.Errorf("could not inspect GC root bin directory: %w", err)
	}
	return nil
}

func packageCommands(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, "bin"))
	if err != nil {
		return nil, fmt.Errorf("could not read bin directory: %w", err)
	}
	commands := make([]string, 0, len(entries))
	for _, entry := range entries {
		command := entry.Name()
		if !validCommand(command) {
			continue
		}
		info, err := os.Stat(filepath.Join(root, "bin", command))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			continue
		}
		commands = append(commands, command)
	}
	if len(commands) == 0 {
		return nil, errors.New("no executable commands found")
	}
	sort.Strings(commands)
	return commands, nil
}

func hasAliasTarget(record packageRecord) bool {
	main := record.MainProgram
	return main != "" && main != "mug" && main != "nixmug" && slices.Contains(record.Commands, main)
}

func commandTarget(paths userPaths, name string, record packageRecord, command string) string {
	packageCommand := command
	if record.Alias != "" && command == record.Alias {
		packageCommand = record.MainProgram
	}
	return filepath.Join(packageRootForRecord(paths, record), "bin", packageCommand)
}

// applyPackageLinks updates a package's complete command set and returns a
// best-effort rollback for use if the corresponding state write fails.
func applyPackageLinks(paths userPaths, name string, old *packageRecord, next packageRecord, preserveChanged bool) (func() error, error) {
	oldRecord := packageRecord{}
	if old != nil {
		oldRecord = *old
	}
	oldSet := make(map[string]bool, len(oldRecord.Commands))
	nextSet := make(map[string]bool, len(next.Commands))
	for _, command := range oldRecord.Commands {
		oldSet[command] = true
	}
	for _, command := range next.Commands {
		nextSet[command] = true
	}
	touched := make([]string, 0, len(oldSet)+len(nextSet))
	for command := range oldSet {
		touched = append(touched, command)
	}
	for command := range nextSet {
		if !oldSet[command] {
			touched = append(touched, command)
		}
	}
	sort.Strings(touched)
	snapshots := make(map[string]linkSnapshot, len(touched))
	skipped := map[string]bool{}
	for _, command := range touched {
		if !validCommand(command) || command == "mug" || command == "nixmug" {
			return nil, fmt.Errorf("invalid or reserved public command name: %q", command)
		}
		path := filepath.Join(paths.BinDir, command)
		info, statErr := os.Lstat(path)
		if errors.Is(statErr, os.ErrNotExist) {
			snapshots[command] = linkSnapshot{}
			continue
		}
		if statErr != nil {
			return nil, fmt.Errorf("could not inspect publication target (%s): %w", path, statErr)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			if preserveChanged && oldSet[command] {
				fmt.Fprintf(os.Stderr, "leaving %s in place because it was replaced externally: %s\n", command, path)
				skipped[command] = true
				continue
			}
			return nil, fmt.Errorf("will not change publication target because a file already exists: %s", path)
		}
		snapshot, err := inspectLink(path)
		if err != nil {
			return nil, err
		}
		snapshots[command] = snapshot
		if !snapshot.exists {
			continue
		}
		oldTarget := ""
		if oldSet[command] {
			oldTarget = commandTarget(paths, name, oldRecord, command)
		}
		if snapshot.target != oldTarget {
			if preserveChanged && oldSet[command] {
				fmt.Fprintf(os.Stderr, "leaving %s in place because it was replaced externally: %s\n", command, path)
				skipped[command] = true
				continue
			}
			return nil, fmt.Errorf("will not change %s because it is not a managed link: %s", command, path)
		}
	}
	changed := make([]string, 0, len(touched))
	rollback := func() error {
		var failures []string
		for i := len(changed) - 1; i >= 0; i-- {
			command := changed[i]
			path := filepath.Join(paths.BinDir, command)
			snapshot := snapshots[command]
			if snapshot.exists {
				if nextSet[command] {
					currentExpected := commandTarget(paths, name, next, command)
					if err := replaceOwnedSymlink(path, snapshot.target, currentExpected); err != nil {
						failures = append(failures, fmt.Sprintf("%s: %v", path, err))
					}
				} else if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
					if err := os.Symlink(snapshot.target, path); err != nil {
						failures = append(failures, fmt.Sprintf("%s: %v", path, err))
					}
				} else if err != nil {
					failures = append(failures, fmt.Sprintf("%s: %v", path, err))
				} else {
					failures = append(failures, fmt.Sprintf("%s: unexpected file at rollback target", path))
				}
			} else {
				current, err := inspectLink(path)
				if err == nil && current.exists && current.target == commandTarget(paths, name, next, command) {
					if removeErr := os.Remove(path); removeErr != nil {
						failures = append(failures, fmt.Sprintf("%s: %v", path, removeErr))
					}
				} else if err != nil {
					failures = append(failures, fmt.Sprintf("%s: %v", path, err))
				}
			}
		}
		if len(failures) > 0 {
			return errors.New(strings.Join(failures, "; "))
		}
		return nil
	}
	for _, command := range touched {
		if skipped[command] {
			continue
		}
		path := filepath.Join(paths.BinDir, command)
		if nextSet[command] {
			target := commandTarget(paths, name, next, command)
			if snapshots[command].exists && snapshots[command].target == target {
				continue
			}
			var err error
			if snapshots[command].exists {
				err = replaceOwnedSymlink(path, target, snapshots[command].target)
			} else {
				err = os.Symlink(target, path)
			}
			if err != nil {
				_ = rollback()
				return nil, fmt.Errorf("could not create link for %s: %w", command, err)
			}
			changed = append(changed, command)
			continue
		}
		if snapshots[command].exists {
			current, err := inspectLink(path)
			if err != nil || current.target != snapshots[command].target {
				_ = rollback()
				if err != nil {
					return nil, err
				}
				return nil, fmt.Errorf("will not remove %s because its ownership changed", command)
			}
			if err := os.Remove(path); err != nil {
				_ = rollback()
				return nil, fmt.Errorf("could not remove link for %s: %w", command, err)
			}
			changed = append(changed, command)
		}
	}
	return rollback, nil
}

type linkSnapshot struct {
	exists bool
	target string
}

func inspectLink(path string) (linkSnapshot, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return linkSnapshot{}, nil
	}
	if err != nil {
		return linkSnapshot{}, fmt.Errorf("could not inspect publication target (%s): %w", path, err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return linkSnapshot{}, fmt.Errorf("will not change publication target because a file already exists: %s", path)
	}
	target, err := os.Readlink(path)
	if err != nil {
		return linkSnapshot{}, fmt.Errorf("could not read published link (%s): %w", path, err)
	}
	return linkSnapshot{exists: true, target: target}, nil
}

func replaceSymlink(path, target string) error {
	dir := filepath.Dir(path)
	var temp string
	for i := 0; i < 10; i++ {
		temp = filepath.Join(dir, fmt.Sprintf(".%s.nixmug-%d-%d", filepath.Base(path), os.Getpid(), i))
		if _, err := os.Lstat(temp); errors.Is(err, os.ErrNotExist) {
			break
		} else if err != nil {
			return err
		}
		temp = ""
	}
	if temp == "" {
		return errors.New("could not reserve temporary link name")
	}
	if err := os.Symlink(target, temp); err != nil {
		return err
	}
	defer os.Remove(temp)
	if err := os.Rename(temp, path); err != nil {
		return err
	}
	return nil
}

func replaceOwnedSymlink(path, target, expected string) error {
	current, err := os.Readlink(path)
	if err != nil {
		return fmt.Errorf("could not inspect published link ownership: %w", err)
	}
	if current != expected {
		return errors.New("will not change published link because its ownership changed")
	}
	return replaceSymlink(path, target)
}

func ensurePackageLinks(paths userPaths, name string, record packageRecord) error {
	for _, command := range record.Commands {
		info, err := os.Stat(commandTarget(paths, name, record, command))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return fmt.Errorf("recorded executable %s is unavailable. Run mug sync to rebuild it", command)
		}
	}
	_, err := applyPackageLinks(paths, name, &record, record, false)
	return err
}

func forgetRoot(paths userPaths, rootName, expectedOutput string) error {
	if rootName == "" || filepath.Base(rootName) != rootName {
		return errors.New("invalid GC root name")
	}
	root := filepath.Join(paths.StateDir, rootName)
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("could not inspect GC root: %w", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return errors.New("GC root is not a symbolic link")
	}
	if expectedOutput != "" {
		target, err := os.Readlink(root)
		if err != nil {
			return fmt.Errorf("could not inspect GC root output path: %w", err)
		}
		if target != expectedOutput {
			return errors.New("will not remove GC root because it does not match the recorded Nix output path")
		}
	}
	if err := os.Remove(root); err != nil {
		return fmt.Errorf("could not remove GC root: %w", err)
	}
	return nil
}

func runPackage(name, rev string, args []string) error {
	cmdArgs := []string{"run", "github:NixOS/nixpkgs/" + rev + "#" + name, "--"}
	cmdArgs = append(cmdArgs, args...)
	cmd := nix.Command(cmdArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr
		}
		if errors.Is(err, exec.ErrNotFound) {
			return fmt.Errorf("nix command not found: %w", err)
		}
		return fmt.Errorf("nix run failed: %w", err)
	}
	return nil
}
