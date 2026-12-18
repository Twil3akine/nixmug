package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"nixmug/internal/console"
)

func removeOptions(args []string) (names []string, preview, invalid bool) {
	for _, arg := range args {
		switch {
		case arg == "--dry-run" && !preview:
			preview = true
		case !validTarget(arg) && !validAppFilter(arg):
			return nil, false, true
		default:
			names = append(names, arg)
		}
	}
	return names, preview, len(names) == 0
}

func removePackages(args []string) int {
	var kind string
	var rest []string
	for _, arg := range args {
		if kind == "" && (arg == "--app" || arg == "--cli") {
			kind = arg
			continue
		}
		rest = append(rest, arg)
	}
	names, preview, invalid := removeOptions(rest)
	if invalid {
		return console.UsageError("usage: mug remove [--app | --cli] NAME... [--dry-run]")
	}
	paths, unlock, state, code := openPackages(preview)
	if code != 0 {
		return code
	}
	defer unlock()
	if kind == "--cli" {
		return removeSelected(paths, state, names, preview)
	}
	apps, err := managedApps(paths)
	if err != nil {
		console.Error("Cannot verify app targets. Use --cli for CLI tools only", err)
		return 1
	}
	var tools []string
	var selected []managedApp
	seen := map[string]bool{}
	for _, name := range names {
		found := matchingApps(apps, name)
		if kind != "--app" && len(found) == 0 {
			tools = append(tools, name)
			continue
		}
		if kind == "" && overlapsCLI(state, paths.config, name) {
			return console.UsageError(name + " matches a CLI tool and a Mac app. Choose --cli or --app.")
		}
		app, err := appChoice(found, name)
		if err != nil {
			console.Error("Cannot select app", err)
			return 1
		}
		key := app.section + "/" + app.name
		if !seen[key] {
			selected = append(selected, app)
			seen[key] = true
		}
	}
	if len(selected) == 0 {
		return removeSelected(paths, state, tools, preview)
	}
	if len(tools) != 0 {
		if _, err := resolvePackages(state, tools); err != nil {
			console.Error("Cannot remove", err)
			return 1
		}
	}
	var output io.Writer = io.Discard
	if preview {
		output = os.Stdout
	}
	if preview || len(selected) > 1 || len(tools) > 0 {
		for _, app := range selected {
			if err := removeApp(paths, app, true, output); err != nil {
				console.Error("Cannot remove "+app.title, err)
				return 1
			}
		}
	}
	if len(tools) > 0 && removeSelected(paths, state, tools, preview) != 0 {
		return 1
	}
	if preview {
		if len(tools) == 0 {
			fmt.Println("Preview only. No changes made.")
		}
		return 0
	}
	for _, app := range selected {
		if err := removeApp(paths, app, false, os.Stdout); err != nil {
			console.Error("Cannot remove "+app.title, err)
			return 1
		}
	}
	return 0
}

func overlapsCLI(state lockState, cfg *userConfig, name string) bool {
	if len(packageMatches(state, name, false)) > 0 {
		return true
	}
	for key, rec := range state.Packages {
		if strings.EqualFold(name, key) {
			return true
		}
		for _, cmd := range rec.Commands {
			if strings.EqualFold(name, cmd) {
				return true
			}
		}
	}
	if cfg != nil {
		for key := range cfg.packages {
			if strings.EqualFold(name, key) {
				return true
			}
		}
	}
	return false
}

