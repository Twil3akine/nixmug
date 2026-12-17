package cli

import (
	"fmt"
	"os"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/nix"
)

func beginMutation() (userPaths, func(), lockState, int) {
	if err := nix.CheckInstallRecord(); err != nil {
		console.Error("Package changes are paused", err)
		return userPaths{}, nil, lockState{}, 1
	}
	paths, err := pathsForUser()
	if err != nil {
		console.Error("Cannot locate the NixMug state directory", err)
		return userPaths{}, nil, lockState{}, 1
	}
	unlock, err := lockUser(paths)
	if err != nil {
		console.Error("Could not lock user state", err)
		return userPaths{}, nil, lockState{}, 1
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

func uniqueValidNames(names []string) ([]string, bool) {
	seen := make(map[string]bool)
	valid := make([]string, 0, len(names))
	failed := false
	for _, name := range names {
		if !validPackageName(name) {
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

// Check every requested target before changing the first one.
func checkInstalled(state lockState, names []string) error {
	for _, name := range names {
		if _, ok := state.Packages[name]; !ok {
			return fmt.Errorf("Package is not installed: %s", name)
		}
	}
	return nil
}

func (paths userPaths) mug() string {
	if paths.project != nil {
		return "mug --project " + console.ShellQuote(paths.project.dir)
	}
	return "mug"
}

func (paths userPaths) reportRetry(command string, names []string) {
	prefix := "nixmug"
	if paths.project != nil {
		prefix = paths.mug()
	}
	if command == "sync" {
		fmt.Fprintln(os.Stderr, "Retry: "+prefix+" sync")
		return
	}
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "Retry: %s %s %s\n", prefix, command, strings.Join(names, " "))
}

func reportRootCleanupFailure(paths userPaths, name string, record packageRecord, err error) {
	root := packageRootForRecord(paths, record)
	console.Error("GC root remains: "+root, err)
	fmt.Fprintf(os.Stderr, "Check Nix references: nix-store --query --roots %s\n", console.ShellQuote(record.Output))
	fmt.Fprintf(os.Stderr, "After checking the references and link target, remove only this managed link: rm %s\n", console.ShellQuote(root))
}
