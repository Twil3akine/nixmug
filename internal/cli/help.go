package cli

import (
	"fmt"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
)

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
		found := false
		for _, line := range strings.Split(console.Usage, "\n") {
			if strings.HasPrefix(line+" ", "  mug "+name+" ") {
				fmt.Println(strings.TrimSpace(line))
				found = true
			}
		}
		if !found {
			return console.UsageError("unknown command: " + name)
		}
	}
	return 0
}
