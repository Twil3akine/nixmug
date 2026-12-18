package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"nixmug/internal/console"
	"nixmug/internal/nix"
)

const projectHelp = `Usage: mug --project DIRECTORY COMMAND

  add NAME... [--as COMMAND]    Install tools for this project
  list [NAME...]               List local project tools
  update [NAME...]             Check these packages for updates
  upgrade [NAME...]            Upgrade and update the shared lock
  rollback NAME [--generation N]  Restore a saved version and request
  remove NAME... [--dry-run]   Preview or remove project tools
  sync [--dry-run]             Reproduce nixmug.toml and nixmug.lock
  doctor                       Check project files and commands
  run COMMAND [ARGS...]        Run with project tools and environment
  trust | untrust              Allow or revoke shell switching here

Use a trusted checkout. The project cannot install Mac apps or change global links.`

func projectCommand(args []string) int {
	if len(args) == 0 || args[0] == "--help" || len(args) == 2 && (args[1] == "--help" || args[1] == "help") {
		fmt.Println(projectHelp)
		return 0
	}
	if len(args) < 2 || strings.HasPrefix(args[0], "-") {
		return console.UsageError(projectHelp)
	}
	cmd, rest := args[1], args[2:]
	preview := cmd == "sync" && len(rest) == 1 && rest[0] == "--dry-run"
	if cmd == "remove" {
		var bad bool
		rest, preview, bad = removeOptions(rest)
		if bad {
			return console.UsageError(projectHelp)
		}
	}
	switch cmd {
	case "add", "install", "remove", "upgrade", "list", "update", "run":
	case "sync", "doctor", "trust", "untrust":
		if len(rest) > 0 && !preview {
			return console.UsageError(projectHelp)
		}
	case "rollback":
		if rollbackGeneration(rest) < 1 {
			return console.UsageError(projectHelp)
		}
	default:
		return console.UsageError(projectHelp)
	}
	paths, err := projectPaths(args[0])
	if err != nil {
		console.Error("Cannot select project", err)
		return 1
	}
	if cmd == "untrust" {
		return setProjectTrust(paths, false)
	}
	if !preview && cmd != "list" && cmd != "run" && cmd != "doctor" && cmd != "update" {
		if err := nix.CheckInstallRecord(); err != nil {
			console.Error("Package changes are paused", err)
			return 1
		}
		unlock, err := lockUser(paths)
		if err != nil {
			console.Error("Cannot lock project", err)
			return 1
		}
		defer unlock()
	}
	paths.config, err = paths.project.load()
	if err != nil {
		console.Error("Cannot read project files", err)
		return 1
	}
	state, err := loadState(paths)
	if err == nil {
		err = checkProjectLinks(paths, state)
	}
	if err != nil {
		console.Error("Cannot verify project state", err)
		return 1
	}
	if cmd == "list" {
		return projectList(paths, state, rest, false)
	}
	if cmd == "sync" {
		if err := syncProject(paths, state, preview); err != nil {
			console.Error("Cannot sync project", err)
			return 1
		}
		return 0
	}
	fresh := paths.project.configData == nil && len(state.Packages) == 0 && (cmd == "add" || cmd == "install")
	if !fresh && !projectReady(paths, state) {
		return 1
	}
	switch cmd {
	case "add", "install":
		requests, failures := parseInstallRequests(rest)
		if len(requests) == 0 || len(failures) > 0 {
			return console.UsageError(projectHelp)
		}
		if err := nix.Require(); err != nil {
			console.Error("Run mug setup outside the project first", err)
			return 1
		}
		return installRequests(paths, state, requests, false)
	case "doctor":
		fmt.Println(paths.scope())
		fmt.Printf("Project ready. %d packages, %d environment variables.\n", len(state.Packages), len(paths.config.env))
		return 0
	case "update":
		return projectList(paths, state, rest, true)
	case "remove", "upgrade":
		all := cmd == "upgrade" && (len(rest) == 0 || len(rest) == 1 && rest[0] == "--all")
		if all {
			return upgradeSelected(paths, state, nil, true)
		}
		if cmd == "remove" {
			return removeSelected(paths, state, rest, preview)
		}
		valid, failed := validateNames(rest, validTarget)
		if failed || len(valid) == 0 {
			return console.UsageError(projectHelp)
		}
		return upgradeSelected(paths, state, valid, false)
	case "rollback":
		return rollbackSelected(paths, state, rest[0], rollbackGeneration(rest))
	case "trust":
		return setProjectTrust(paths, true)
	case "run":
		return runProject(paths, state, rest)
	}
	return console.UsageError(projectHelp)
}

func checkProjectLinks(paths userPaths, state lockState) error {
	for _, rec := range state.Packages {
		if rec.Migration != nil || rec.Source != "" || !storePathPattern.MatchString(rec.Output) {
			return errors.New("unexpected user or migration record in project")
		}
		for v := rec.Previous; v != nil; v = v.Previous {
			if !storePathPattern.MatchString(v.Output) {
				return errors.New("unexpected previous output in project")
			}
		}
	}
	entries, err := os.ReadDir(paths.BinDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if _, ok := findCommandOwner(state, entry.Name()); !ok {
			return fmt.Errorf("unmanaged file in project bin directory: %s", entry.Name())
		}
	}
	return nil
}

func projectList(paths userPaths, state lockState, args []string, update bool) int {
	if paths.project.configData == nil && len(state.Packages) == 0 {
		fmt.Println("No project registered here. Use " + paths.mug() + " add NAME.")
		return 0
	}
	if len(args) == 1 && args[0] == "--all" && update {
		args = nil
	}
	names, missing := listPackageNames(state, args)
	entries := make([]inventoryItem, 0, len(names))
	for _, name := range names {
		item := managedNixItem(name, state.Packages[name])
		entries = append(entries, item)
	}
	var warnings []string
	if update {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		warnings = checkNixInventory(ctx, entries)
	}
	fmt.Println("Project  " + paths.project.dir)
	table := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	if update {
		fmt.Fprintln(table, "PACKAGE\tVERSION\tLATEST\tSTATUS")
	} else {
		fmt.Fprintln(table, "PACKAGE\tVERSION\tCOMMANDS")
	}
	for _, item := range entries {
		rec := state.Packages[item.Name]
		if update {
			fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", item.Name, rec.listVersion(), item.Latest, item.Status)
		} else {
			request := packageRecordPackageName(item.Name, rec) + rec.VersionSpec
			fmt.Fprintf(table, "%s\t%s\t%s\n", request, rec.listVersion(), commandSummary(item.Name, rec))
			if console.Verbose {
				for v, n := rec.Previous, 1; v != nil; v, n = v.Previous, n+1 {
					fmt.Fprintf(table, "  Generation %d\t%s\t%s rollback %s --generation %d\n", n, packageRecordFromVersion(rec, *v).listVersion(), paths.mug(), item.Name, n)
				}
			}
		}
	}
	table.Flush()
	for _, warning := range warnings {
		fmt.Fprintln(os.Stderr, warning)
	}
	if !update && checkProject(paths, state) != nil {
		fmt.Println("Pending project changes. Review " + paths.mug() + " sync --dry-run.")
	}
	return exitCode(missing || len(warnings) > 0)
}
