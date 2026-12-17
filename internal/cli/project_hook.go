package cli

import (
	_ "embed"
	"fmt"
	"os"
	"strings"

	"nixmug/internal/console"
)

//go:embed hooks/project.fish
var fishHook string

//go:embed hooks/project.sh
var posixHook string

func projectHook(args []string) int {
	if len(args) == 1 && args[0] == "--environment" {
		printTrustedEnvironment()
		return 0
	}
	if len(args) != 1 || args[0] != "fish" && args[0] != "bash" && args[0] != "zsh" {
		return console.UsageError("mug hook fish | zsh | bash")
	}
	exe, err := os.Executable()
	if err != nil || !safeInventoryText(exe) {
		console.Error("Cannot determine the NixMug executable", err)
		return 1
	}
	hook, quoted := posixHook, console.ShellQuote(exe)
	if args[0] == "fish" {
		hook = fishHook
		quoted = "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(exe) + "'"
	}
	fmt.Print(strings.ReplaceAll(hook, "@MUG@", quoted))
	return 0
}

// This is data, never shell source. Only consult a checkout after finding a
// local approval for this exact directory. No parent search or Nix calls.
func printTrustedEnvironment() {
	paths, err := projectPaths(".")
	if err != nil || !safeInventoryText(paths.BinDir) {
		return
	}
	approved, err := readTransferFile(paths.StateDir, projectTrust, 64)
	if err != nil || len(approved) != 64 {
		return
	}
	paths.config, err = paths.project.load()
	if err != nil || string(approved) != paths.project.approval() {
		return
	}
	state, err := loadState(paths)
	if err != nil || checkProjectLinks(paths, state) != nil || checkProject(paths, state) != nil {
		return
	}
	fmt.Println("PATH=" + paths.BinDir)
	for _, key := range sortedKeys(paths.config.env) {
		fmt.Println(key + "=" + paths.config.env[key])
	}
}
