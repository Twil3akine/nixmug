package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const latestNixpkgsRef = "github:NixOS/nixpkgs/nixpkgs-unstable"

const (
	gitNixpkgsURL      = "https://github.com/NixOS/nixpkgs.git"
	gitNixpkgsRef      = "refs/heads/nixpkgs-unstable"
	apiRateLimitMarker = "API rate limit exceeded"
)

var gitRevisionTimeout = 60 * time.Second

func latestRevision() (string, error) {
	return latestRevisionForRef("nixpkgs-unstable")
}

func latestRevisionForRef(ref string) (string, error) {
	if !validNixpkgsRef(ref) {
		return "", errors.New("nixpkgs branch is not allowed")
	}
	if ref == "" {
		ref = "nixpkgs-unstable"
	}
	flakeRef := "github:NixOS/nixpkgs/" + ref
	cmd := nixCommand("flake", "metadata", "--json", "--refresh", flakeRef)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", fmt.Errorf("nix command not found: %w", err)
		}
		if isGitHubRateLimit(stderr.String()) {
			rev, fallbackErr := latestRevisionFromGitForRef(ref)
			if fallbackErr == nil {
				fmt.Fprintf(os.Stderr, "GitHub API rate limit reached. Fetched the %s revision with git ls-remote\n", ref)
				return rev, nil
			}
			_, _ = io.WriteString(os.Stderr, stderr.String())
			return "", fmt.Errorf("nix flake metadata failed: %w. Git fallback also failed: %v", err, fallbackErr)
		}
		_, _ = io.WriteString(os.Stderr, stderr.String())
		return "", fmt.Errorf("could not fetch latest nixpkgs %s: %w", ref, err)
	}
	_, _ = io.WriteString(os.Stderr, stderr.String())
	var metadata struct {
		Locked struct {
			Rev string `json:"rev"`
		} `json:"locked"`
	}
	if err := jsonUnmarshal(output, &metadata); err != nil {
		return "", fmt.Errorf("could not read nix flake metadata JSON: %w", err)
	}
	if !validRevision(metadata.Locked.Rev) {
		return "", errors.New("nix flake metadata did not return a valid revision")
	}
	return metadata.Locked.Rev, nil
}

func isGitHubRateLimit(diagnostic string) bool {
	normalized := strings.ToLower(diagnostic)
	return strings.Contains(normalized, strings.ToLower(apiRateLimitMarker)) &&
		strings.Contains(normalized, "api.github.com")
}

func latestRevisionFromGit() (string, error) {
	return latestRevisionFromGitForRef("nixpkgs-unstable")
}

