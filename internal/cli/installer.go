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
		values, ok := raw.(map[string]any)
		if !ok || len(values) != 3 {
			return nil, errors.New("expected sha256, team and receipts in installers")
		}
		var rec macapp.Installer
		rec.SHA256, _ = values["sha256"].(string)
		rec.Team, _ = values["team"].(string)
		receipts, _ := values["receipts"].(map[string]any)
		rec.Receipts = map[string]string{}
		for id, version := range receipts {
			if claimed[id] {
				return nil, errors.New("multiple installers claim the same receipt")
			}
			claimed[id] = true
			rec.Receipts[id], _ = version.(string)
		}
		if !rec.Valid(name) {
			return nil, errors.New("invalid installer record")
		}
		installers[name] = rec
	}
	return installers, nil
}

func installerLine(name string, rec macapp.Installer) string {
	var entries []string
	for _, id := range sortedKeys(rec.Receipts) {
		entries = append(entries, fmt.Sprintf("%s = %q", toml.Key{id}.String(), rec.Receipts[id]))
	}
	return fmt.Sprintf("%s = { sha256 = %q, team = %q, receipts = { %s } }", toml.Key{name}.String(), rec.SHA256, rec.Team, strings.Join(entries, ", "))
}

func installerStatus(paths userPaths, rec macapp.Installer) error {
	if _, err := rec.StorePath(paths.StateDir); err != nil {
		return err
	}
	return rec.CheckReceipts()
}

func installerCommand(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Println(`Manage signed macOS installers
  mug pkg list                       Check saved installers and local receipts
  mug pkg import FILE.pkg [--apply]  Match installed apps and save recovery media
  mug pkg restore ID                 Verify the saved package and print its path
  mug pkg install FILE.pkg           Review before opening macOS Installer

Import and restore never run installer scripts. Installing a package can modify
system files and services. macOS handles authorization and installation.`)
		return 0
	}
	if args[0] == "install" && len(args) == 2 {
		if err := prepareInstaller(args[1], true, false); err != nil {
			console.Error("Cannot open PKG", err)
			return 1
		}
		return 0
	}
	if args[0] == "import" && (len(args) == 2 || len(args) == 3 && args[2] == "--apply") {
		if err := prepareInstaller(args[1], false, len(args) == 3); err != nil {
			console.Error("Cannot import PKG", err)
			return 1
		}
		return 0
	}
	if !(args[0] == "list" && len(args) == 1 || args[0] == "restore" && len(args) == 2) {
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
			if err := installerStatus(paths, rec); err != nil {
				console.Error(name, err)
				failed = true
				continue
			}
			fmt.Printf("%s  %s  Team %s  Receipts match (%d)\n", name, rec.Receipts[name], rec.Team, len(rec.Receipts))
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
	path, err := rec.Restore(paths.StateDir)
	if err != nil {
		console.Error("Cannot verify the recovery package", err)
		return 1
	}
	fmt.Println(path)
	return 0
}

func prepareInstaller(source string, install, apply bool) error {
	dir, err := os.MkdirTemp("", "nixmug-pkg-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	name, rec, err := macapp.InspectInstaller(source, dir, !install)
	if err != nil {
		return err
	}
	fmt.Printf("Developer ID Installer team: %s\nSHA-256: %s\n", rec.Team, rec.SHA256)
	for _, id := range sortedKeys(rec.Receipts) {
		fmt.Printf("  %s  %s\n", id, rec.Receipts[id])
	}
	if install {
		return rec.Open(source, dir)
	}
	if !apply {
		fmt.Println("Preview only. Use --apply to save the matching PKG in Nix without installing it.")
		return nil
	}
	paths, unlock, _, code := beginMutation()
	if code != 0 {
		return errors.New("cannot lock NixMug records")
	}
	defer unlock()
	cfg := paths.config
	if cfg == nil {
		return errors.New("run mug config init before saving a PKG")
	}
	if _, exists := cfg.installers[name]; exists {
		return errors.New("installer already recorded. Use mug pkg restore to verify it")
	}
	next, err := cfg.edit("installers", name, installerLine(name, rec))
	if err != nil {
		return err
	}
	undo, err := rec.Pin(paths.StateDir, dir)
	if err != nil {
		return err
	}
	if err := rec.CheckReceipts(); err != nil {
		return errors.Join(err, undo())
	}
	if err := writeConfig(paths, cfg.raw, next.raw); err != nil {
		return errors.Join(err, undo())
	}
	fmt.Printf("Saved recovery package %s. No software was installed.\n", name)
	return nil
}
