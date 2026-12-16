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
		for _, entry := range g.Items {
			var path string
			switch entry.Kind {
			case "bundle":
				path = snapshotLocation(paths, entry)
			case "link":
				path = parentApp(entry.Target)
			case "file":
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
				continue
			}
			it.Source = "nixmug-local"
			info := "Local snapshot only. "
			if entry.Target != "" {
				info = "Reproducible from a pinned Nix output. "
				it.Source = "nixmug-output"
			}
			it.Notes = append(it.Notes, info+"Verify with mug backup verify "+name)
			src, err := store.BundlePath(entry)
			if err == nil {
				saved, e := snapshotMetadata(ctx, src)
				if e == nil && (it.BundleID == "" || saved.ID == it.BundleID) {
					it.Recorded, it.RecordedBuild = saved.Version, saved.Build
					it.Changed = it.Version != saved.Version || it.Build != saved.Build
					if it.Changed {
						it.Next = "Review the installed app and its local snapshot"
					}
					continue
				}
			}
			it.Status = "unknown"
			it.Changed = true
			it.Notes = append(it.Notes, "Cannot match this app to the backup")
		}
		if files > 0 {
			it := inventoryItem{Name: name, Source: "nixmug-local", Kind: "font", Status: "reference", Path: filepath.Join(paths.Home, "Library/Fonts"), Next: fmt.Sprintf("%d fonts in local recovery. Verify with mug backup verify %s", files, name)}
			if err := checkLocalRecovery(paths, g, false); err != nil {
				it.Changed = true
				it.Status = "changed"
			}
			items = append(items, it)
		} else if err := checkLocalRecovery(paths, g, false); err != nil && !os.IsNotExist(err) {
			report.Warnings = append(report.Warnings, "Check local files with mug backup verify "+name)
		}
	}
	return items
}
