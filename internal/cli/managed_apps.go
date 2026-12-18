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

// This view is derived from the active records, never from a scan of arbitrary
// applications on the machine. A discovery result does not grant ownership.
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
	key := snapshotName(app.title+".app", app.bundleID)
	if len(matchingApps(apps, key)) != 1 {
		return app.bundleID
	}
	return key
}

func listApplications(apps []managedApp, names []string, verbose bool) {
	if len(apps) == 0 {
		return
	}
	table := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	defer table.Flush()
	fmt.Fprintln(table, "\nMAC APP\tRESTORE VERSION\tSOURCE\tNAME")
	for _, app := range apps {
		if len(names) > 0 && !slices.ContainsFunc(names, app.matches) {
			continue
		}
		version := app.oldVersion
		if version == "" {
			version = "—"
		}
		key := app.lookupKey(apps)
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", app.title, version, app.label(), key)
		if verbose {
			fmt.Fprintf(table, "  %s  %s  %s\n", app.name, app.bundleID, app.path)
			if app.record != nil {
				for older, n := app.record.Previous, 1; older != nil; older, n = older.Previous, n+1 {
					fmt.Fprintf(table, "  Generation %d  %s  ·  mug app restore %s --generation %d\n", n, terminalText(older.BundleVersion), key, n)
				}
			}
		}
	}
}

func restoreManagedApp(args []string) int {
	if len(args) == 0 {
		return console.UsageError("usage: mug app restore NAME [--previous | --generation N | --to NEW_DIRECTORY]")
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
	case "recovery":
		if len(args) == 1 {
			fmt.Printf("%s has a saved copy. Choose an empty destination with mug app restore %s --to NEW_DIRECTORY\n", app.title, app.lookupKey(apps))
			return 0
		}
		if len(args) < 3 || args[len(args)-2] != "--to" || console.RestoreGeneration(args[1:len(args)-2]) < 0 {
			return console.UsageError("usage: mug app restore NAME [--previous | --generation N] --to NEW_DIRECTORY")
		}
		generation := console.RestoreGeneration(args[1 : len(args)-2])
		id, err := localAppGeneration(paths, app, generation)
		if err != nil {
			console.Error("Cannot select a saved app", err)
			return 1
		}
		return backupCommand([]string{"restore", app.name, "--to", args[len(args)-1], "--generation", id})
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
	current := paths.config.recovery[app.name]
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
