// Package cli dispatches mug commands and coordinates per-user CLI packages.
package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"slices"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/nix"
)

// Run dispatches arguments after the executable name and returns the process exit code.
func Run(args []string) int {
	if len(args) == 0 {
		fmt.Print(console.Overview)
		return 0
	}
	args, verbose, err := verbosityOptions(args)
	if err != nil {
		return console.UsageError(err.Error())
	}
	previous := console.Verbose
	console.Verbose = verbose
	defer func() { console.Verbose = previous }()
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		if len(args) == 3 && args[1] == "app" && args[2] == "recovery" {
			fmt.Println(appRecoveryHelp)
			return 0
		}
		if len(args) > 1 {
			return commandHelp(args[1])
		}
		fmt.Print(console.Usage)
		return 0
	}
	if wantsHelp(args) {
		if len(args) > 1 && args[0] == "app" && args[1] == "recovery" {
			fmt.Println(appRecoveryHelp)
			return 0
		}
		return commandHelp(args[0])
	}

	switch args[0] {
	case "--project":
		return projectCommand(args[1:])
	case "search":
		return searchPackages(args[1:])
	case "completion":
		return completionCommand(args[1:])
	case "hook":
		return projectHook(args[1:])
	case "version", "--version", "-V":
		if len(args) != 1 {
			return console.UsageError(args[0] + " takes no arguments")
		}
		info, _ := debug.ReadBuildInfo()
		fmt.Println(buildLabel(releaseVersion, info))
		return 0
	case "backup":
		return backupCommand(args[1:])
	case "export":
		return exportCommand(args[1:])
	case "config":
		return configCommand(args[1:])
	case "pkg":
		return installerCommand(args[1:])
	case "store":
		return storeCommand(args[1:])
	case "service":
		return serviceCommand(args[1:])
	case "setup":
		if len(args) != 1 {
			return console.UsageError("setup takes no arguments")
		}
		return setupNix()
	case "install":
		return install(args[1:])
	case "add":
		return addCommand(args[1:])
	case "import":
		return importPackages(args[1:])
	case "upgrade":
		if len(args) > 1 && args[1] == "--external" {
			return externalChanges(args[2:], false)
		}
		if len(args) > 2 && args[1] == "--dry-run" && args[2] == "--external" {
			return externalChanges(append([]string{"--dry-run"}, args[3:]...), false)
		}
		for _, arg := range args[1:] {
			if arg == "--dry-run" {
				return console.UsageError("Use mug update [NAME...] to check for updates without applying them.")
			}
			if arg == "--external" {
				return console.UsageError("use mug upgrade --external --dry-run [NAME...]")
			}
		}
		return upgrade(args[1:])
	case "rollback":
		generation := rollbackGeneration(args[1:])
		if generation < 1 {
			return console.UsageError("rollback requires one valid package name and optional --generation 1 or 2")
		}
		return rollbackPackage(args[1], generation)
	case "list":
		if slices.Contains(args[1:], "--all") {
			return inventoryCLI(false, args[1:])
		}
		return listPackages(args[1:])
	case "update":
		return inventoryCLI(true, args[1:])
	case "doctor":
		if len(args) == 1 || len(args) == 2 && args[1] == "--json" {
			return doctorAll(len(args) == 2)
		}
		if len(args) != 2 || !validAppFilter(args[1]) {
			return console.UsageError("doctor requires one valid command name or managed app")
		}
		return doctorCommand(args[1])
	case "migrate":
		return migrateCommand(args[1:])
	case "remove":
		return removePackages(args[1:])
	case "sync":
		if len(args) > 1 && args[1] == "--from" {
			return restoreTransferCommand(args[2:])
		}
		if len(args) > 1 && args[1] == "--restore-apps" {
			return restoreAppsCommand(args[2:])
		}
		if len(args) > 1 && args[1] == "--recover" {
			return recoverCommand(args[2:])
		}
		if len(args) > 1 && args[1] == "--refresh-apps" {
			if len(args) == 3 && args[2] == "--dry-run" {
				return appAdoptAll(nil)
			}
			if len(args) != 2 {
				return console.UsageError("usage: mug sync --refresh-apps [--dry-run]")
			}
			return appAdoptAll([]string{"--apply"})
		}
		if len(args) > 1 && args[1] == "--external" {
			return externalChanges(args[2:], true)
		}
		if len(args) == 2 && args[1] == "--dry-run" {
			return previewSync(false)
		}
		if len(args) != 1 {
			return console.UsageError("usage: mug sync [--dry-run]")
		}
		return syncPackages()
	case "app":
		if len(args) > 1 && args[1] == "recovery" {
			return appRecoveryCommand(args[2:])
		}
		if len(args) > 1 && args[1] == "list" {
			return listManaged(args[2:], true)
		}
		if len(args) > 1 && args[1] == "restore" {
			return restoreManagedApp(args[2:])
		}
		if len(args) > 1 && args[1] == "snapshot" {
			return snapshotCommand(args[2:])
		}
		if len(args) > 2 && args[1] == "adopt" && args[2] == "--all" {
			return appAdoptAll(args[3:])
		}
		if len(args) >= 3 && (args[1] == "install" || args[1] == "import") {
			return registerApp(args[1:])
		}
		return macapp.Run(args[1:])
	case "run":
		return runPackageCLI(args[1:])
	default:
		return console.UsageError("unknown command: " + args[0])
	}
}

func runPackageCLI(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		return console.UsageError("run requires a package name")
	}
	name := args[0]
	if !validTarget(name) {
		fmt.Fprintf(os.Stderr, "Invalid package name: %s\n", name)
		return 1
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
	targets, err := resolvePackages(state, []string{name})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	name = targets[0]
	record := state.Packages[name]
	console.Debugf("Package: %s  %s\nOutput: %s\n", name, record.listVersion(), record.Output)
	if args[0] != name && slices.Contains(record.Commands, args[0]) {
		// A package can publish several tools. Run exactly the one requested.
		if err = verifyPackageRoot(paths, name, record); err == nil {
			target := commandTarget(paths, name, record, args[0])
			if _, statErr := os.Stat(target); errors.Is(statErr, os.ErrNotExist) {
				err = errors.New("recorded command is missing. Review mug sync --dry-run, then run mug sync")
			} else {
				cmd := exec.Command(target, args[1:]...)
				cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
				err = cmd.Run()
			}
		}
	} else if record.Source != "" {
		err = runCustom(paths, name, record, args[1:])
	} else {
		err = runPackage(packageAttribute(name, record), record.Revision, args[1:])
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			if exitErr.ExitCode() < 0 {
				return 1
			}
			return exitErr.ExitCode()
		}
		console.Error("Could not run "+name, err)
		return 1
	}
	return 0
}

func setupNix() int {
	_, err := nix.Ensure()
	if err != nil {
		console.Error("Could not finish preparing Nix", err)
		return 1
	}
	fmt.Println("Nix is ready.")
	return 0
}

func exitCode(failed bool) int {
	if failed {
		return 1
	}
	return 0
}