func latestRevisionFromGitForRef(ref string) (string, error) {
	if !validNixpkgsRef(ref) || ref == "" {
		return "", errors.New("nixpkgs branch is not allowed")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return "", fmt.Errorf("git command not found: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitRevisionTimeout)
	defer cancel()
	workDir, err := os.MkdirTemp("", "nixmug-git-")
	if err != nil {
		return "", fmt.Errorf("could not create temporary directory for git: %w", err)
	}
	defer os.Remove(workDir)
	cmd := exec.CommandContext(ctx, git, "ls-remote", "--exit-code", "--refs", gitNixpkgsURL, "refs/heads/"+ref)
	cmd.Dir = workDir
	cmd.Env = gitRevisionEnvironment(os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 250 * time.Millisecond
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("git ls-remote did not finish within %s", gitRevisionTimeout)
		}
		return "", fmt.Errorf("git ls-remote failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	line := strings.TrimSuffix(stdout.String(), "\n")
	if line == "" || strings.ContainsAny(line, "\r\n") {
		return "", errors.New("git ls-remote output is not a single line")
	}
	fields := strings.Split(line, "\t")
	if len(fields) != 2 || fields[1] != "refs/heads/"+ref || !validRevision(fields[0]) {
		return "", errors.New("git ls-remote output does not contain a valid revision and target ref")
	}
	return fields[0], nil
}

func gitRevisionEnvironment(source []string) []string {
	keep := map[string]bool{
		"PATH": true, "HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true,
		"http_proxy": true, "https_proxy": true, "all_proxy": true,
		"NO_PROXY": true, "no_proxy": true, "SSL_CERT_FILE": true,
		"SSL_CERT_DIR": true, "CURL_CA_BUNDLE": true,
	}
	env := make([]string, 0, len(keep)+5)
	for _, entry := range source {
		key, _, ok := strings.Cut(entry, "=")
		if ok && keep[key] {
			env = append(env, entry)
		}
	}
	env = append(env,
		"HOME="+os.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
	)
	return env
}

func packageNixpkgsRef(record packageRecord) string {
	if record.NixpkgsRef == "" {
		return "nixpkgs-unstable"
	}
	return record.NixpkgsRef
}

func buildPackage(paths userPaths, name, rev string) (packageRecord, error) {
	return buildPackageAtAttribute(paths, name, name, rev, name+"-"+rev, "")
}

func buildPackageForState(paths userPaths, name string, record packageRecord) (packageRecord, error) {
	root := packageRootForRecord(paths, record)
	if info, err := os.Lstat(root); err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			return packageRecord{}, fmt.Errorf("GC root is not a symbolic link: %s", root)
		}
		target, err := os.Readlink(root)
		if err != nil || target != record.Output {
			return packageRecord{}, errors.New("GC root does not match the recorded output path")
		}
		commands, err := packageCommands(root)
		if err != nil {
			return packageRecord{}, err
		}
		if record.Alias == "" {
			record.Commands = commands
		} else if !contains(commands, record.MainProgram) {
			return packageRecord{}, errors.New("GC root does not contain the alias's main command")
		}
		return record, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return packageRecord{}, fmt.Errorf("could not inspect GC root: %w", err)
	}
	newRecord, err := buildPackageAtAttribute(paths, name, packageAttribute(name, record), record.Revision, record.Root, record.Output)
	if err != nil {
		return packageRecord{}, err
	}
	newRecord.NixpkgsRef = record.NixpkgsRef
	newRecord.Attribute = record.Attribute
	newRecord.VersionSpec = record.VersionSpec
	newRecord.ResolvedVersion = record.ResolvedVersion
	newRecord.MainProgram = record.MainProgram
	newRecord.PackageName = record.PackageName
	newRecord.Alias = record.Alias
	if record.Alias != "" {
		newRecord.Commands = append([]string(nil), record.Commands...)
	}
	newRecord.Migration = record.Migration
	return newRecord, nil
}

func buildPackageAt(paths userPaths, name, rev, rootName, expectedOutput string) (packageRecord, error) {
	return buildPackageAtAttribute(paths, name, name, rev, rootName, expectedOutput)
}

func buildPackageAtAttribute(paths userPaths, name, attribute, rev, rootName, expectedOutput string) (packageRecord, error) {
	if !validName(name) || !validRevision(rev) {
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
	cmd := nixCommand("build", "--out-link", root, "github:NixOS/nixpkgs/"+rev+"#"+attribute)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return packageRecord{}, fmt.Errorf("nix command not found: %w", err)
		}
		return packageRecord{}, fmt.Errorf("nix build failed: %w", err)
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
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Readlink(root + "-bin"); err == nil {
			root, rootName = root+"-bin", rootName+"-bin"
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
	if !validRevision(resolved.Revision) || !validNixAttribute(resolved.Attribute) || err != nil || condition.Kind == versionConditionNone || !condition.matches(resolved.Version) {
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
	rollback, err := applyPackageLinks(paths, name, &record, record, false)
	if err != nil {
		return err
	}
	_ = rollback
	return nil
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
	cmd := nixCommand(cmdArgs...)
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

// Kept as a small wrapper so fake nix integrations can continue to return JSON
// metadata without changing the nix command invocation.
var jsonUnmarshal = func(data []byte, value any) error {
	return json.Unmarshal(data, value)
}
