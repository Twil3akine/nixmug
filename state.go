package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
)

const (
	stateDirName        = "nixmug"
	binDirName          = "bin"
	lockVersion         = 3
	legacyLockVersion   = 1
	previousLockVersion = 2
)

var (
	namePattern     = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_+-]*$`)
	commandPattern  = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.+-]*$`)
	revisionPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

type packageRecord struct {
	Revision        string                `json:"revision"`
	NixpkgsRef      string                `json:"nixpkgs_ref,omitempty"`
	Root            string                `json:"root"`
	Output          string                `json:"output"`
	Commands        []string              `json:"commands"`
	Attribute       string                `json:"attribute,omitempty"`
	VersionSpec     string                `json:"version_spec,omitempty"`
	ResolvedVersion string                `json:"resolved_version,omitempty"`
	MainProgram     string                `json:"main_program,omitempty"`
	PackageName     string                `json:"package_name,omitempty"`
	Alias           string                `json:"alias,omitempty"`
	Migration       *npmMigrationBackup   `json:"migration,omitempty"`
	Previous        *packageVersionRecord `json:"previous,omitempty"`
}

// packageVersionRecord retains one successful version without copying package
// identity or migration data, which belong to the managed name itself.
type packageVersionRecord struct {
	Revision        string   `json:"revision"`
	NixpkgsRef      string   `json:"nixpkgs_ref,omitempty"`
	Root            string   `json:"root"`
	Output          string   `json:"output"`
	Commands        []string `json:"commands"`
	Attribute       string   `json:"attribute,omitempty"`
	VersionSpec     string   `json:"version_spec,omitempty"`
	ResolvedVersion string   `json:"resolved_version,omitempty"`
	MainProgram     string   `json:"main_program,omitempty"`
}

type npmMigrationBackup struct {
	Path           string `json:"path"`
	Target         string `json:"target"`
	ResolvedTarget string `json:"resolved_target"`
	Package        string `json:"package"`
	Version        string `json:"version"`
}

type lockState struct {
	Version  int                      `json:"version"`
	Packages map[string]packageRecord `json:"packages"`
}

type userPaths struct {
	Home     string
	StateDir string
	LockFile string
	LockPath string
	BinDir   string
}

func pathsForUser() (userPaths, error) {
	home := os.Getenv("HOME")
	if home == "" || !filepath.IsAbs(home) {
		return userPaths{}, errors.New("HOME must be an absolute path")
	}
	home = filepath.Clean(home)
	if home == string(filepath.Separator) {
		return userPaths{}, errors.New("HOME cannot be the filesystem root")
	}
	info, err := os.Lstat(home)
	if err != nil {
		return userPaths{}, fmt.Errorf("could not inspect HOME: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return userPaths{}, errors.New("HOME must be a directory, not a symbolic link")
	}
	if err := verifyManagedDirectory(home, false); err != nil {
		return userPaths{}, err
	}
	localDir := filepath.Join(home, ".local")
	shareDir := filepath.Join(localDir, "share")
	stateDir := filepath.Join(shareDir, stateDirName)
	binDir := filepath.Join(localDir, binDirName)
	return userPaths{
		Home:     home,
		StateDir: stateDir,
		LockFile: filepath.Join(stateDir, "nixmug.lock"),
		LockPath: filepath.Join(stateDir, "lock"),
		BinDir:   binDir,
	}, nil
}

func ensureUserDirs(paths userPaths) error {
	if err := ensureDirectoryChain(paths.Home, filepath.Join(paths.Home, ".local"), 0o700); err != nil {
		return err
	}
	if err := ensureDirectoryChain(paths.Home, filepath.Join(paths.Home, ".local", "share"), 0o700); err != nil {
		return err
	}
	if err := ensureDirectoryChain(paths.Home, paths.StateDir, 0o700); err != nil {
		return err
	}
	if err := ensureDirectoryChain(paths.Home, paths.BinDir, 0o700); err != nil {
		return err
	}
	for _, dir := range []string{filepath.Join(paths.Home, ".local"), filepath.Join(paths.Home, ".local", "share"), paths.BinDir} {
		if err := verifyManagedDirectory(dir, false); err != nil {
			return err
		}
	}
	return verifyManagedDirectory(paths.StateDir, true)
}

func verifyManagedDirectory(path string, private bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("could not inspect managed directory (%s): %w", path, err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("managed path must be a directory, not a symbolic link: %s", path)
	}
	if info.Mode().Perm()&0o022 != 0 || (private && info.Mode().Perm()&0o077 != 0) {
		return fmt.Errorf("managed directory permissions are unsafe: %s", path)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("managed directory is not owned by the current user: %s", path)
	}
	return nil
}

func ensureDirectoryChain(home, target string, mode os.FileMode) error {
	if !filepath.IsAbs(target) || !withinDirectory(home, target) {
		return fmt.Errorf("invalid managed directory path: %s", target)
	}
	rel, err := filepath.Rel(home, target)
	if err != nil {
		return err
	}
	current := home
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "." || part == "" {
			continue
		}
		current = filepath.Join(current, part)
		if err := os.Mkdir(current, mode); err != nil && !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("could not create managed directory (%s): %w", current, err)
		}
		info, err := os.Lstat(current)
		if err != nil {
			return fmt.Errorf("could not inspect managed directory (%s): %w", current, err)
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("managed path must be a directory, not a symbolic link: %s", current)
		}
	}
	return nil
}