func checkRemoval(paths userPaths, state lockState, name string, preview bool) error {
	old := state.Packages[name]
	if err := verifyPackageRoot(paths, name, old); err != nil {
		return err
	}
	for v := old.Previous; v != nil; v = v.Previous {
		if err := verifyPackageRoot(paths, name, packageRecordFromVersion(old, *v)); err != nil {
			return err
		}
	}
	if m := old.Migration; m != nil {
		needed, err := needsMigrationRestore(*m, os.Geteuid())
		if err != nil {
			return fmt.Errorf("Cannot safely restore the original npm link: %w", err)
		}
		if preview && needed {
			fmt.Printf("  Restore npm link  %s\n", m.Path)
		}
	}
	if paths.config != nil && paths.config.checkRecord(name, old) == nil {
		updated := cloneState(state)
		delete(updated.Packages, name)
		next, err := paths.config.packageEdit(name, updated)
		if err != nil {
			return err
		}
		if console.Verbose && next != paths.config {
			fmt.Printf("  Config entry  %s\n", name)
		}
	}
	if console.Verbose {
		fmt.Printf("  Nix root  %s\n", packageRootForRecord(paths, old))
		for v := old.Previous; v != nil; v = v.Previous {
			fmt.Printf("  Previous root  %s\n", filepath.Join(paths.StateDir, v.Root))
		}
	}
	if preview {
		var links []string
		for _, cmd := range old.Commands {
			path := filepath.Join(paths.BinDir, cmd)
			dst, err := os.Readlink(path)
			if err == nil && dst == commandTarget(paths, name, old, cmd) {
				links = append(links, cmd)
			} else if !os.IsNotExist(err) {
				fmt.Printf("  Keep external file  %s\n", path)
			}
		}
		fmt.Printf("  Would remove %s  %s", name, old.listVersion())
		if len(links) > 1 || len(links) == 1 && links[0] != name {
			fmt.Printf("  →  %s", strings.Join(links, ", "))
		}
		fmt.Println()
	}
	return nil
}

func removeSelected(paths userPaths, state lockState, targets []string, preview bool) int {
	valid, err := resolvePackages(state, targets)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println(paths.scope())
	for _, name := range valid {
		if err := checkRemoval(paths, state, name, preview); err != nil {
			console.Error("Cannot remove "+name, err)
			return 1
		}
	}
	if preview {
		fmt.Println("Preview only. No changes made.")
		return 0
	}
	failed := false
	var retryNames []string
	for _, name := range valid {
		old := state.Packages[name]
		if err := verifyPackageRoot(paths, name, old); err != nil {
			reportRootFailure(name, err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		restored := false
		if old.Migration != nil {
			var err error
			restored, err = ensureMigrationSourceRestored(*old.Migration, os.Geteuid())
			if err != nil {
				console.Error("Cannot safely restore the original npm link for "+name, err)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
		}
		undoRestore := func() {
			if restored {
				if err := removeMigrationSource(*old.Migration, os.Geteuid()); err != nil {
					console.Error("Could not undo restoration of the npm link for "+name, err)
				}
			}
		}
		rollback, err := applyPackageLinks(paths, name, &old, packageRecord{}, true)
		if err != nil {
			undoRestore()
			console.Error("Could not remove the published commands for "+name, err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		updated := cloneState(state)
		delete(updated.Packages, name)
		savePaths := paths
		if paths.config.checkRecord(name, old) != nil {
			// An edited declaration requests a replacement on the next sync.
			savePaths.config = nil
		}
		if err := savePackageChange(savePaths, updated, name); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				console.Error("Failed to roll back command links", rollbackErr)
				if restored {
					fmt.Fprintf(os.Stderr, "Kept the restored npm link at %s for recovery.\n", old.Migration.Path)
				}
			} else {
				undoRestore()
			}
			console.Error("Could not save user state", err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		state = updated
		cleanupFailed := false
		if err := forgetRoot(paths, old.Root, old.Output); err != nil {
			reportRootCleanupFailure(paths, name, old, err)
			failed = true
			cleanupFailed = true
		}
		for v := old.Previous; v != nil; v = v.Previous {
			previous := packageRecordFromVersion(old, *v)
			if err := forgetRoot(paths, previous.Root, previous.Output); err != nil {
				reportRootCleanupFailure(paths, name, previous, err)
				failed = true
				cleanupFailed = true
			}
		}
		if !cleanupFailed {
			fmt.Printf("%s removed\n", name)
		}
	}
	paths.reportRetry("remove", retryNames)
	return exitCode(failed)
}
