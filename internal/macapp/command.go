// Package macapp manages signed app bundles, restore images and update checks.
package macapp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"nixmug/internal/console"
	"nixmug/internal/userdir"
)

// Run handles the arguments following the app subcommand.
func Run(args []string, local ...SavedApp) int {
	if len(args) == 0 || args[0] == "help" {
		fmt.Println(`Manage macOS apps
  mug app list [-v] [NAME...]         Compare installed and saved versions
  mug remove NAME [--dry-run]         Move a managed app to the Trash and unregister it
  mug app install NAME                Use a catalog name or supported Cask token
  mug app install ./Example.dmg       Verify and install a local DMG or ZIP
  mug app install https://example.org/Example.dmg
  mug app import /Applications/Example.app [--from SOURCE]
  mug app adopt NAME [--from SOURCE]  Record a verified in-app update
  mug app adopt --all [--apply]       Preview or record all supported newer versions
  mug app snapshot NAME PATH [--store OUTPUT] [--apply]
                                      Keep a local copy or a matching Nix output
  mug app sync [NAME]                 Check apps and restore missing managed copies
  mug app recovery NAME [include | archive | forget] [--unlink] [--apply]
                                      Preview how to keep a missing app's copy
  mug app restore NAME [--previous | --generation N] --to NEW_DIR
                                      Restore a saved local copy separately
  mug app restore NAME [--previous | --generation N]
                                      Restore a managed release after confirmation

Import leaves the app in place and verifies its contents against a matching DMG or ZIP.
Use --from with cask:TOKEN, catalog:NAME, a local archive, or an HTTPS URL.
For imported or archive-only apps, restore shows the verified archive path.
For a saved PKG, use mug pkg restore NAME to retrieve the installer.

Adopt checks an existing record against the publisher's Sparkle or Electron
feed. Without a feed it can check a direct versioned URL or --from archive.`)
		return 0
	}
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return console.UsageError("app list takes no arguments")
		}
		return listApps()
	case "install":
		if len(args) != 2 || (!validAppName(args[1]) && !isDirectAppSource(args[1])) {
			return console.UsageError("app install requires one app name, DMG or ZIP path, or HTTPS URL")
		}
		return installApp(args[1], local...)
	case "adopt":
		if len(args) == 4 && args[2] == "--from" && validAppName(args[1]) && isDirectAppSource(args[3]) {
			return adoptRelease(args[1], args[3], nil)
		}
		if len(args) != 2 || !validAppName(args[1]) {
			return console.UsageError("app adopt requires one app name")
		}
		return adoptApp(args[1])
	case "import":
		if (len(args) != 2 && len(args) != 4) || (len(args) == 4 && args[2] != "--from") || !filepath.IsAbs(args[1]) || (len(args) == 4 && args[3] == "") {
			return console.UsageError("app import requires an absolute .app path and an optional --from source")
		}
		source := ""
		if len(args) == 4 {
			source = args[3]
		}
		return importApp(args[1], source, local...)
	case "restore":
		if len(args) < 2 || !validAppName(args[1]) || console.RestoreGeneration(args[2:]) < 0 {
			return console.UsageError("app restore requires an app name and optional --previous or --generation 1 or 2")
		}
		return restoreApp(args[1], console.RestoreGeneration(args[2:]))
	case "sync":
		if len(args) > 2 || len(args) == 2 && !validAppName(args[1]) {
			return console.UsageError("app sync accepts no target or one app name")
		}
		name := ""
		if len(args) == 2 {
			name = args[1]
		}
		return syncApps(name)
	default:
		return console.UsageError("unknown app subcommand: " + args[0])
	}
}

// LoadCatalog reads and validates optional per-user app definitions.
func LoadCatalog() (map[string]Distribution, error) {
	var data []byte
	var err error
	if appCatalogFile == "" {
		home, homeErr := os.UserHomeDir()
		if homeErr != nil {
			return nil, homeErr
		}
		data, err = userdir.ReadConfig(home, "catalog.json")
		if data == nil && err == nil {
			return map[string]Distribution{}, nil
		}
	} else {
		data, err = os.ReadFile(appCatalogFile)
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read app distribution definitions: %w", err)
	}
	var entries []Distribution
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("cannot parse app distribution definitions: %w", err)
	}
	if entries == nil {
		return nil, fmt.Errorf("catalog.json must contain an array")
	}
	out := make(map[string]Distribution, len(entries))
	for _, entry := range entries {
		if err := appSourceURLValidator(entry.DMGURL); err != nil {
			return nil, fmt.Errorf("invalid catalog download URL for %q: %w", entry.Name, err)
		}
		if !entry.AdHocSignature && !developerIDTeamPattern.MatchString(entry.SignatureTeamID) {
			return nil, fmt.Errorf("invalid signing team for %q", entry.Name)
		}
		if err := entry.validate(); err != nil {
			return nil, fmt.Errorf("invalid app definition %q: %w", entry.Name, err)
		}
		if _, ok := out[entry.Name]; ok {
			return nil, fmt.Errorf("duplicate app definition: %s", entry.Name)
		}
		out[entry.Name] = entry
	}
	return out, nil
}
func listApps() int {
	code := auditManagedApps(true, nil)
	if PrintCatalog() != 0 {
		return 1
	}
	return code
}

// PrintCatalog lists available personal definitions separately from installed apps.
func PrintCatalog() int {
	catalog, err := LoadCatalog()
	if err != nil {
		console.Error("cannot read app definitions", err)
		return 1
	}
	names := make([]string, 0, len(catalog))
	for n := range catalog {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return 0
	}
	fmt.Printf("\nPersonal catalog (%d)\n", len(names))
	for _, n := range names {
		d := catalog[n]
		if d.FeedURL != "" && console.Verbose {
			fmt.Printf("  %s  latest stable (%s)\n", n, d.FeedKind)
		} else if d.FeedURL != "" {
			fmt.Printf("  %s  latest stable\n", n)
		} else {
			fmt.Printf("  %s  %s\n", n, d.Version)
		}
	}
	fmt.Println("NixMug checks the DMG hash, bundle, and signature at install time.")
	return 0
}
