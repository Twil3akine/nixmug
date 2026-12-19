package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/userdir"
	"nixmug/internal/versions"
)

const addHelp = `Usage:
  mug add NAME... [--as COMMAND]              Install CLI tools
  mug add /Applications/Example.app [--from SOURCE] [--apply]
  mug add FILE.pkg [--match-app] [--apply]    Keep a signed installer for an existing app
  mug add FILE.dmg | FILE.zip | HTTPS_URL     Review a new Mac app
  mug add --app NAME                         Look up a catalog app or Cask

Adding an existing app or PKG previews the recovery method. Add --apply to save it.
After an in-app update, use the same app path again to preview a new recovery copy.
A new app still needs confirmation. Your existing app and its data stay in place.
For a CLI attribute ending in .app, .pkg, .zip or .dmg, use mug install NAME.`

func addCommand(args []string) int {
	if len(args) == 0 {
		return console.UsageError(addHelp)
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "help") {
		fmt.Println(addHelp)
		return 0
	}
	target := args[0]
	if target == "--app" {
		if len(args) != 2 || !userdir.ValidName(args[1]) {
			return console.UsageError(addHelp)
		}
		return registerApp([]string{"install", args[1]})
	}
	if strings.HasPrefix(target, "https://") || strings.EqualFold(filepath.Ext(target), ".dmg") || strings.EqualFold(filepath.Ext(target), ".zip") {
		if len(args) != 1 {
			return console.UsageError(addHelp)
		}
		return registerApp([]string{"install", target})
	}
	ext := strings.ToLower(filepath.Ext(filepath.Clean(target)))
	if ext != ".app" && ext != ".pkg" {
		// Reject a mixed request before installing any of its CLI arguments.
		for _, arg := range args[1:] {
			switch strings.ToLower(filepath.Ext(arg)) {
			case ".app", ".pkg", ".dmg", ".zip":
				return console.UsageError(addHelp)
			}
		}
		return install(args)
	}
	apply := args[len(args)-1] == "--apply"
	if apply {
		args = args[:len(args)-1]
	}
	path, err := filepath.Abs(target)
	if err != nil || !safeInventoryText(path) {
		return console.UsageError(addHelp)
	}
	if ext == ".pkg" {
		if len(args) > 2 || len(args) == 2 && args[1] != "--match-app" {
			return console.UsageError(addHelp)
		}
		err = prepareInstaller("add", path, apply, len(args) == 2)
	} else {
		var from string
		if len(args) == 3 && args[1] == "--from" && args[2] != "" {
			from = args[2]
		} else if len(args) != 1 {
			return console.UsageError(addHelp)
		}
		err = addExistingApp(path, from, apply)
	}
	if err != nil {
		console.Error("Cannot add "+path, err)
		return 1
	}
	return 0
}

func ensureAddConfig(paths userPaths) error {
	unlock, err := lockUser(paths)
	if err != nil {
		return err
	}
	defer unlock()
	if cfg, err := readConfig(paths); err != nil || cfg != nil {
		return err
	}
	return initConfig(paths)
}

var appNameSeparator = regexp.MustCompile("[^a-z0-9_+-]+")

func snapshotName(path, id string) string {
	name := strings.Trim(appNameSeparator.ReplaceAllString(strings.ToLower(strings.TrimSuffix(filepath.Base(path), ".app")), "-"), "-")
	if !userdir.ValidName(name) || name == "config" {
		name = "app-" + appNameSeparator.ReplaceAllString(strings.ToLower(id), "-")
	}
	return name
}

