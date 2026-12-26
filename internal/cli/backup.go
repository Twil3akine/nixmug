package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"nixmug/internal/backup"
	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/userdir"
)

const backupHelp = `Private recovery copies
  mug backup create                          Save Nix and NixMug config and records
  mug backup list [-v]                       List backups, newest first. Add -v for IDs
  mug backup verify [NAME]                   Check integrity and compare current files
  mug backup restore NAME --to NEW_DIRECTORY [--generation ID]
  mug backup prune --keep COUNT [--apply]    Retain configured and recent copies

Restore always writes to a new directory. It never activates a system,
replaces an app or changes user settings. Use "config" for the settings group.`

func backupStore(paths userPaths) backup.Store {
	return backup.Store{Home: paths.Home, Dir: filepath.Join(paths.StateDir, "backups")}
}

func backupCommand(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Println(backupHelp)
		return 0
	}
	keep := 0
	apply := false
	switch {
	case (args[0] == "create" || args[0] == "list") && len(args) == 1:
		apply = args[0] == "create"
	case args[0] == "verify" && (len(args) == 1 || len(args) == 2 && userdir.ValidName(args[1])):
	case args[0] == "restore" && (len(args) == 4 || len(args) == 6 && args[4] == "--generation" && backup.ValidID(args[5])) &&
		userdir.ValidName(args[1]) && args[2] == "--to" && args[3] != "" && !strings.HasPrefix(args[3], "-"):
	case args[0] == "prune" && (len(args) == 3 || len(args) == 4 && args[3] == "--apply") && args[1] == "--keep":
		var err error
		keep, err = strconv.Atoi(args[2])
		if err != nil || keep < 1 {
			return console.UsageError("use --keep with a positive number")
		}
		apply = len(args) == 4
	default:
		return console.UsageError(backupHelp)
	}
	paths, err := pathsForUser()
	if err != nil {
		console.Error("Cannot locate backups", err)
		return 1
	}
	if apply {
		unlock, err := lockUser(paths)
		if err != nil {
			console.Error("Cannot lock backups", err)
			return 1
		}
		defer unlock()
	}
	paths.config, err = readConfig(paths)
	// An invalid config must not prevent recovery of an earlier one.
	if err != nil && args[0] != "list" && args[0] != "restore" && args[0] != "verify" {
		console.Error("Cannot read config.toml", err)
		return 1
	}
	if err := runBackup(paths, args, keep, apply, err); err != nil {
		console.Error("Backup", err)
		return 1
	}
	return 0
}

func (cfg *userConfig) savedCopies() map[string]string {
	if cfg == nil {
		return nil
	}
	if len(cfg.archived) == 0 {
		return cfg.recovery
	}
	copies := maps.Clone(cfg.archived)
	maps.Copy(copies, cfg.recovery)
	return copies
}

