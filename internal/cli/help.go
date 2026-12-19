package cli

import (
	"fmt"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
)

// Parse only NixMug's own options. In particular, never consume a program's
// arguments or turn a missing option value into a different operation.
func verbosityOptions(args []string) ([]string, bool, error) {
	var result []string
	verbose := false
	for i, arg := range args {
		if arg == "--" {
			result = append(result, args[i:]...)
			break
		}
		if arg == "-v" || arg == "--verbose" {
			if verbose {
				return nil, false, fmt.Errorf("use -v or --verbose only once")
			}
			if i > 0 {
				switch args[i-1] {
				case "--project", "--from", "--to", "--as", "--host", "--flake", "--store", "--generation", "--keep", "--prefix", "--verify", "--targets", "--hook", "--require":
					return nil, false, fmt.Errorf("%s needs a value before %s", args[i-1], arg)
				}
			}
			verbose = true
			continue
		}
		if (len(result) == 1 && result[0] == "run") ||
			(len(result) == 3 && result[0] == "--project" && result[2] == "run") {
			result = append(result, args[i:]...)
			break
		}
		result = append(result, arg)
	}
	if len(result) == 0 {
		return nil, false, fmt.Errorf("choose a command with -v, for example mug list -v")
	}
	return result, verbose, nil
}

func wantsHelp(args []string) bool {
	// After a run target, all remaining arguments belong to the program.
	for i, arg := range args {
		if arg == "--help" || arg == "-h" {
			return true
		}
		if arg == "run" && (i == 0 || i == 2 && args[0] == "--project") {
			return i+1 < len(args) && (args[i+1] == "--help" || args[i+1] == "-h")
		}
	}
	return false
}

func commandHelp(name string) int {
	switch name {
	case "help":
		fmt.Print(console.Usage)
	case "add":
		fmt.Println(addHelp)
	case "migrate":
		fmt.Print(migrationHelp)
	case "export":
		fmt.Println(transferHelp)
	case "--project":
		fmt.Println(projectHelp)
	case "app":
		return macapp.Run([]string{"help"})
	case "backup":
		return backupCommand([]string{"help"})
	case "pkg":
		return installerCommand([]string{"help"})
	case "service":
		return serviceCommand([]string{"help"})
	case "store":
		return storeCommand([]string{"help"})
	default:
		reference, _, _ := strings.Cut(console.Usage, "\nExamples\n")
		found, matched := false, false
		for _, line := range strings.Split(reference, "\n") {
			if strings.HasPrefix(line, "    ") {
				if matched {
					fmt.Println(strings.TrimPrefix(line, "  "))
				}
				continue
			}
			matched = strings.HasPrefix(line+" ", "  mug "+name+" ")
			if matched {
				fmt.Println(strings.TrimSpace(line))
				found = true
			}
		}
		if !found {
			return console.UsageError("unknown command: " + name)
		}
		if name == "sync" {
			fmt.Println(`
On a fresh Mac, run mug sync --from DIRECTORY --verify SHA256 --dry-run.
Use the digest saved separately on the source Mac to check that the transfer
has not changed. Repeat without --dry-run to restore CLI tools and stage files.

A verified full transfer enables these separate previews:
  mug sync --restore-apps [NAME...] --dry-run   Skip archive-only apps unless named
  mug sync --external [NAME...] --dry-run       Compare versions and plan missing tools`)
		}
	}
	return 0
}
