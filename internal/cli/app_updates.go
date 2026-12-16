package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"nixmug/internal/backup"
	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/userdir"
	"nixmug/internal/versions"
)

type appChange struct {
	name, path, oldVersion, oldBuild string
	bundleID                         string
	record                           *macapp.Record
}

func appChanges(paths userPaths) (map[string]appChange, error) {
	records, warnings := macapp.InventoryRecords()
	if len(warnings) > 0 {
		return nil, errors.New(strings.Join(warnings, ", "))
	}
	changes := make(map[string]appChange)
	for path, rec := range records {
		changes[rec.Name] = appChange{rec.Name, path, rec.BundleVersion, rec.BundleBuild, rec.BundleID, &rec}
	}
	if paths.config != nil {
		store := backupStore(paths)
		for name, id := range paths.config.recovery {
			g, err := store.Load(name, id)
			if err != nil {
				return nil, err
			}
			for _, it := range g.Items {
				if it.Kind != "bundle" {
					continue
				}
				path, err := store.BundlePath(it)
				if err != nil {
					return nil, err
				}
				meta, err := readInventoryPlist(context.Background(), path)
				if err != nil {
					return nil, err
				}
				if _, exists := changes[name]; exists {
					return nil, fmt.Errorf("duplicate app name %s", name)
				}
				changes[name] = appChange{name, snapshotLocation(paths, it), meta.Version, meta.Build, meta.ID, nil}
			}
		}
	}
	return changes, nil
}

func snapshotLocation(paths userPaths, it backup.Item) string {
	if strings.HasPrefix(it.Path, "Home/Applications/") {
		return filepath.Join(paths.Home, strings.TrimPrefix(it.Path, "Home/"))
	}
	if strings.HasPrefix(it.Path, "Applications/") {
		return "/" + it.Path
	}
	return ""
}

func appAdoptAll(args []string) int {
	apply := len(args) == 1 && args[0] == "--apply"
	if len(args) != 0 && !apply {
		return console.UsageError("mug app adopt --all [--apply]")
	}
	paths, err := pathsForUser()
	if err == nil {
		paths.config, err = readConfig(paths)
	}
	if err != nil {
		console.Error("Cannot read configuration", err)
		return 1
	}
	changes, err := appChanges(paths)
	if err != nil {
		console.Error("Cannot read recovery records", err)
		return 1
	}
	failed, changed, adopted := 0, 0, 0
	for _, key := range sortedKeys(changes) {
		ch := changes[key]
		meta, err := readInventoryPlist(context.Background(), ch.path)
		if err != nil || meta.Version == "" || meta.Build == "" || ch.bundleID != meta.ID {
			fmt.Fprintf(os.Stderr, "  Check %s: missing or unrecognized app\n", ch.name)
			failed++
			continue
		}
		if ch.oldVersion == meta.Version && ch.oldBuild == meta.Build {
			continue
		}
		changed++
		fmt.Printf("  %s  %s (%s) -> %s (%s)\n", ch.name, ch.oldVersion, ch.oldBuild, meta.Version, meta.Build)
		if versions.UpdateStatus(ch.oldVersion, ch.oldBuild, meta.Version, meta.Build) != "available" {
			fmt.Println("    Kept the existing record. No comparable upgrade.")
			failed++
			continue
		}
		if !apply {
			continue
		}
		if ch.record != nil {
			if macapp.AdoptChanged(*ch.record) != 0 {
				failed++
				continue
			}
		} else if err := saveLocalApp(paths, ch.name, ch.path, true, true); err != nil {
			console.Error("Kept "+ch.name, err)
			failed++
			continue
		}
		adopted++
	}
	fmt.Printf("Checked %d apps. Changed %d, recorded %d, need attention %d.\n", len(changes), changed, adopted, failed)
	if !apply && changed > 0 {
		fmt.Println("Preview only. Run mug app adopt --all --apply to verify matching releases.")
	}
	pkgStatus := refreshInstallers(paths, nil, apply)
	return exitCode(failed != 0 || pkgStatus != 0)
}

func snapshotCommand(args []string) int {
	apply := len(args) == 3 && args[2] == "--apply"
	if len(args) != 2 && !apply || !userdir.ValidName(args[0]) || args[0] == "config" || !filepath.IsAbs(args[1]) {
		return console.UsageError("mug app snapshot NAME /absolute/Example.app [--apply]")
	}
	paths, err := pathsForUser()
	if err == nil {
		err = saveLocalApp(paths, args[0], args[1], apply, false)
	}
	if err != nil {
		console.Error("Cannot save local app", err)
		return 1
	}
	return 0
}

