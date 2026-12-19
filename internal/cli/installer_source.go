package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/versions"
)

type installerRequest struct {
	name string
	rec  macapp.Installer
}

func installerSourceCommand(args []string) int {
	paths, err := declarationPaths(!slices.Contains(args, "--apply"))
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
	if len(names) == 0 && len(paths.config.installers) == 0 {
		fmt.Println("No saved installers. Preview an import with mug pkg import FILE.pkg.")
		return 0
	}
	count, status := refreshInstallers(paths, names, apply)
	if !apply && count > 0 {
		fmt.Println("Preview only. Add --apply to verify and record the selected installers.")
	}
	return status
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
		if err := rec.CheckInstalled(); err != nil {
			return err
		}
		if _, err := rec.Restore(paths.StateDir); err != nil {
			return err
		}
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

func refreshInstallers(paths userPaths, names []string, apply bool) (int, int) {
	if paths.config == nil {
		return 0, 0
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
				return 0, console.UsageError("select tracked installers from mug pkg list")
			}
		}
	}
	candidates, failed := 0, 0
	for _, name := range names {
		changed, err := fetchChangedInstaller(paths, name, records[name], apply)
		if err != nil {
			console.Error("Check "+name, err)
			failed++
		} else if changed {
			candidates++
		}
	}
	if len(names) > 0 {
		label := "To verify"
		if apply {
			label = "Completed"
		}
		fmt.Printf("Checked %d tracked installers. %s %d, need attention %d.\n", len(names), label, candidates, failed)
	}
	return candidates, exitCode(failed != 0)
}

func fetchChangedInstaller(paths userPaths, name string, rec macapp.Installer, apply bool) (bool, error) {
	if _, err := rec.StorePath(paths.StateDir); err != nil {
		return false, err
	}
	if verified, err := rec.InspectInstalled(context.Background()); !verified || err == nil {
		return false, err
	}
	version, err := rec.InstalledVersion(name)
	if err != nil {
		return false, err
	}
	if versions.UpdateStatus(rec.Receipts[name], "", version, "") != "available" {
		return false, errors.New("installation differs without a comparable newer version")
	}
	url, err := macapp.InstallerURL(rec.Source, version)
	if err != nil {
		return false, err
	}
	label := installerRecord(paths, name, rec).displayName(console.Verbose)
	fmt.Printf("  %s  %s → %s\n", label, rec.Receipts[name], terminalText(version))
	if console.Verbose {
		fmt.Println("    Fetch", url)
	}
	if !apply {
		return true, nil
	}
	dir, err := os.MkdirTemp("", "nixmug-publisher-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(dir)
	path, err := macapp.FetchInstaller(dir, rec.Source, version)
	if err != nil {
		return false, err
	}
	err = prepareSelectedInstaller("adopt", path, true, rec.App != "", &installerRequest{name, rec})
	return err == nil, err
}
