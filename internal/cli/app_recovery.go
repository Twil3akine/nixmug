package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/userdir"
)

const appRecoveryHelp = `Usage: mug app recovery NAME [include | archive | forget] [--unlink] [--apply]
  include   Keep the saved app eligible for restoration on another Mac.
  archive   Keep the copy in full exports and skip it during bulk restore.
  forget    Stop managing and exporting this app. Keep saved history.
Preview by default. Only --apply changes records. --unlink separately asks
before removing recorded command links for a missing app.`

func appRecoveryCommand(args []string) int {
	if len(args) == 0 || !validAppFilter(args[0]) {
		return console.UsageError(appRecoveryHelp)
	}
	var action string
	var apply, preview, unlink bool
	for _, a := range args[1:] {
		switch {
		case (a == "include" || a == "archive" || a == "forget") && action == "":
			action = a
		case a == "--apply" && !apply && !preview:
			apply = true
		case a == "--dry-run" && !apply && !preview:
			preview = true
		case a == "--unlink" && !unlink:
			unlink = true
		default:
			return console.UsageError(appRecoveryHelp)
		}
	}
	if (apply && action == "") || (unlink && action != "archive" && action != "forget") {
		return console.UsageError(appRecoveryHelp)
	}
	paths, unlock, _, code := openPackages(!apply)
	if code != 0 {
		return code
	}
	defer unlock()
	apps, err := managedApps(paths)
	if err != nil {
		console.Error("Cannot read app records", err)
		return 1
	}
	app, err := appChoice(matchingApps(apps, args[0]), args[0])
	if err == nil {
		err = app.changeRecovery(paths, action, apply, unlink)
	}
	if err != nil {
		console.Error("Cannot change app recovery", err)
		return 1
	}
	return 0
}

// A launcher can be in a group of its own. Associate it by the recorded
// target, never by a shared name. Do not move unrelated files with an app.
func (app managedApp) recoveryGroups(paths userPaths) (map[string]string, map[string]string, error) {
	groups, links := map[string]string{}, map[string]string{}
	store := backupStore(paths)
	for name, id := range paths.config.savedCopies() {
		g, err := store.Load(name, id)
		if err != nil {
			return nil, nil, err
		}
		matched := 0
		for _, it := range g.Items {
			switch {
			case it.Kind == "bundle" && snapshotLocation(paths, it) == app.path:
				matched++
			case it.Kind == "link" && parentApp(it.Target) == app.path && filepath.Dir(it.Path) == ".local/bin" && validCommand(filepath.Base(it.Path)):
				link := filepath.Join(paths.Home, it.Path)
				links[link] = it.Target
				matched++
			}
		}
		if matched == 0 {
			continue
		}
		if matched != len(g.Items) {
			return nil, nil, fmt.Errorf("recovery group %s includes unrelated files", name)
		}
		groups[name] = id
	}
	return groups, links, nil
}

func (app managedApp) recoveryConfig(cfg *userConfig, groups map[string]string, action string) (*userConfig, error) {
	if cfg == nil {
		return nil, nil
	}
	var err error
	for _, name := range sortedKeys(groups) {
		from, to := "recovery", "archived"
		if cfg.archived[name] != "" {
			from, to = to, from
		}
		if action == "include" && from == "recovery" || action == "archive" && from == "archived" {
			continue
		}
		cfg, err = cfg.edit(from, name, "")
		if err != nil {
			return nil, err
		}
		if action != "forget" {
			cfg, err = cfg.edit(to, name, fmt.Sprintf("%s = %q", toml.Key{name}.String(), groups[name]))
			if err != nil {
				return nil, err
			}
		}
	}
	if app.record != nil {
		source := recordedAppSource(*app.record)
		if old := cfg.apps[app.name]; old != "" {
			if old != source {
				return nil, errors.New("the app source differs from config.toml")
			}
			if action != "include" {
				return cfg.edit("apps", app.name, "")
			}
		} else if action == "include" && app.archived {
			return cfg.edit("apps", app.name, fmt.Sprintf("%s = %q", toml.Key{app.name}.String(), source))
		}
	}
	return cfg, nil
}

