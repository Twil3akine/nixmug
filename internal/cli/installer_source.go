package cli

import (
	"errors"
	"fmt"
	"os"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/versions"
)

type installerRequest struct {
	name string
	rec  macapp.Installer
}

func installerSourceCommand(args []string) int {
	paths, err := configuredPaths()
	if err != nil {
		console.Error("Cannot load installers", err)
		return 1
	}
	if args[0] == "track" {
		apply := len(args) == 4 && args[3] == "--apply"
		if !apply && len(args) != 3 {
			return console.UsageError("mug pkg track ID URL [--apply]")
		}
		if err := trackInstaller(paths, args[1], args[2], apply); err != nil {
			console.Error("Cannot track PKG", err)
			return 1
		}
		return 0
	}
	names, apply, err := selection(args[1:])
	if err != nil {
		return console.UsageError("mug pkg fetch (--all | ID...) [--apply]")
	}
	return refreshInstallers(paths, names, apply)
}

func trackInstaller(paths userPaths, name, source string, apply bool) error {
	cfg := paths.config
	rec, ok := cfg.installers[name]
	if !ok {
		return errors.New("import the matching signed installer before tracking its publisher")
	}
	version, err := rec.InstalledVersion(name)
	if err != nil {
		return err
	}
	url, err := macapp.InstallerURL(source, version)
	if err != nil {
		return err
	}
	fmt.Println("  Verify against", url)
	if !apply {
		fmt.Println("Preview only. Add --apply to verify the original file before saving the template.")
		return nil
	}
	dir, err := os.MkdirTemp("", "nixmug-publisher-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	rec.Source = source
	if err := rec.VerifySource(paths.StateDir, name, dir); err != nil {
		return err
	}
	next, err := cfg.edit("installers", name, "")
	if err != nil {
		return err
	}
	next, err = next.edit("installers", name, installerLine(name, rec))
	if err != nil {
		return err
	}
	unlock, err := lockUser(paths)
	if err != nil {
		return err
	}
	defer unlock()
	if err := writeConfig(paths, cfg.raw, next.raw); err != nil {
		return err
	}
	fmt.Printf("Verified %s against the saved PKG. Tracking %s.\n", version, name)
	return nil
}

func refreshInstallers(paths userPaths, names []string, apply bool) int {
	if paths.config == nil {
		return 0
	}
	records := paths.config.installers
	if len(names) == 0 {
		for _, name := range sortedKeys(records) {
			if records[name].Source != "" {
				names = append(names, name)
			}
		}
	} else {
		for _, name := range names {
			if records[name].Source == "" {
				return console.UsageError("select tracked installers from mug pkg list")
			}
		}
	}
	failed := false
	for _, name := range names {
		if err := fetchChangedInstaller(paths, name, records[name], apply); err != nil {
			console.Error("Kept "+name, err)
			failed = true
		}
	}
	if len(names) > 0 {
		fmt.Printf("Checked %d tracked installers.\n", len(names))
	}
	return exitCode(failed)
}

func fetchChangedInstaller(paths userPaths, name string, rec macapp.Installer, apply bool) error {
	if _, err := rec.StorePath(paths.StateDir); err != nil {
		return err
	}
	if rec.CheckInstalled() == nil {
		return nil
	}
	version, err := rec.InstalledVersion(name)
	if err != nil {
		return err
	}
	if versions.UpdateStatus(rec.Receipts[name], "", version, "") != "available" {
		return errors.New("installation differs without a comparable newer version")
	}
	url, err := macapp.InstallerURL(rec.Source, version)
	if err != nil {
		return err
	}
	fmt.Println("  Fetch", url)
	if !apply {
		fmt.Println("Preview only. Add --apply to verify and record this installer.")
		return nil
	}
	dir, err := os.MkdirTemp("", "nixmug-publisher-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path, err := macapp.FetchInstaller(dir, rec.Source, version)
	if err != nil {
		return err
	}
	return prepareSelectedInstaller("adopt", path, true, rec.App != "", &installerRequest{name, rec})
}