func runBackup(paths userPaths, args []string, keep int, apply bool, configErr error) error {
	store := backupStore(paths)
	active := paths.config.savedCopies()
	switch args[0] {
	case "create":
		id, err := saveConfigBackup(paths)
		if err == nil {
			fmt.Println("Saved a configuration backup.")
			console.Debugf("Backup ID: %s\n", id)
		}
		return err
	case "prune":
		removed, err := store.Prune(keep, active, apply)
		if err != nil {
			return err
		}
		action := "Would remove"
		if apply {
			action = "Removed"
		}
		for _, v := range removed {
			fmt.Println(action, v.Name, v.Time.Format("2006-01-02 15:04:05"))
			console.Debugf("  Backup ID: %s\n", v.ID)
		}
		fmt.Printf("%s %d generations. Configured recovery copies are protected.\n", action, len(removed))
		return nil
	}
	versions, err := store.History()
	if err != nil {
		return err
	}
	if args[0] == "list" {
		for _, v := range versions {
			mark := ""
			if active[v.Name] == v.ID {
				mark = "  configured"
				if paths.config.archived[v.Name] == v.ID {
					mark = "  archive only"
				}
			}
			if console.Verbose {
				mark = " " + v.ID + mark
			}
			fmt.Printf("%s  %-22s%s\n", v.Time.Format("2006-01-02 15:04:05"), v.Name, mark)
		}
		if len(versions) == 0 {
			fmt.Println("No backups yet.")
		}
		return nil
	}
	if args[0] == "verify" {
		checked, verified := 0, 0
		var failures error
		if configErr != nil {
			failures = fmt.Errorf("cannot compare live files because config.toml is unreadable: %w", configErr)
		}
		checkedConfig := false
		for _, v := range versions {
			if len(args) == 2 && v.Name != args[1] {
				continue
			}
			checked++
			latestConfig := v.Name == "config" && !checkedConfig
			checkedConfig = checkedConfig || latestConfig
			g, e := store.Load(v.Name, v.ID)
			if e == nil {
				e = store.Verify(g)
			}
			if e != nil {
				failures = errors.Join(failures, fmt.Errorf("%s: stored generation %.12s failed verification: %w", v.Name, v.ID, e))
				continue
			}
			verified++
			console.Debugf("Verified %s %s (%d items)\n", v.Name, v.ID[:12], len(g.Items))
			if latestConfig && configErr == nil {
				notice, err := compareConfig(paths, g, true)
				switch {
				case err != nil:
					failures = errors.Join(failures, fmt.Errorf("cannot compare current configuration: %w", err))
				case notice != "":
					failures = errors.Join(failures, errors.New(notice))
				default:
					fmt.Println("Configuration matches the latest backup.")
				}
			}
			if active[v.Name] == v.ID && paths.config.archived[v.Name] == "" {
				if err := checkLocalRecovery(paths, g, true); err != nil {
					failures = errors.Join(failures, fmt.Errorf("%s: stored copy verified, live files differ or could not be checked: %w. Review mug doctor", v.Name, err))
				}
			}
		}
		if checked == 0 {
			return errors.New("no matching generation")
		}
		fmt.Printf("Stored backups verified: %d of %d.\n", verified, checked)
		for name, id := range active {
			if len(args) == 1 || name == args[1] {
				if _, e := store.Load(name, id); e != nil {
					failures = errors.Join(failures, e)
				}
			}
		}
		return failures
	}
	id := active[args[1]]
	if len(args) == 6 {
		id = args[5]
	}
	for _, v := range versions {
		if v.Name == args[1] && (id == "" || id == v.ID) {
			g, err := store.Load(v.Name, v.ID)
			if err != nil {
				return err
			}
			dest, err := filepath.Abs(args[3])
			if err != nil {
				return err
			}
			if err := store.Restore(g, dest); err != nil {
				return err
			}
			fmt.Println("Restored a verified copy in", dest)
			if g.Name == "config" {
				for _, item := range g.Items {
					if item.Kind == "file" {
						reportRestoreMode(paths.Home, item)
					}
				}
			}
			return nil
		}
	}
	return errors.New("no matching generation")
}

func saveConfigBackup(paths userPaths) (string, error) {
	if _, err := os.Lstat(filepath.Join(paths.StateDir, "apps", "apps.json")); !os.IsNotExist(err) {
		_, unlock, err := macapp.LockRecords()
		if err != nil {
			return "", err
		}
		defer unlock()
	}
	inputs, err := configInputs(paths, true)
	if err != nil {
		return "", err
	}
	id, err := backupStore(paths).Save("config", inputs)
	if err == nil {
		for _, in := range inputs {
			reportRestoreMode(paths.Home, in.Item)
		}
	}
	return id, err
}

func reportRestoreMode(home string, item backup.Item) {
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return
	}
	src := filepath.Join(realHome, item.Path)
	if real, err := filepath.EvalSymlinks(src); err != nil || real != src {
		return
	}
	if st, err := os.Lstat(src); err == nil && st.Mode().IsRegular() {
		if current := st.Mode().Perm(); current != item.Mode && current&0755 == item.Mode {
			fmt.Printf("  Permissions  %s  current %04o · restored copy %04o (group and other write access removed)\n", terminalText(item.Path), current, item.Mode)
		}
	}
}

