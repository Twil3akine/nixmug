package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/macos"
	"nixmug/internal/userdir"
)

var moveAppToTrash = macos.TrashBundle

func removeApp(paths userPaths, app managedApp, preview bool, output io.Writer) error {
	if app.section == "transfer_apps" {
		return fmt.Errorf("transferred copy only. Review mug app recovery %s", app.name)
	}
	if app.archived {
		return fmt.Errorf("archive only. Review mug app recovery %s", app.name)
	}
	if app.section != "app_store" {
		if _, err := os.Lstat(app.path); errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("app not found at the recorded path. Choose what to keep with mug app recovery %s", app.name)
		}
	}
	if !macos.HasExclusiveRename {
		return errors.New("app removal requires macOS with native support")
	}
	cfg := paths.config
	if app.section == "app_store" {
		items, err := storeApps(paths)
		if err != nil {
			return err
		}
		for _, it := range items {
			if it.BundleID == app.bundleID && it.Managed && it.Source == "app-store" && it.Status != "conflict" && it.Status != "missing" {
				if app.path != "" {
					return errors.New("several installed apps use this App Store ID")
				}
				app.path = it.Path
			}
		}
		if app.path == "" {
			return errors.New("cannot verify a unique App Store installation")
		}
	}
	if !strings.HasSuffix(app.path, ".app") || !(userdir.Within("/Applications", app.path) || userdir.Within(filepath.Join(paths.Home, "Applications"), app.path)) {
		return errors.New("removal is limited to recorded apps in /Applications or ~/Applications")
	}
	real, err := filepath.EvalSymlinks(app.path)
	info, statErr := os.Lstat(app.path)
	if err != nil || real != app.path || statErr != nil || !info.IsDir() {
		return errors.New("the app is missing, moved or linked")
	}
	check := func() error {
		current, err := os.Lstat(app.path)
		if err != nil || !os.SameFile(info, current) {
			return errors.New("the app changed during removal")
		}
		running, err := macos.RunningAppCode(app.bundleID)
		if err != nil {
			return err
		}
		if running.Found {
			return errors.New("quit the app before removing it")
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	next, links, err := app.removalRecovery(paths)
	if err != nil {
		return err
	}
	if console.Verbose {
		fmt.Fprintf(output, "  App  %s  %s\n  Registration  %s\n", app.path, app.bundleID, app.name)
	}
	if preview {
		if app.record != nil {
			if err := macapp.RemoveRecord(*app.record, nil); err != nil {
				return err
			}
		}
		fmt.Fprintf(output, "  Would move %s to Trash and stop managing it. Settings and data stay in place.\n", app.title)
		for _, link := range sortedKeys(links) {
			fmt.Fprintln(output, "  Would remove link ", link)
		}
		return nil
	}
	// Keep recoverable state until the OS accepts the Trash operation.
	move := func() error {
		if err := check(); err != nil {
			return err
		}
		if next != cfg {
			if err := writeConfig(paths, cfg.raw, next.raw); err != nil {
				return err
			}
		}
		if err := moveAppToTrash(app.path); err != nil {
			if next != cfg {
				return errors.Join(err, writeConfig(paths, next.raw, cfg.raw))
			}
			return err
		}
		if next != cfg {
			*cfg = *next
		}
		return nil
	}
	if app.record != nil {
		err = macapp.RemoveRecord(*app.record, move)
	} else {
		err = move()
	}
	if err != nil {
		return err
	}
	fmt.Printf("Moved %s to Trash. Settings and user data were kept.\n", app.title)
	for _, path := range sortedKeys(links) {
		if err := removeOwnedLink(path, links[path]); err != nil {
			return fmt.Errorf("app removed, check %s: %w", path, err)
		}
	}
	return nil
}

// A launcher can be stored separately from its app. Apply the same
// ownership checks to every active group before planning any removal.
func (app managedApp) removalRecovery(paths userPaths) (*userConfig, map[string]string, error) {
	cfg := paths.config
	groups, _, err := app.recoveryGroups(paths)
	if err != nil {
		return nil, nil, err
	}
	if app.section == "recovery" && groups[app.name] == "" {
		return nil, nil, errors.New("no matching local recovery record")
	}
	links := map[string]string{}
	for name, id := range groups {
		if cfg.archived[name] != "" {
			delete(groups, name)
			continue
		}
		g, err := backupStore(paths).Load(name, id)
		if err != nil {
			return nil, nil, err
		}
		for _, item := range g.Items {
			if item.Kind != "link" {
				continue
			}
			if err := userdir.VerifyDirectory(paths.BinDir, false); err != nil {
				return nil, nil, err
			}
			path := filepath.Join(paths.Home, item.Path)
			target, err := os.Readlink(path)
			if err != nil || filepath.Clean(target) != item.Target {
				return nil, nil, fmt.Errorf("cannot verify the recorded command link %s", path)
			}
			links[path] = target
		}
		if err := checkLocalRecovery(paths, g, true); err != nil {
			return nil, nil, fmt.Errorf("saved copy differs. Review mug sync --refresh-apps --dry-run: %w", err)
		}
	}
	next, err := app.recoveryConfig(cfg, groups, "forget")
	if err == nil && app.section == "app_store" {
		next, err = next.edit("app_store", app.name, "")
	}
	return next, links, err
}