func withinDirectory(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func lockUser(paths userPaths) (func(), error) {
	if err := ensureUserDirs(paths); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(paths.LockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, fmt.Errorf("could not lock user state: %w", err)
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		file.Close()
		if err != nil {
			return nil, fmt.Errorf("could not inspect user lock: %w", err)
		}
		return nil, errors.New("user lock must be a regular file")
	}
	if err := verifyManagedFileOwner(info, paths.LockPath); err != nil {
		file.Close()
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, errors.New("another nixmug operation is running")
		}
		return nil, fmt.Errorf("could not lock user state: %w", err)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
			_ = file.Close()
		})
	}, nil
}

func loadState(paths userPaths) (lockState, error) {
	info, err := os.Lstat(paths.LockFile)
	if errors.Is(err, os.ErrNotExist) {
		return lockState{Version: lockVersion, Packages: map[string]packageRecord{}}, nil
	}
	if err != nil {
		return lockState{}, fmt.Errorf("could not inspect user state: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
		return lockState{}, errors.New("nixmug.lock must be a regular file")
	}
	if err := verifyManagedFileOwner(info, paths.LockFile); err != nil {
		return lockState{}, err
	}
	data, err := os.ReadFile(paths.LockFile)
	if err != nil {
		return lockState{}, fmt.Errorf("could not read user state: %w", err)
	}
	var header struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return lockState{}, fmt.Errorf("invalid JSON in nixmug.lock: %w", err)
	}
	var state lockState
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	if header.Version >= previousLockVersion {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(&state); err != nil {
		return lockState{}, fmt.Errorf("invalid JSON in nixmug.lock: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return lockState{}, errors.New("nixmug.lock contains trailing data")
		}
		return lockState{}, fmt.Errorf("invalid JSON in nixmug.lock: %w", err)
	}
	if !supportedLockVersion(state.Version) || state.Packages == nil {
		return lockState{}, errors.New("nixmug.lock has an invalid format or version")
	}
	if err := validateState(state); err != nil {
		return lockState{}, err
	}
	return state, nil
}

func saveState(paths userPaths, state lockState) error {
	state.Version = lockVersion
	if err := ensureUserDirs(paths); err != nil {
		return err
	}
	if err := validateState(state); err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("could not encode user state as JSON: %w", err)
	}
	data = append(data, '\n')
	file, err := os.CreateTemp(paths.StateDir, ".nixmug.lock-*")
	if err != nil {
		return fmt.Errorf("could not create temporary user-state file: %w", err)
	}
	tempPath := file.Name()
	defer os.Remove(tempPath)
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return fmt.Errorf("could not set user-state permissions: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return fmt.Errorf("could not write user state: %w", err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("could not sync user state: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("could not close temporary file: %w", err)
	}
	if info, err := os.Lstat(paths.LockFile); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
			return errors.New("nixmug.lock must be a regular file")
		}
		if err := verifyManagedFileOwner(info, paths.LockFile); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("could not inspect user state: %w", err)
	}
	if err := os.Rename(tempPath, paths.LockFile); err != nil {
		return fmt.Errorf("could not update user state: %w", err)
	}
	return nil
}

