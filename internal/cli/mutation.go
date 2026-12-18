package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/nix"
)

func beginMutation() (userPaths, func(), lockState, int) {
	return openPackages(false)
}

func openPackages(preview bool) (userPaths, func(), lockState, int) {
	if err := nix.CheckInstallRecord(); err != nil {
		console.Error("Package changes are paused", err)
		return userPaths{}, nil, lockState{}, 1
	}
	paths, err := pathsForUser()
	if err != nil {
		console.Error("Cannot locate the NixMug state directory", err)
		return userPaths{}, nil, lockState{}, 1
	}
	unlock := func() {}
	if !preview {
		unlock, err = lockUser(paths)
		if err != nil {
			console.Error("Could not lock user state", err)
			return userPaths{}, nil, lockState{}, 1
		}
	}
	state, err := loadState(paths)
	if err != nil {
		unlock()
		console.Error("Could not read NixMug state", err)
		return userPaths{}, nil, lockState{}, 1
	}
	paths.config, err = readConfig(paths)
	if err != nil {
		unlock()
		console.Error("Cannot read config.toml", err)
		return userPaths{}, nil, lockState{}, 1
	}
	return paths, unlock, state, 0
}

func optionalRecord(record packageRecord, exists bool) *packageRecord {
	if !exists {
		return nil
	}
	return &record
}

func uniqueValidNames(names []string) ([]string, bool) { return validateNames(names, validPackageName) }

func validateNames(names []string, validName func(string) bool) ([]string, bool) {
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

func (paths userPaths) mug() string {
	command := "mug"
	if filepath.Base(os.Args[0]) == "nixmug" {
		// The installer keeps this entry point when another tool owns mug.
		command = "nixmug"
	}
	if paths.project != nil {
		if cwd, err := os.Getwd(); !console.Verbose && err == nil && cwd == paths.project.dir {
			return command + " --project ."
		}
		return command + " --project " + console.ShellQuote(paths.project.dir)
	}
	return command
}

func (paths userPaths) reportRetry(command string, names []string) {
	prefix := paths.mug()
	if command == "sync" {
		fmt.Fprintln(os.Stderr, "Retry: "+prefix+" sync")
		return
	}
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "Retry: %s %s %s\n", prefix, command, strings.Join(names, " "))
}

func reportRootFailure(name string, err error) {
	console.Error("Could not verify the saved copy of "+name+"."+console.DetailHint(), nil)
	console.Debugf("Nix root: %v\n", err)
}

func reportRootCleanupFailure(paths userPaths, name string, record packageRecord, err error) {
	root := packageRootForRecord(paths, record)
	console.Error("Cleanup incomplete for "+name+". The old copy is still protected at "+root, nil)
	console.Debugf("Nix root: %v\n", err)
	fmt.Fprintf(os.Stderr, "Check Nix references: nix-store --query --roots %s\n", console.ShellQuote(record.Output))
	fmt.Fprintf(os.Stderr, "After checking the references and link target, remove only this managed link: rm %s\n", console.ShellQuote(root))
}

func (paths userPaths) scope() string {
	if paths.project != nil {
		return "Project  " + paths.project.dir
	}
	if console.Verbose {
		return "User  " + paths.BinDir
	}
	return "User tools"
}
