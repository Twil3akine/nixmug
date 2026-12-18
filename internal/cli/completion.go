package cli

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
)

//go:embed hooks/completions.fish
var fishCompletions string

func completionCommand(args []string) int {
	if len(args) == 1 && args[0] == "fish" {
		exe, err := os.Executable()
		if err != nil || !safeInventoryText(exe) {
			return 1
		}
		fmt.Print(strings.ReplaceAll(fishCompletions, "@MUG@", fishQuote(exe)))
		return 0
	}
	if (len(args) == 2 || len(args) == 3) && args[0] == "--targets" {
		var paths userPaths
		var err error
		if len(args) == 3 {
			paths, err = projectPaths(args[2])
		} else {
			paths, err = pathsForUser()
		}
		if err != nil {
			return 1
		}
		return completeTargets(paths, args[1])
	}
	return console.UsageError("usage: mug completion fish")
}

func fishQuote(value string) string {
	return "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(value) + "'"
}

// Completion must stay local. Only emit validated tokens and descriptions,
// never shell expressions or results from a provider or project hook.
func completeTargets(paths userPaths, kind string) int {
	choices := map[string]string{}
	if kind == "cli" || kind == "both" || kind == "inspect" {
		state, err := loadState(paths)
		if err != nil && kind == "cli" {
			return 1
		}
		for name, r := range state.Packages {
			choices[name] = "CLI tool"
			for _, cmd := range r.Commands {
				if cmd != name {
					choices[cmd] = name
				}
			}
		}
	}
	if paths.project == nil && (kind == "apps" || kind == "both" || kind == "inspect" || kind == "archives") {
		records, _ := macapp.InventoryRecords()
		addApp := func(title, id string) {
			choices[snapshotName(title+".app", id)] = title
			if short := appShortName(title); short != "" {
				choices[short] = title
			}
		}
		for _, r := range records {
			title := strings.TrimSuffix(filepath.Base(r.BundleName), ".app")
			if kind == "archives" {
				choices[r.Name] = title
			} else {
				addApp(title, r.BundleID)
			}
		}
		cfg, err := readConfig(paths)
		if kind != "archives" && err == nil && cfg != nil {
			for name, id := range cfg.recovery {
				g, err := backupStore(paths).Load(name, id)
				if err != nil {
					continue
				}
				for _, it := range g.Items {
					if it.Kind == "bundle" {
						title := strings.TrimSuffix(filepath.Base(it.Path), ".app")
						choices[name] = title
						addApp(title, name)
					}
				}
			}
			if kind == "inspect" {
				for id, rec := range cfg.installers {
					choices[id] = "Recovery PKG"
					if rec.App != "" {
						choices[snapshotName(rec.App, id)] = rec.App
					}
				}
			}
			for id, name := range cfg.storeApps {
				addApp(name, id)
			}
		}
	}
	for _, key := range sortedKeys(choices) {
		if validCommand(key) && safeInventoryText(choices[key]) {
			fmt.Printf("%s\t%s\n", key, choices[key])
		}
	}
	return 0
}