// A local snapshot is deliberately separate from a publisher archive. It
// can preserve ad-hoc apps but never gives them an automatic upgrade path.
func saveLocalApp(paths userPaths, name, path string, apply, batch bool) error {
	if apply {
		unlock, err := lockUser(paths)
		if err != nil {
			return err
		}
		defer unlock()
	}
	cfg, err := readConfig(paths)
	if err != nil {
		return err
	}
	if cfg == nil {
		return errors.New("run mug config init first")
	}
	rel := strings.TrimPrefix(path, "/")
	if userdir.Within(paths.Home, path) {
		rel = "Home/" + strings.TrimPrefix(path, paths.Home+"/")
	}
	if real, err := filepath.EvalSymlinks(path); err != nil || real != path || !strings.HasSuffix(path, ".app") ||
		!(strings.HasPrefix(rel, "Applications/") || strings.HasPrefix(rel, "Home/Applications/")) {
		return errors.New("use a real app in /Applications or ~/Applications")
	}
	if _, err := os.Lstat(filepath.Join(path, "Contents/_MASReceipt/receipt")); !os.IsNotExist(err) {
		return errors.New("use mug store for App Store software")
	}
	records, warnings := macapp.InventoryRecords()
	if len(warnings) > 0 || records[path].Name != "" || cfg.apps[name] != "" || cfg.providers[name].name != "" {
		return errors.New("conflicting management record")
	}
	meta, err := readInventoryPlist(context.Background(), path)
	if err != nil || meta.Build == "" || meta.Version == "" {
		return errors.New("no app identity, version or build")
	}
	store := backupStore(paths)
	var inputs []backup.Input
	previous := ""
	for key, id := range cfg.recovery {
		g, err := store.Load(key, id)
		if err != nil {
			return err
		}
		for _, it := range g.Items {
			if it.Kind == "bundle" && it.Path == rel && key != name {
				return fmt.Errorf("already managed as %s", key)
			}
			if key != name {
				continue
			}
			if it.Kind == "bundle" {
				if it.Path != rel || previous != "" {
					return errors.New("a different app is registered under this name")
				}
				old, e := store.BundlePath(it)
				if e != nil {
					return e
				}
				if err := it.Match(old); err != nil {
					return err
				}
				previous = old
				saved, e := readInventoryPlist(context.Background(), old)
				if e != nil || saved.ID != meta.ID {
					return errors.New("bundle identifier changed")
				}
				if saved.Version == meta.Version && saved.Build == meta.Build {
					if err := it.Match(path); err != nil {
						return errors.New("same release with different contents")
					}
					fmt.Println(name, "already matches the local recovery copy")
					return nil
				}
				if batch {
					if versions.UpdateStatus(saved.Version, saved.Build, meta.Version, meta.Build) != "available" {
						return errors.New("not a comparable update")
					}
					if err := macapp.CheckSnapshotSigner(old, path, meta.ID); err != nil {
						return err
					}
				}
				continue
			}
			src := filepath.Join(paths.Home, it.Path)
			if err := it.Match(src); err != nil {
				return err
			}
			if it.Kind == "link" {
				src = it.Target
			}
			inputs = append(inputs, backup.Input{Item: it, Source: src})
		}
	}
	if (batch || cfg.recovery[name] != "") && previous == "" {
		return errors.New("missing prior local app record")
	}
	in, err := backup.Inspect(path, rel, "bundle")
	if err != nil {
		return err
	}
	fmt.Printf("  Local copy only  %s  %s (%s)  %s\n", name, meta.Version, meta.Build, path)
	if !apply {
		fmt.Println("Preview only. Add --apply to save the existing local bundle without publisher verification.")
		return nil
	}
	id, err := store.Save(name, append(inputs, in))
	if err != nil {
		return err
	}
	copyPath, err := store.BundlePath(in.Item)
	if err != nil {
		return err
	}
	if copied, err := readInventoryPlist(context.Background(), copyPath); err != nil || copied != meta {
		return errors.New("app metadata changed during backup")
	}
	if batch {
		if err := macapp.CheckSnapshotSigner(previous, copyPath, meta.ID); err != nil {
			return err
		}
	}
	if err := in.Match(path); err != nil {
		return err
	}
	next := cfg
	if previous != "" {
		next, err = cfg.edit("recovery", name, "")
		if err != nil {
			return err
		}
	}
	next, err = next.edit("recovery", name, fmt.Sprintf("%s = %q", toml.Key{name}.String(), id))
	if err != nil {
		return err
	}
	if err := writeConfig(paths, cfg.raw, next.raw); err != nil {
		return err
	}
	fmt.Printf("Saved %s (local generation %.12s).\n", name, id)
	return nil
}
