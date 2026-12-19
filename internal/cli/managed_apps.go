package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
)

// Only recorded apps and transfer choices belong here. A transferred copy
// has no installed path and never authorizes changes to an installed app.
type managedApp struct {
	appChange
	title, section string
}

func managedApps(paths userPaths) ([]managedApp, error) {
	changes, err := appChanges(paths)
	if err != nil {
		return nil, err
	}
	var apps []managedApp
	for _, ch := range changes {
		section := "recovery"
		if ch.record != nil {
			section = "apps"
		}
		title := strings.TrimSuffix(filepath.Base(ch.path), ".app")
		apps = append(apps, managedApp{ch, title, section})
	}
	if paths.config != nil {
		for name, mode := range paths.config.transferApps {
			if _, registered := changes[name]; !registered {
				ch := appChange{name: name, archived: mode == "archive"}
				apps = append(apps, managedApp{ch, name, "transfer_apps"})
			}
		}
		for id, title := range paths.config.storeApps {
			apps = append(apps, managedApp{appChange{name: id, bundleID: id}, title, "app_store"})
		}
	}
	sort.Slice(apps, func(i, j int) bool { return strings.ToLower(apps[i].title) < strings.ToLower(apps[j].title) })
	return apps, nil
}

func (app managedApp) label() string {
	switch app.section {
	case "apps":
		if app.record.Placement == "external" {
			return "In place"
		}
		return "NixMug"
	case "app_store":
		return "App Store"
	case "transfer_apps":
		return "Transferred copy"
	default:
		return "Local copy"
	}
}

func appShortName(title string) string {
	if words := strings.Fields(title); len(words) > 1 && len(words[0]) > 1 {
		return strings.ToLower(words[0])
	}
	return ""
}

func appKeys(title, id string) []string {
	return []string{title, title + ".app", id, snapshotName(title+".app", id), appShortName(title)}
}

func validAppFilter(s string) bool {
	return strings.TrimSpace(s) != "" && !strings.HasPrefix(s, "-") && !strings.Contains(s, "/") && safeInventoryText(s)
}

func (app managedApp) matches(target string) bool {
	if app.section == "transfer_apps" {
		return app.name == target
	}
	if strings.EqualFold(app.name, target) {
		return true
	}
	for _, key := range appKeys(app.title, app.bundleID) {
		if key != "" && strings.EqualFold(key, target) {
			return true
		}
	}
	return false
}

func matchingApps(apps []managedApp, target string) []managedApp {
	var out []managedApp
	for _, app := range apps {
		if app.matches(target) {
			// A transferred copy has no bundle ID to fall back to. Its exact
			// name takes precedence over another app's display-name aliases.
			if app.section == "transfer_apps" {
				return []managedApp{app}
			}
			out = append(out, app)
		}
	}
	return out
}

func appChoice(matches []managedApp, target string) (managedApp, error) {
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) == 0 {
		return managedApp{}, fmt.Errorf("no managed app named %q. Check mug app list", target)
	}
	var names []string
	for _, app := range matches {
		names = append(names, app.title+" ("+app.bundleID+")")
	}
	return managedApp{}, fmt.Errorf("%q matches several apps. Use a bundle ID: %s", target, strings.Join(names, ", "))
}

func (app managedApp) lookupKey(apps []managedApp) string {
	if app.section == "transfer_apps" {
		return app.name
	}
	key := snapshotName(app.title+".app", app.bundleID)
	if matches := matchingApps(apps, key); len(matches) != 1 || matches[0] != app {
		return app.bundleID
	}
	return key
}

// Listing reads metadata only. Never mount an archive or hash a whole app here.
// Doctor and export still verify the contents through stagedCopies.
func (a transferredApp) savedVersion() string {
	const unknown = "Saved (version unknown)"
	if real, err := filepath.EvalSymlinks(a.source); err != nil || real != a.source {
		return "Check copy"
	}
	info, err := os.Lstat(a.source)
	if err != nil {
		return "Check copy"
	}
	if a.archive != nil {
		if !info.Mode().IsRegular() || info.Size() != a.archive.Bytes {
			return "Check copy"
		}
		return unknown
	}
	if !info.IsDir() {
		return "Check copy"
	}
	if meta, err := readInventoryPlist(context.Background(), a.source); err == nil && meta.Version != "" {
		return meta.Version
	}
	return unknown
}