func addExistingApp(path, from string, apply bool) error {
	paths, err := pathsForUser()
	if err != nil {
		return err
	}
	if real, e := filepath.EvalSymlinks(path); e != nil || real != path || !strings.HasSuffix(path, ".app") ||
		!(userdir.Within("/Applications", path) || userdir.Within(filepath.Join(paths.Home, "Applications"), path)) {
		return errors.New("use a real app under /Applications or ~/Applications")
	}
	meta, err := readInventoryPlist(context.Background(), path)
	if err != nil {
		return err
	}
	paths.config, err = readConfig(paths)
	if err != nil {
		return err
	}
	changes, err := appChanges(paths)
	if err != nil {
		return err
	}
	name := snapshotName(path, meta.ID)
	for _, ch := range changes {
		if ch.path != path || ch.archived {
			if err := ch.identity().CheckConflict(name, path, meta.ID); err != nil {
				return err
			}
			continue
		}
		if ch.bundleID != meta.ID || meta.Version == "" || meta.Build == "" && ch.oldBuild != "" {
			return errors.New("cannot verify the registered app identity and version")
		}
		if ch.oldVersion == meta.Version && ch.oldBuild == meta.Build {
			fmt.Printf("%s already has a recovery record for %s.\n", ch.displayName(), meta.Version)
			console.Debugf("Build: %s\n", meta.Build)
			return nil
		}
		if versions.UpdateStatus(ch.oldVersion, ch.oldBuild, meta.Version, meta.Build) != "available" {
			return errors.New("keeping the existing recovery record. No comparable upgrade")
		}
		if from != "" && ch.record == nil {
			return errors.New("cannot switch a local record to a publisher archive implicitly")
		}
		fmt.Printf("Refresh %s recovery: %s\n", ch.displayName(), ch.versionChange(meta.Version, meta.Build))
		if strings.HasPrefix(ch.savedPath, "/nix/store/") {
			fmt.Println("This switches recovery from a Nix output to a local app copy.")
		}
		if !apply {
			fmt.Println("Preview only. Add --apply to verify and record the release.")
			return nil
		}
		if ch.record == nil {
			return saveLocalApp(paths, ch.name, path, "", true, true)
		}
		code := 0
		if from == "" {
			code = macapp.AdoptChanged(*ch.record)
		} else {
			code = macapp.Run([]string{"adopt", ch.name, "--from", from})
		}
		if code != 0 {
			return errors.New("could not refresh the publisher archive")
		}
		return nil
	}
	receipt, err := os.Lstat(filepath.Join(path, "Contents/_MASReceipt/receipt"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if receipt != nil {
		if from != "" || !receipt.Mode().IsRegular() {
			return errors.New("expected an App Store app with a regular receipt and no --from")
		}
		if paths.config == nil {
			if apply {
				if err := ensureAddConfig(paths); err != nil {
					return err
				}
				paths.config, err = readConfig(paths)
			} else {
				paths.config, err = parseConfig(nil)
			}
			if err != nil {
				return err
			}
		}
		if err := manageStore(paths, "import", []string{meta.ID}, apply); err != nil {
			return err
		}
		if apply {
			fmt.Println("A full export keeps the App Store registration. Sign in on the new Mac to download the app.")
		}
		return nil
	}
	if paths.config != nil {
		for name, rec := range paths.config.installers {
			if rec.App != "" && path == filepath.Join("/Applications", rec.App) {
				if err := installerStatus(paths, rec); err != nil {
					if rec.Source == "" {
						return fmt.Errorf("review mug pkg adopt FILE.pkg --match-app: %w", err)
					}
					return fmt.Errorf("review mug pkg fetch %s: %w", name, err)
				}
				fmt.Println("Already covered by signed installer", name)
				return nil
			}
		}
	}
	if from == "" {
		catalog, err := macapp.LoadCatalog()
		if err != nil {
			return err
		}
		for name, d := range catalog {
			if d.BundleID == meta.ID && d.BundleName == filepath.Base(path) && d.BundleVersion == meta.Version && d.BundleBuild == meta.Build {
				from = "catalog:" + name
				break
			}
		}
	}
	if from != "" {
		if err := paths.config.checkTransferName(macapp.ImportName(from, meta.ID)); err != nil {
			return err
		}
		if !apply {
			fmt.Println("Preview only. Add --apply to verify the archive against the installed app before importing.")
			return nil
		}
		if registerApp([]string{"import", path, "--from", from}) != 0 {
			return errors.New("could not verify the archive")
		}
		fmt.Println("A full export includes the verified archive. Preview with mug export --dry-run.")
		return nil
	}
	if paths.config == nil && apply {
		if err := ensureAddConfig(paths); err != nil {
			return err
		}
	}
	return saveLocalApp(paths, name, path, "", apply, false)
}