// Saving and comparing must consider exactly the same files and exclusions.
func configInputs(paths userPaths, reportSkipped bool) ([]backup.Input, error) {
	var inputs []backup.Input
	add := func(path string) error {
		rel, err := filepath.Rel(paths.Home, path)
		if err != nil {
			return err
		}
		in, err := backup.Inspect(path, rel, "file")
		if err == nil {
			inputs = append(inputs, in)
		}
		return err
	}
	for _, path := range []string{configPath(paths), paths.LockFile, filepath.Join(paths.StateDir, "apps", "apps.json")} {
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			continue
		}
		if err := add(path); err != nil {
			return nil, err
		}
	}
	nix := filepath.Join(paths.Home, ".config", "nix")
	if _, err := os.Lstat(nix); !os.IsNotExist(err) {
		if err := filepath.WalkDir(nix, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				if path == nix {
					return errors.New("~/.config/nix must be a directory to back it up")
				}
				if reportSkipped && !(d.Type()&os.ModeSymlink != 0 && strings.HasPrefix(d.Name(), "result")) {
					rel, _ := filepath.Rel(paths.Home, path)
					fmt.Printf("  Skipped  %s (only regular files are saved)\n", terminalText(rel))
				}
				return nil
			}
			return add(path)
		}); err != nil {
			return nil, err
		}
	}
	return inputs, nil
}

func configDifference(paths userPaths, saved backup.Generation) (string, error) {
	return compareConfig(paths, saved, false)
}

func compareConfig(paths userPaths, saved backup.Generation, showModes bool) (string, error) {
	inputs, err := configInputs(paths, showModes)
	if err != nil {
		return "", err
	}
	old := make(map[string]backup.Item, len(saved.Items))
	for _, item := range saved.Items {
		old[item.Path] = item
	}
	added, changed := 0, 0
	for _, in := range inputs {
		if item, ok := old[in.Path]; !ok {
			added++
			console.Debugf("New      %s\n", terminalText(in.Path))
		} else if item != in.Item {
			changed++
			console.Debugf("Changed  %s\n", terminalText(in.Path))
		} else if showModes {
			reportRestoreMode(paths.Home, item)
		}
		delete(old, in.Path)
	}
	for _, path := range sortedKeys(old) {
		console.Debugf("Removed  %s\n", terminalText(path))
	}
	total := added + changed + len(old)
	if total == 0 {
		return "", nil
	}
	next := "Run mug backup create."
	if len(inputs) == 0 {
		next = "No configuration files remain. Review mug backup list before restoring."
	}
	return fmt.Sprintf("Unsaved configuration changes: %d (%d new, %d changed, %d removed). %s", total, added, changed, len(old), next), nil
}

func parseRecovery(table map[string]any) (map[string]string, error) {
	out := map[string]string{}
	for name, raw := range table {
		id, ok := raw.(string)
		if !userdir.ValidName(name) || name == "config" || !ok || !backup.ValidID(id) {
			return nil, fmt.Errorf("invalid recovery entry %q", name)
		}
		out[name] = id
	}
	return out, nil
}

// Some apps (e.g. OrbStack) forward ~/.local/bin through their own bin
// directory. Check the exact launcher, since distinct commands can share
// one executable. This does not grant ownership for removal or migration.
func forwardedLauncher(home, path string, it backup.Item) bool {
	if it.Kind != "link" || filepath.Dir(it.Path) != ".local/bin" {
		return false
	}
	forward, err := os.Readlink(path)
	if err != nil || !filepath.IsAbs(forward) || filepath.Clean(forward) != forward ||
		filepath.Base(forward) != filepath.Base(it.Path) {
		return false
	}
	dir := filepath.Dir(forward)
	if filepath.Base(dir) != "bin" || !userdir.Within(home, dir) {
		return false
	}
	for ; dir != home; dir = filepath.Dir(dir) {
		if userdir.VerifyDirectory(dir, false) != nil {
			return false
		}
	}
	return it.Match(forward) == nil
}

func checkLocalRecovery(paths userPaths, g backup.Generation, deep bool) error {
	for _, it := range g.Items {
		target := filepath.Join(paths.Home, it.Path)
		if it.Kind == "bundle" {
			if snapshotLocation(paths, it) == "" {
				return errors.New("invalid app location")
			}
			target = snapshotLocation(paths, it)
			if !deep {
				info, err := os.Lstat(target)
				if err != nil || !info.IsDir() {
					return fmt.Errorf("missing local app %q", target)
				}
				continue
			}
		}
		if err := it.Match(target); err != nil && !forwardedLauncher(paths.Home, target, it) {
			return err
		}
		if it.Kind == "link" {
			if st, err := os.Stat(target); err != nil || !st.Mode().IsRegular() {
				return fmt.Errorf("missing link target for %s", target)
			}
		}
	}
	return nil
}
