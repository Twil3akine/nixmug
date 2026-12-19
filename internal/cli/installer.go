package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/BurntSushi/toml"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
)

func parseInstallers(table map[string]any) (map[string]macapp.Installer, error) {
	installers := make(map[string]macapp.Installer)
	claimed := map[string]bool{}
	for name, raw := range table {
		rec, err := parseInstaller(name, raw, 2)
		if err != nil {
			return nil, err
		}
		for id := range rec.Receipts {
			if claimed[id] {
				return nil, errors.New("multiple installers claim the same receipt")
			}
			claimed[id] = true
		}
		installers[name] = rec
	}
	return installers, nil
}

func parseInstaller(name string, raw any, remaining int) (macapp.Installer, error) {
	var rec macapp.Installer
	values, ok := raw.(map[string]any)
	if !ok {
		return rec, errors.New("expected an installer table")
	}
	fields := 3
	rec.SHA256, _ = values["sha256"].(string)
	rec.Team, _ = values["team"].(string)
	if v, has := values["source"]; has {
		fields++
		rec.Source, _ = v.(string)
		if rec.Source == "" {
			return rec, errors.New("expected a publisher source template")
		}
	}
	if _, has := values["app"]; has {
		fields += 2
		rec.App, _ = values["app"].(string)
		rec.CDHash, _ = values["cdhash"].(string)
		if rec.App == "" || rec.CDHash == "" {
			return rec, errors.New("expected both app and cdhash for a signed app match")
		}
	}
	if v, has := values["previous"]; has && remaining > 0 {
		fields++
		previous, err := parseInstaller(name, v, remaining-1)
		if err != nil {
			return rec, err
		}
		rec.Previous = &previous
	}
	receipts, _ := values["receipts"].(map[string]any)
	rec.Receipts = map[string]string{}
	for id, version := range receipts {
		rec.Receipts[id], _ = version.(string)
	}
	if len(values) != fields || !rec.Valid(name) {
		return rec, errors.New("invalid installer record")
	}
	return rec, nil
}

func installerLine(name string, rec macapp.Installer) string {
	return toml.Key{name}.String() + " = " + installerValue(rec)
}

func installerValue(rec macapp.Installer) string {
	var entries []string
	for _, id := range sortedKeys(rec.Receipts) {
		entries = append(entries, fmt.Sprintf("%s = %q", toml.Key{id}.String(), rec.Receipts[id]))
	}
	var match string
	if rec.App != "" {
		match = fmt.Sprintf(", app = %q, cdhash = %q", rec.App, rec.CDHash)
	}
	if rec.Source != "" {
		match += fmt.Sprintf(", source = %q", rec.Source)
	}
	if rec.Previous != nil {
		match += ", previous = " + installerValue(*rec.Previous)
	}
	return fmt.Sprintf("{ sha256 = %q, team = %q, receipts = { %s }%s }", rec.SHA256, rec.Team, strings.Join(entries, ", "), match)
}

func installerStatus(paths userPaths, rec macapp.Installer) error {
	if _, err := rec.StorePath(paths.StateDir); err != nil {
		return err
	}
	return rec.CheckInstalled()
}