func listApplications(paths userPaths, apps []managedApp, selected map[managedApp]bool, verbose bool) {
	if len(apps) == 0 {
		return
	}
	// The App Store lookup already reads metadata to detect duplicate bundle
	// IDs. Reuse it for this listing only. Mutations always inspect fresh files.
	store := map[string]inventoryItem{}
	installedApps := map[string]inventoryPlist{}
	for _, app := range apps {
		if app.section != "app_store" || len(selected) > 0 && !selected[app] {
			continue
		}
		items, warnings := collectInstalledApps(context.Background(), paths, nil)
		for _, it := range storeInventory(items, paths.config.storeApps, false) {
			if it.Managed && len(warnings) == 0 {
				store[it.BundleID] = it
			}
			if it.BundleID != "" && it.Version != "" && it.Status != "unknown" {
				installedApps[it.Path] = inventoryPlist{ID: it.BundleID, Version: it.Version, Build: it.Build}
			}
		}
		break
	}
	var transferred map[string]transferredApp
	if paths.config != nil && len(paths.config.transferApps) > 0 {
		// If the record cannot be read, the row shows "Check copy".
		_, transferred, _ = stagedRecords(paths, sortedKeys(paths.config.transferApps))
	}
	var changes []string
	var missing []managedApp
	table := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "\nMAC APP\tINSTALLED\tSAVED\tSTATUS\tSOURCE")
	for _, app := range apps {
		if len(selected) > 0 && !selected[app] {
			continue
		}
		key := app.lookupKey(apps)
		installed, saved := "—", app.oldVersion
		var status string
		if app.section == "transfer_apps" {
			saved, status = transferred[app.name].savedVersion(), recoveryMode(app.archived)
		} else if app.section == "app_store" {
			saved = "—"
			it, ok := store[app.bundleID]
			switch {
			case !ok:
				status = "Cannot check App Store"
			case it.Status == "missing":
				status = "Not installed"
			case it.Status == "conflict":
				status = "Check installed copies"
			default:
				installed, status = it.Version, "No saved copy"
			}
		} else {
			var live inventoryPlist
			var state string
			if meta, ok := installedApps[app.path]; ok {
				live, state = app.compareInstalled(meta)
			} else {
				live, state = app.installed(context.Background())
			}
			status = state
			if live.Version != "" {
				installed = live.Version
			}
			if state == appDifferentBuild {
				installed += " (" + live.Build + ")"
				if app.oldBuild != "" {
					saved += " (" + app.oldBuild + ")"
				}
			}
			switch {
			case app.archived:
				status = "Archive only"
			case state == appMissing:
				missing = append(missing, app)
			case state == appDifferentVersion || state == appDifferentBuild:
				changes = append(changes, app.path)
			}
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", terminalText(app.title), terminalText(installed), terminalText(saved), status, app.label())
		if verbose {
			if app.section == "app_store" {
				fmt.Fprintf(table, "  %s\n", app.bundleID)
				continue
			}
			if app.section == "transfer_apps" {
				fmt.Fprintf(table, "  ~/%s  ·  mug app recovery %s\n", recoveryFolder, app.name)
				continue
			}
			fmt.Fprintf(table, "  %s  %s  %s\n", app.name, app.bundleID, terminalText(app.path))
			if app.record != nil {
				for older, n := app.record.Previous, 1; older != nil; older, n = older.Previous, n+1 {
					fmt.Fprintf(table, "  Generation %d  %s  ·  mug app restore %s --generation %d\n", n, terminalText(older.BundleVersion), key, n)
				}
			}
		}
	}
	table.Flush()
	if len(changes) > 0 {
		fmt.Println("Preview recovery updates:", appRefreshHint(changes...))
	}
	for _, app := range missing {
		fmt.Println("Review the saved copy: mug app recovery", app.lookupKey(apps))
	}
}

func restoreManagedApp(args []string) int {
	if len(args) == 0 {
		return console.UsageError("usage: mug app restore NAME [--previous | --generation N] [--to NEW_DIRECTORY]")
	}
	paths, err := pathsForUser()
	if err == nil {
		paths.config, err = readConfig(paths)
	}
	var apps []managedApp
	if err == nil {
		apps, err = managedApps(paths)
	}
	if err != nil {
		console.Error("Cannot read app records", err)
		return 1
	}
	app, err := appChoice(matchingApps(apps, args[0]), args[0])
	if err != nil {
		console.Error("Cannot restore app", err)
		return 1
	}
	switch app.section {
	case "transfer_apps":
		if len(args) != 1 {
			return console.UsageError("preview a transferred copy with mug sync --restore-apps " + app.name + " --dry-run")
		}
		fmt.Printf("Preview restoring the transferred copy: mug sync --restore-apps %s --dry-run\n", app.name)
		return 0
	case "recovery":
		if len(args) == 1 {
			fmt.Printf("%s has a saved copy. Choose an empty destination with mug app restore %s --to NEW_DIRECTORY\n", app.title, app.lookupKey(apps))
			return 0
		}
		to := slices.Index(args, "--to")
		if to < 1 || to+1 >= len(args) || args[to+1] == "" || strings.HasPrefix(args[to+1], "-") {
			return console.UsageError("usage: mug app restore NAME [--previous | --generation N] --to NEW_DIRECTORY")
		}
		dest := args[to+1]
		options := append(slices.Clone(args[1:to]), args[to+2:]...)
		generation := console.RestoreGeneration(options)
		if generation < 0 {
			return console.UsageError("usage: mug app restore NAME [--previous | --generation N] --to NEW_DIRECTORY")
		}
		id, err := localAppGeneration(paths, app, generation)
		if err != nil {
			console.Error("Cannot select a saved app", err)
			return 1
		}
		return backupCommand([]string{"restore", app.name, "--to", dest, "--generation", id})
	case "app_store":
		if len(args) != 1 {
			return console.UsageError("usage: mug app restore NAME")
		}
		return storeCommand([]string{"sync", app.bundleID})
	default:
		return macapp.Run(append([]string{"restore", app.name}, args[1:]...))
	}
}

// A local backup group can outlive a registration. Only offer copies of the
// same app at the same location, and pass its exact generation ID to restore.
func localAppGeneration(paths userPaths, app managedApp, generation int) (string, error) {
	current := paths.config.savedCopies()[app.name]
	if generation == 0 {
		return current, nil
	}
	store := backupStore(paths)
	versions, err := store.History()
	if err != nil {
		return "", err
	}
	for _, v := range versions {
		if v.Name != app.name || v.ID == current {
			continue
		}
		group, err := store.Load(v.Name, v.ID)
		if err != nil {
			return "", err
		}
		for _, it := range group.Items {
			if it.Kind != "bundle" || snapshotLocation(paths, it) != app.path {
				continue
			}
			path, err := store.BundlePath(it)
			if err != nil {
				return "", err
			}
			meta, err := snapshotMetadata(context.Background(), path)
			if err != nil {
				return "", err
			}
			if meta.ID == app.bundleID {
				generation--
				if generation == 0 {
					return v.ID, nil
				}
				break
			}
		}
	}
	return "", errors.New("no matching saved generation. Check mug backup list")
}