func (app managedApp) changeRecovery(paths userPaths, action string, apply, unlink bool) error {
	if app.section == "transfer_apps" {
		return changeStagedRecovery(paths, app.name, action, apply, unlink)
	}
	if app.section == "app_store" {
		return errors.New("App Store entries have no saved copy. Review mug store list")
	}
	live, status := app.installed(context.Background())
	returned := app.archived && live.ID != ""
	if status != appMissing && !(returned && (action == "" || action == "include")) {
		return errors.New("the recorded app is present or cannot be identified. Check mug doctor " + app.name + " -v")
	}
	groups, links, err := app.recoveryGroups(paths)
	if err != nil {
		return err
	}
	if app.record == nil && groups[app.name] == "" {
		return errors.New("no matching local recovery record")
	}
	fmt.Printf("%s  %s  ·  %s\n", terminalText(app.title), terminalText(app.oldVersion), recoveryMode(app.archived))
	if action == "" {
		if returned {
			fmt.Printf("This app is back at its recorded location. Preview adding it back: mug app recovery %s include\n", app.name)
			return nil
		}
		fmt.Println(appRecoveryHelp)
		if app.archived {
			fmt.Printf("Preview adding it back: mug app recovery %s include\n", app.name)
		} else {
			fmt.Printf("Preview keeping just the copy: mug app recovery %s archive\n", app.name)
		}
		if len(links) > 0 {
			fmt.Printf("Recorded command links: %d. Kept by default.\n", len(links))
		}
		return nil
	}
	next, err := app.recoveryConfig(paths.config, groups, action)
	if err != nil {
		return err
	}
	if app.record != nil && !apply {
		if err := macapp.SetRecovery(*app.record, app.archived, action, nil); err != nil {
			return err
		}
	}
	if action != "forget" {
		if err := app.verifyStoredCopy(paths); err != nil {
			return err
		}
	}
	printRecoveryChoice(action)
	for _, path := range sortedKeys(links) {
		if !unlink {
			fmt.Println("  Keep link ", terminalText(path))
			continue
		}
		if err := userdir.VerifyDirectory(paths.BinDir, false); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if target, err := os.Readlink(path); err != nil || target != links[path] {
			fmt.Println("  Skip missing or replaced link ", terminalText(path))
			delete(links, path)
			continue
		}
		fmt.Println("  Remove link ", terminalText(path))
	}
	if !apply {
		fmt.Println("Preview only. Add --apply to save this choice.")
		return nil
	}
	if unlink && len(links) > 0 {
		fmt.Fprint(os.Stderr, "Remove the listed command links as well? [yes/no] ")
		if !confirmMigrationPrompt(bufio.NewReader(os.Stdin)) {
			fmt.Println("Canceled. No changes made.")
			return nil
		}
	}
	save := func() error {
		if _, now := app.installed(context.Background()); now != status {
			return errors.New("app changed. Review the plan again")
		}
		if next == paths.config {
			current, err := readConfigFile(paths)
			if err != nil || next == nil && current != nil || next != nil && !bytes.Equal(current, next.raw) {
				return errors.New("configuration changed. Review the plan again")
			}
			return nil
		}
		return writeConfig(paths, paths.config.raw, next.raw)
	}
	if app.record != nil {
		err = macapp.SetRecovery(*app.record, app.archived, action, save)
	} else {
		err = save()
	}
	if err != nil {
		return err
	}
	fmt.Println("Recovery choice saved. No app or saved copy was deleted.")
	if unlink {
		for _, path := range sortedKeys(links) {
			if err := userdir.VerifyDirectory(paths.BinDir, false); err != nil {
				return err
			}
			if err := removeOwnedLink(path, links[path]); err != nil {
				return fmt.Errorf("records updated. Check %s: %w", path, err)
			}
		}
	}
	return nil
}

func verifyArchivedInput(r macapp.Record) error {
	if !storePathPattern.MatchString(r.StorePath) {
		return fmt.Errorf("invalid saved archive for %s", r.Name)
	}
	if info, err := os.Lstat(r.StorePath); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("missing or invalid saved archive for %s", r.Name)
	}
	if err := macapp.VerifyPinnedArchive(r); err != nil {
		return fmt.Errorf("cannot verify saved archive for %s: %w", r.Name, err)
	}
	return nil
}

func verifyStoredGroup(paths userPaths, name, id string) error {
	store := backupStore(paths)
	g, err := store.Load(name, id)
	if err != nil {
		return err
	}
	return store.Verify(g)
}

func (app managedApp) verifyStoredCopy(paths userPaths) error {
	if app.record != nil {
		return verifyArchivedInput(*app.record)
	}
	return verifyStoredGroup(paths, app.name, paths.config.savedCopies()[app.name])
}

// An archive has no live app to repair. Check just the retained bytes.
func archiveProblems(paths userPaths, cfg *userConfig) []string {
	archives, problems := macapp.ArchivedRecords()
	for _, key := range sortedKeys(archives) {
		if err := verifyArchivedInput(archives[key]); err != nil {
			problems = append(problems, err.Error())
		}
	}
	if cfg != nil {
		if _, _, err := stagedCopies(paths, sortedKeys(cfg.transferApps)); err != nil {
			problems = append(problems, err.Error())
		}
		for _, name := range sortedKeys(cfg.archived) {
			if err := verifyStoredGroup(paths, name, cfg.archived[name]); err != nil {
				problems = append(problems, fmt.Sprintf("%s · cannot verify archived copy: %v", name, err))
			}
		}
	}
	return problems
}

func recoveryMode(archived bool) string {
	if archived {
		return "Archive only"
	}
	return "Included in bulk restore"
}

func printRecoveryChoice(action string) {
	switch action {
	case "archive":
		fmt.Println("Keep the saved copy in full exports. Skip it during bulk restore.")
	case "include":
		fmt.Println("Include the saved copy in full exports and bulk restore.")
	case "forget":
		fmt.Println("Stop managing this app and exclude it from new exports. Saved history will still use disk space.")
	}
}