func installerCommand(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Println(`Manage signed macOS installers
  mug pkg list                       Check saved installers and local receipts
  mug pkg import FILE.pkg [--match-app] [--apply]
                                     Save recovery media for an installed app
  mug pkg adopt FILE.pkg [--match-app] [--apply]
                                     Verify an update and keep two earlier PKGs
  mug pkg track ID URL [--apply]     Verify a publisher URL containing {version}
  mug pkg fetch (--all | ID...) [--apply]
                                     Retrieve recovery PKGs for updated apps
  mug pkg restore ID [--previous | --generation N]
                                     Verify a saved PKG and print its path
  mug pkg install FILE.pkg           Review before opening macOS Installer

Run mug config init before pkg import if you have no config.toml.
Use --match-app if an in-app update left an older receipt. Keep using it
for later adoptions of an installer saved with this option.
Import and restore never run installer scripts. Installing a package can modify
system files and services. macOS handles authorization and installation.`)
		return 0
	}
	if args[0] == "track" || args[0] == "fetch" {
		return installerSourceCommand(args)
	}
	if args[0] == "install" && len(args) == 2 {
		if err := prepareInstaller(args[0], args[1], false, false); err != nil {
			console.Error("Cannot open PKG", err)
			return 1
		}
		return 0
	}
	if (args[0] == "import" || args[0] == "adopt") && len(args) >= 2 {
		var apply, match bool
		for _, flag := range args[2:] {
			switch {
			case flag == "--apply" && !apply:
				apply = true
			case flag == "--match-app" && !match:
				match = true
			default:
				return console.UsageError("see mug pkg help")
			}
		}
		if err := prepareInstaller(args[0], args[1], apply, match); err != nil {
			console.Error("Cannot "+args[0]+" PKG", err)
			return 1
		}
		return 0
	}
	if !(args[0] == "list" && len(args) == 1 || args[0] == "restore" && len(args) >= 2 && console.RestoreGeneration(args[2:]) >= 0) {
		return console.UsageError("see mug pkg help")
	}
	paths, err := pathsForUser()
	if err == nil {
		paths.config, err = readConfig(paths)
	}
	if err != nil {
		console.Error("Cannot read installer records", err)
		return 1
	}
	var records map[string]macapp.Installer
	if paths.config != nil {
		records = paths.config.installers
	}
	if args[0] == "list" {
		failed := false
		for _, name := range sortedKeys(records) {
			rec := records[name]
			if console.Verbose && rec.Source != "" {
				fmt.Printf("  Publisher  %s  %s\n", name, rec.Source)
			}
			if console.Verbose {
				for older, n := rec.Previous, 1; older != nil; older, n = older.Previous, n+1 {
					fmt.Printf("  Generation %d  %s  ·  mug pkg restore %s --generation %d\n", n, older.Receipts[name], name, n)
				}
			}
			if err := installerStatus(paths, rec); err != nil {
				console.Error(name, err)
				failed = true
				continue
			}
			if !console.Verbose {
				fmt.Printf("%s  %s  Matches\n", name, rec.Receipts[name])
			} else if rec.App != "" {
				fmt.Printf("%s  %s  Team %s  Signed app matches (%s)\n", name, rec.Receipts[name], rec.Team, rec.App)
			} else {
				fmt.Printf("%s  %s  Team %s  Receipts match (%d)\n", name, rec.Receipts[name], rec.Team, len(rec.Receipts))
			}
		}
		if len(records) == 0 {
			fmt.Println("No installers recorded")
		}
		return exitCode(failed)
	}
	rec, ok := records[args[1]]
	if !ok {
		return console.UsageError("unknown installer ID. See mug pkg list")
	}
	for i := console.RestoreGeneration(args[2:]); i > 0; i-- {
		if rec.Previous == nil {
			return console.UsageError("no previous recovery package")
		}
		rec = *rec.Previous
	}
	path, err := rec.Restore(paths.StateDir)
	if err != nil {
		console.Error("Cannot verify the recovery package", err)
		return 1
	}
	fmt.Println(path)
	return 0
}

func prepareInstaller(action, source string, apply, match bool) error {
	return prepareSelectedInstaller(action, source, apply, match, nil)
}