func verifyManagedFileOwner(info os.FileInfo, path string) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("managed file is not owned by the current user: %s", path)
	}
	return nil
}

func validateState(state lockState) error {
	if !supportedLockVersion(state.Version) || state.Packages == nil {
		return errors.New("invalid user-state format")
	}
	owned := map[string]string{}
	roots := map[string]string{}
	for name, record := range state.Packages {
		if !validName(name) {
			return fmt.Errorf("invalid package name: %q", name)
		}
		if !validRevision(record.Revision) {
			return fmt.Errorf("invalid revision: %q", record.Revision)
		}
		if !validNixpkgsRef(record.NixpkgsRef) {
			return errors.New("invalid nixpkgs branch")
		}
		if record.Root == "" || filepath.Base(record.Root) != record.Root || record.Root == "." || record.Root == ".." || !strings.HasPrefix(record.Root, name+"-"+record.Revision) {
			return fmt.Errorf("invalid GC root name: %q", record.Root)
		}
		if record.Output == "" || !filepath.IsAbs(record.Output) {
			return fmt.Errorf("invalid Nix output path: %q", record.Output)
		}
		if owner, exists := roots[record.Root]; exists {
			return fmt.Errorf("GC root %q is shared by %s and %s", record.Root, owner, name)
		}
		roots[record.Root] = name
		if record.Previous != nil {
			previous := record.Previous
			if !validRevision(previous.Revision) || previous.Root == "" || filepath.Base(previous.Root) != previous.Root || previous.Root == "." || previous.Root == ".." || !strings.HasPrefix(previous.Root, name+"-"+previous.Revision) || previous.Output == "" || !filepath.IsAbs(previous.Output) {
				return fmt.Errorf("invalid previous-version record: %q", name)
			}
			if !validNixpkgsRef(previous.NixpkgsRef) {
				return fmt.Errorf("invalid nixpkgs branch in previous-version record: %q", name)
			}
			if owner, exists := roots[previous.Root]; exists {
				return fmt.Errorf("GC root %q is shared by %s and %s", previous.Root, owner, name)
			}
			roots[previous.Root] = name
			if previous.Attribute != "" && !validNixAttribute(previous.Attribute) || previous.MainProgram != "" && !validCommand(previous.MainProgram) {
				return fmt.Errorf("invalid Nix attribute or main command in previous-version record: %q", name)
			}
			if previous.VersionSpec != "" {
				requestedPackage := record.PackageName
				if requestedPackage == "" {
					requestedPackage = name
				}
				condition, err := parsePackageVersionCondition(requestedPackage + previous.VersionSpec)
				if err != nil || condition.Kind == versionConditionNone || previous.Attribute == "" || !condition.matches(previous.ResolvedVersion) {
					return fmt.Errorf("invalid version condition in previous-version record: %q", name)
				}
			} else if previous.ResolvedVersion != "" {
				return fmt.Errorf("resolved previous version has no version condition: %q", name)
			}
			if len(previous.Commands) == 0 {
				return fmt.Errorf("previous-version command list is empty: %q", name)
			}
			seen := map[string]bool{}
			for _, command := range previous.Commands {
				if !validCommand(command) || command == "mug" || command == "nixmug" || seen[command] {
					return fmt.Errorf("invalid previous-version command list: %q", name)
				}
				seen[command] = true
			}
		}
		if record.Attribute != "" && !validNixAttribute(record.Attribute) {
			return fmt.Errorf("invalid Nix attribute: %q", record.Attribute)
		}
		if record.VersionSpec != "" {
			requestedPackage := record.PackageName
			if requestedPackage == "" {
				requestedPackage = name
			}
			condition, err := parsePackageVersionCondition(requestedPackage + record.VersionSpec)
			if err != nil || condition.Kind == versionConditionNone || record.Attribute == "" || !condition.matches(record.ResolvedVersion) {
				return fmt.Errorf("invalid version condition record: %q", name)
			}
		} else if record.ResolvedVersion != "" {
			return fmt.Errorf("resolved version has no version condition: %q", name)
		}
		if record.MainProgram != "" && !validCommand(record.MainProgram) {
			return fmt.Errorf("invalid main command: %q", record.MainProgram)
		}
		if record.Alias != "" {
			if name != record.Alias || !validName(record.Alias) || record.Alias == "mug" || record.Alias == "nixmug" || !validName(record.PackageName) || record.VersionSpec == "" || record.MainProgram == "" || record.MainProgram == "mug" || record.MainProgram == "nixmug" || len(record.Commands) != 1 || record.Commands[0] != record.Alias {
				return fmt.Errorf("invalid alias record: %q", name)
			}
		} else if record.PackageName != "" {
			return fmt.Errorf("alias has no source package name: %q", name)
		}
		if record.Migration != nil {
			migration := record.Migration
			if !filepath.IsAbs(migration.Path) || filepath.Clean(migration.Path) != migration.Path || filepath.Base(migration.Path) == "" || migration.Target == "" || !filepath.IsAbs(migration.ResolvedTarget) || !validNPMName(migration.Package) || knownVersion(migration.Version) == "" || len(record.Commands) != 1 || filepath.Base(migration.Path) != record.Commands[0] {
				return fmt.Errorf("invalid npm migration source record: %q", name)
			}
		}
		commands := append([]string(nil), record.Commands...)
		sort.Strings(commands)
		for i, command := range commands {
			if !validCommand(command) || command == "mug" || command == "nixmug" {
				return fmt.Errorf("invalid or reserved public command name: %q", command)
			}
			if i > 0 && commands[i-1] == command {
				return fmt.Errorf("duplicate public command: %q", command)
			}
			if owner, exists := owned[command]; exists && owner != name {
				return fmt.Errorf("public command %q is registered to multiple packages", command)
			}
			owned[command] = name
		}
	}
	return nil
}

func supportedLockVersion(version int) bool {
	return version == legacyLockVersion || version == previousLockVersion || version == lockVersion
}

func validName(name string) bool {
	return namePattern.MatchString(name)
}

func validCommand(name string) bool {
	return commandPattern.MatchString(name)
}

func validRevision(rev string) bool {
	return revisionPattern.MatchString(rev)
}

func validNixpkgsRef(ref string) bool {
	return ref == "" || ref == "nixpkgs-unstable" || ref == "master"
}

func cloneState(state lockState) lockState {
	copy := lockState{Version: state.Version, Packages: make(map[string]packageRecord, len(state.Packages)+1)}
	for name, record := range state.Packages {
		record.Commands = append([]string(nil), record.Commands...)
		if record.Previous != nil {
			previous := *record.Previous
			previous.Commands = append([]string(nil), previous.Commands...)
			record.Previous = &previous
		}
		if record.Migration != nil {
			migration := *record.Migration
			record.Migration = &migration
		}
		copy.Packages[name] = record
	}
	return copy
}

func sortedNames(packages map[string]packageRecord) []string {
	names := make([]string, 0, len(packages))
	for name := range packages {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func shortRevision(rev string) string {
	if len(rev) > 7 {
		return rev[:7]
	}
	return rev
}
