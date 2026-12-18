package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nixmug/internal/backup"
)

func parentApp(target string) string {
	root, _, ok := strings.Cut(target, ".app/Contents/")
	if !ok {
		return ""
	}
	return root + ".app"
}

func localCommandOwner(paths userPaths, cmd string) (string, backup.Item) {
	cfg, err := readConfig(paths)
	if err != nil || cfg == nil {
		return "", backup.Item{}
	}
	for name, id := range cfg.recovery {
		g, err := backupStore(paths).Load(name, id)
		if err != nil {
			continue
		}
		for _, it := range g.Items {
			if it.Kind == "link" && it.Path == filepath.Join(".local/bin", cmd) {
				return name, it
			}
		}
	}
	return "", backup.Item{}
}

func localCommandMetadata(paths userPaths, candidate pathCandidate) (candidateMetadata, bool) {
	if filepath.Dir(candidate.path) != paths.BinDir {
		return candidateMetadata{}, false
	}
	name, link := localCommandOwner(paths, filepath.Base(candidate.path))
	if name == "" || link.Match(candidate.path) != nil {
		return candidateMetadata{}, false
	}
	bundle := parentApp(link.Target)
	real, err := filepath.EvalSymlinks(link.Target)
	if err != nil || real != candidate.resolvedPath || !strings.HasPrefix(real, bundle+"/") {
		return candidateMetadata{}, false
	}
	info, err := readInventoryPlist(context.Background(), bundle)
	if err != nil {
		return candidateMetadata{}, false
	}
	return candidateMetadata{Owner: ownerMugApp, Package: name, Version: info.Version, Evidence: "The configured app link resolves inside " + bundle}, true
}

// Preserve one row per installation, including its CLI aliases and the
// difference between a publisher archive and a local recovery copy.
func collectRecovery(ctx context.Context, paths userPaths, cfg *userConfig, report *inventoryReport, items []inventoryItem) []inventoryItem {
	store := backupStore(paths)
	byPath := map[string]int{}
	for i, it := range items {
		if it.Kind == "app" {
			byPath[it.Path] = i
		}
	}
	for _, name := range sortedKeys(cfg.recovery) {
		g, err := store.Load(name, cfg.recovery[name])
		if err != nil {
			report.Warnings = append(report.Warnings, "Cannot read recovery group "+name)
			continue
		}
		var files int
		var loose backup.Generation
		for _, entry := range g.Items {
			var path string
			switch entry.Kind {
			case "bundle":
				path = snapshotLocation(paths, entry)
			case "link":
				path = parentApp(entry.Target)
			case "file":
				loose.Items = append(loose.Items, entry)
				if strings.HasPrefix(entry.Path, "Library/Fonts/") {
					files++
				}
				continue
			}
			i, found := byPath[path]
			if !found {
				i = len(items)
				byPath[path] = i
				items = append(items, inventoryItem{Name: name, Source: "nixmug-local", Kind: "app", Path: path, Status: "missing", Next: "Inspect mug backup restore " + name + " --to NEW_DIRECTORY"})
			}
			it := &items[i]
			if name != it.Name && !slices.Contains(it.Aliases, name) {
				it.Aliases = append(it.Aliases, name)
			}
			if entry.Kind == "link" {
				if filepath.Dir(entry.Path) == ".local/bin" {
					it.Commands = append(it.Commands, filepath.Base(entry.Path))
				}
				// An intact launcher is expected to dangle when its app is
				// gone. A missing or replaced launcher is a separate issue.
				if _, err := os.Lstat(path); !os.IsNotExist(err) || entry.Match(filepath.Join(paths.Home, entry.Path)) != nil {
					loose.Items = append(loose.Items, entry)
				}
				continue
			}
			it.Source = "nixmug-local"
			info := "Local snapshot only. "
			if entry.Target != "" {
				info = "Reproducible from a pinned Nix output. "
				it.Source = "nixmug-output"
			}
			it.Notes = append(it.Notes, info+"Verify with mug backup verify "+name)
			ch, err := localChange(paths, name, entry)
			if err != nil {
				it.Status, it.Changed = "unknown", true
				it.Next = "Cannot read the saved app. Check mug backup verify " + name
				continue
			}
			it.Recorded, it.RecordedBuild = ch.oldVersion, ch.oldBuild
			live := inventoryPlist{ID: it.BundleID, Version: it.Version, Build: it.Build}
			_, status := ch.compareInstalled(live)
			if it.Status == "missing" {
				// The scan may have skipped a folder or a redirected path.
				live, status = ch.installed(ctx)
				it.BundleID, it.Version, it.Build = live.ID, live.Version, live.Build
				it.Status = ""
			} else if it.Status == "unknown" {
				status = appUnreadable
			}
			switch status {
			case appMissing:
				it.Status, it.Changed = "missing", true
				it.Next = "Review the saved copy with mug app recovery " + name
				if err := store.Verify(g); err != nil {
					report.Warnings = append(report.Warnings, "Cannot verify saved copy. Check mug backup verify "+name)
				}
			case appUnreadable, appDifferentID:
				it.Status, it.Changed = "unknown", true
				it.Next = status + ". Check the app and its location with mug app list"
			case appDifferentVersion, appDifferentBuild:
				it.Changed, it.refreshCandidate = true, true
				it.Next = "Review the installed app and its local snapshot"
			case appSameVersion:
				it.Changed = false
			}
		}
		if files > 0 {
			it := inventoryItem{Name: name, Source: "nixmug-local", Kind: "font", Status: "reference", Path: filepath.Join(paths.Home, "Library/Fonts"), Next: fmt.Sprintf("%d fonts in local recovery. Verify with mug backup verify %s", files, name)}
			if err := checkLocalRecovery(paths, loose, false); err != nil {
				it.Changed = true
				it.Status = "changed"
			}
			items = append(items, it)
		} else if err := checkLocalRecovery(paths, loose, false); err != nil {
			report.Warnings = append(report.Warnings, "Check local files with mug backup verify "+name)
		}
	}
	return items
}

// Use the same unambiguous name as list and doctor NAME, including apps
// with a separate launcher group. A link alone is not an app backup.
func missingAppHints(paths userPaths, items []inventoryItem) {
	missing := make(map[string]*inventoryItem)
	for i := range items {
		it := &items[i]
		if it.Kind == "app" && it.Status == "missing" && (it.app != nil || it.Recorded != "") {
			missing[it.Path] = it
		}
	}
	if len(missing) == 0 {
		return
	}
	apps, err := managedApps(paths)
	if err != nil {
		return
	}
	for _, app := range apps {
		if it := missing[app.path]; it != nil && !app.archived {
			it.Next = "Review the saved copy with mug app recovery " + app.lookupKey(apps)
		}
	}
}