func prepareSelectedInstaller(action, source string, apply, match bool, expected *installerRequest) error {
	dir, err := os.MkdirTemp("", "nixmug-pkg-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	var name string
	var rec macapp.Installer
	if match {
		name, rec, err = macapp.InspectUpdatedInstaller(source, dir)
	} else {
		name, rec, err = macapp.InspectInstaller(source, dir, action != "install")
	}
	if err != nil {
		return err
	}
	fmt.Printf("Developer ID Installer team: %s\nSHA-256: %s\n", rec.Team, rec.SHA256)
	for _, id := range sortedKeys(rec.Receipts) {
		fmt.Printf("  %s  %s\n", id, rec.Receipts[id])
	}
	if match {
		fmt.Printf("  Signed app matches %s (CDHash %s). The macOS receipt will stay unchanged.\n", rec.App, rec.CDHash)
	}
	if action == "install" {
		return rec.Open(source, dir)
	}
	var paths userPaths
	if apply {
		var unlock func()
		var code int
		paths, unlock, _, code = beginMutation()
		if code != 0 {
			return errors.New("cannot lock NixMug records")
		}
		defer unlock()
	} else {
		paths, err = pathsForUser()
		if err != nil {
			return err
		}
		paths.config, err = readConfig(paths)
		if err != nil {
			return err
		}
	}
	cfg := paths.config
	createConfig := action == "add" && cfg == nil
	if cfg == nil {
		switch {
		case createConfig && apply:
			if err := initConfig(paths); err != nil {
				return err
			}
			cfg, err = readConfig(paths)
			if err == nil && cfg == nil {
				return errors.New("configuration disappeared, retry the import")
			}
			paths.config = cfg
		case !apply && (action == "add" || action == "import"):
			cfg, err = parseConfig(nil)
		default:
			return errors.New("run mug config init before saving a PKG")
		}
		if err != nil {
			return err
		}
	}
	if action == "add" {
		action = "import"
		if cfg.installers[name].SHA256 != "" {
			action = "adopt"
		}
	}
	old, exists := cfg.installers[name]
	if expected != nil && (name != expected.name || old.SHA256 != expected.rec.SHA256 || old.Source != expected.rec.Source || !old.SamePackage(expected.rec) || old.App != expected.rec.App || old.CDHash != expected.rec.CDHash) {
		return errors.New("downloaded package ID or recovery declaration changed")
	}
	sameFile := old.SHA256 == rec.SHA256
	if action == "adopt" {
		rec.Source = old.Source
		if !exists {
			return errors.New("no saved installer. Use mug pkg import first")
		}
		if err := old.VerifyReplacement(paths.StateDir, dir, rec); err != nil {
			return err
		}
		if sameFile {
			if old.App != "" || rec.App == "" {
				fmt.Println("The verified recovery package is already current.")
				return nil
			}
			rec.Previous = old.Previous
			fmt.Println("Track the signed app using the existing recovery package.")
		} else {
			prior := old
			if old.Previous != nil {
				second := *old.Previous
				second.Previous = nil
				prior.Previous = &second
			}
			rec.Previous = &prior
			if !rec.Valid(name) {
				return errors.New("expected the same installer and a newer release with no component downgrade. Keep --match-app for signed app records")
			}
			fmt.Printf("Recovery package %s: %s -> %s. Keep %s as the previous version.\n", name, old.Receipts[name], rec.Receipts[name], old.Receipts[name])
		}
		if !apply {
			fmt.Println("Preview only. Use --apply to update the recovery record without installing software.")
			return nil
		}
		cfg, err = cfg.edit("installers", name, "")
		if err != nil {
			return err
		}
	} else if exists {
		return errors.New("installer already recorded. Use mug pkg adopt for a verified update")
	}
	next, err := cfg.edit("installers", name, installerLine(name, rec))
	if err != nil {
		return err
	}
	if !apply {
		if paths.config == nil {
			if createConfig {
				fmt.Println("Saving this PKG will create config.toml.")
			} else {
				fmt.Println("Run mug config init before applying this import.")
			}
		}
		fmt.Println("Preview only. Use --apply to save the matching PKG in Nix without installing it.")
		return nil
	}
	undo := func() error { return nil }
	if !sameFile {
		undo, err = rec.Pin(paths.StateDir, dir)
		if err != nil {
			return err
		}
	}
	if err := rec.CheckInstalled(); err != nil {
		return errors.Join(err, undo())
	}
	if err := writeConfig(paths, paths.config.raw, next.raw); err != nil {
		return errors.Join(err, undo())
	}
	fmt.Printf("Saved recovery package %s. No software was installed.\n", name)
	if !sameFile && old.Previous != nil && old.Previous.Previous != nil && !installerReferenced(next.installers, old.Previous.Previous.SHA256) {
		if err := old.Previous.Previous.Release(paths.StateDir); err != nil {
			return fmt.Errorf("saved the new recovery package but could not release the expired archive: %w", err)
		}
	}
	return nil
}

func installerReferenced(records map[string]macapp.Installer, digest string) bool {
	for _, r := range records {
		for entry := &r; entry != nil; entry = entry.Previous {
			if entry.SHA256 == digest {
				return true
			}
		}
	}
	return false
}
