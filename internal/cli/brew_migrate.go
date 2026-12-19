package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/BurntSushi/toml"

	"nixmug/internal/backup"
	"nixmug/internal/cask"
	"nixmug/internal/console"
	"nixmug/internal/macapp"
)

const brewUsage = "usage: mug migrate --brew [NAME... | --all] [--from ARCHIVE | --snapshot] [--apply]"

func migrateBrew(args []string) int {
	if len(args) > 0 && args[0] == "--recover" {
		return recoverBrew(args[1:])
	}
	var names []string
	var source string
	apply, snapshot, batch := false, false, false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--snapshot" && !snapshot:
			snapshot = true
		case arg == "--all" && !batch:
			batch = true
		case arg == "--apply" && !apply:
			apply = true
		case arg == "--from" && source == "" && i+1 < len(args):
			i++
			source = args[i]
			if !safeInventoryText(source) || strings.HasPrefix(source, "-") || (strings.Contains(source, "://") && !strings.HasPrefix(source, "https://")) {
				return console.UsageError("use a local DMG or ZIP path or HTTPS URL after --from")
			}
		case cask.ValidToken(arg):
			if !slices.Contains(names, arg) {
				names = append(names, arg)
			}
		default:
			return console.UsageError(brewUsage)
		}
	}
	if apply && len(names) == 0 && !batch || source != "" && (len(names) != 1 || snapshot) || batch && len(names) > 0 {
		return console.UsageError(brewUsage)
	}
	paths, err := pathsForUser()
	if err != nil {
		console.Error("Cannot locate state", err)
		return 1
	}
	all := len(names) == 0
	if all {
		items, warnings := brewInstallations(brewPrefix)
		if len(warnings) > 0 {
			console.Error("Homebrew inventory", errors.New(strings.Join(warnings, ", ")))
			return 1
		}
		for _, item := range items {
			if item.Source == "homebrew-cask" {
				names = append(names, item.Name)
			}
		}
		if len(names) == 0 {
			fmt.Println("No Homebrew Casks found in /opt/homebrew.")
			return 0
		}
	}
	if !apply {
		fmt.Println("Local preview only. Add --apply with selected names to verify recovery media and confirm each transfer.")
	}
	input := bufio.NewReader(os.Stdin)
	index := sync.OnceValues(cask.FetchIndex)
	failed := false
	for _, name := range names {
		if err := transferBrewCask(paths, name, source, apply, snapshot, input, index); err != nil {
			fmt.Fprintf(os.Stderr, "  Keep %q: %v\n", name, err)
			failed = failed || !all || apply
		}
	}
	return exitCode(failed)
}

// A Cask handoff keeps an existing publisher record. A new handoff imports
// the archive directly, so its managed name can differ from the Cask token.
func (plan brewCask) checkImportNames(id, registeredName string, saved []macapp.SavedApp) error {
	if err := macapp.CheckSavedApps(saved, plan.token, plan.app, id); err != nil {
		return err
	}
	if registeredName == "" {
		registeredName = macapp.DirectAppName(id)
	}
	return macapp.CheckSavedApps(saved, registeredName, "", "")
}

func transferBrewCask(paths userPaths, token, source string, apply, snapshot bool, input *bufio.Reader, index func() (map[string]json.RawMessage, error)) error {
	if dir, err := pendingBrew(paths, token); err != nil {
		return err
	} else if dir != "" {
		return fmt.Errorf("transfer interrupted. Run mug migrate --brew --recover %s", token)
	}
	plan, err := readBrewCask(brewPrefix, token)
	if err != nil {
		return err
	}
	if source != "" && plan.app == "" {
		return errors.New("--from is only for an app distributed as a DMG or ZIP")
	}
	if source != "" {
		if err := macapp.CheckArchiveSource(source); err != nil {
			return err
		}
		fmt.Println("    Recovery source:", source, "(contents checked on apply)")
	}
	if plan.pkg != "" && snapshot {
		return errors.New("--snapshot cannot preserve a PKG. Omit it to verify the installer")
	}
	if err := checkCaskDependents(brewPrefix, token); err != nil {
		return err
	}
	if apply {
		var src, dest syscall.Stat_t
		if syscall.Stat(plan.root, &src) != nil || syscall.Stat(paths.Home, &dest) != nil || src.Dev != dest.Dev {
			return errors.New("Caskroom and the backup must be on the same volume")
		}
	}
	assets, err := brewAssets(brewPrefix, plan)
	if err != nil {
		return err
	}
	if err := checkDestinations(paths, assets); err != nil {
		return err
	}
	var app inventoryPlist
	if plan.app != "" {
		app, err = readInventoryPlist(context.Background(), plan.app)
		if err != nil || app.Version == "" || app.Build == "" {
			return errors.New("unreadable app version or build")
		}
		fmt.Printf("  Check %s  %s (build %s)  %s  [receipt %s]\n", token, app.Version, app.Build, plan.app, plan.version)
		if snapshot {
			fmt.Println("    Local recovery requires --snapshot. No publisher verification or automatic reinstall.")
		}
	} else if plan.fonts {
		fmt.Printf("  Check %s  %d installed fonts\n", token, len(assets))
	} else {
		fmt.Printf("  Check %s %s  %s\n", token, plan.version, plan.pkg)
	}
	if plan.hooks {
		fmt.Println("    Preserve existing setup and login items. Custom scripts will not run or be replayed.")
	}
	for _, a := range assets {
		fmt.Printf("    Keep  ~/%s\n", a.input.Path)
	}
	paths, unlock, _, code := openPackages(!apply)
	if code != 0 {
		return errors.New("cannot check NixMug state")
	}
	defer unlock()
	if paths.config == nil && apply {
		return errors.New("run mug config init before migrating")
	}
	declared := token
	if plan.tap != "homebrew/cask" {
		declared = plan.tap + "/" + token
	}
	cfg := paths.config
	if cfg != nil {
		cfg, err = cfg.withoutCask(declared)
		if err != nil {
			return err
		}
		if cfg.archived[token] != "" {
			return fmt.Errorf("a saved copy already exists. Review mug app recovery %s", token)
		}
		if err := cfg.checkTransferName(token); err != nil {
			return err
		}
	}
	var saved []macapp.SavedApp
	var records map[string]macapp.Record
	if plan.app != "" {
		pathsForCheck := paths
		pathsForCheck.config = cfg
		if snapshot {
			if err := checkSnapshot(pathsForCheck, token, plan.app, app.ID); err != nil {
				return err
			}
		} else {
			saved, err = savedAppIdentities(pathsForCheck)
			if err != nil {
				return err
			}
			var warnings []string
			records, warnings = macapp.InventoryRecords()
			if len(warnings) != 0 {
				return errors.New(strings.Join(warnings, ", "))
			}
			if _, registered := records[plan.app]; registered && source != "" {
				return errors.New("app already recorded. Omit --from to check the existing recovery archive")
			} else if !registered && plan.tap != "homebrew/cask" && source == "" {
				return errors.New("custom tap. Specify an exact publisher archive with --from or use --snapshot")
			}
			if err := plan.checkImportNames(app.ID, records[plan.app].Name, saved); err != nil {
				return err
			}
		}
	}
	if !apply {
		return nil
	}
	lock, err := lockBrewCask(brewPrefix, token)
	if err != nil {
		return err
	}
	defer lock.Close()
	if fresh, err := readBrewCask(brewPrefix, token); err != nil || fresh != plan {
		return errors.New("Cask changed before verification")
	}
	if plan.fonts || snapshot && plan.app != "" {
		var local *backup.Input
		if plan.app != "" {
			in, err := backup.Inspect(plan.app, strings.TrimPrefix(plan.app, "/"), "bundle")
			if err != nil {
				return err
			}
			local = &in
			fmt.Printf("    Local bundle digest and CDHash %s\n", in.Hash)
		}
		fmt.Fprintf(os.Stderr, "Save and verify a private local copy of %s, then archive the Homebrew registration without running scripts? [yes/no] ", token)
		if !confirmMigrationPrompt(input) {
			return errors.New("transfer canceled")
		}
		return archiveWithAssets(paths, brewPrefix, plan, cfg, assets, local)
	}
	confirm := func(team, sha string) bool {
		fmt.Printf("  Team %s  SHA-256 %s\n", team, sha)
		fmt.Fprintf(os.Stderr, "Save recovery media in Nix and move %s out of Homebrew into a private backup? The app stays in place. No uninstall scripts will run. [yes/no] ", token)
		return confirmMigrationPrompt(input)
	}
	if plan.pkg != "" {
		return transferBrewInstaller(paths, cfg, plan, confirm)
	}
	var next *userConfig
	var approved macapp.Record
	approve := func(r macapp.Record) bool {
		if r.InstalledDigest != "" {
			fmt.Println("  Matching contents. Cask data files have wider read permissions (0600 to 0644). Both hashes will be checked.")
		}
		next = cfg
		if kind, ok := cfg.apps[r.Name]; !ok {
			next, err = cfg.registerApp("apps", r.Name, toml.Key{r.Name}.String()+` = "import"`)
			if err != nil {
				console.Error("Cannot edit config.toml", err)
				return false
			}
		} else if kind != "import" {
			return false
		}
		fmt.Printf("  Restore %s %s (build %s) from %s\n", r.BundleID, r.BundleVersion, r.BundleBuild, r.SourceURL)
		approved = r
		return confirm(r.TeamID, r.DMGSHA256)
	}
	previous, registered := records[plan.app]
	if registered {
		if previous.Placement != "external" || previous.AdHoc || !approve(previous) {
			return errors.New("app not eligible or transfer canceled")
		}
	}
	if !registered && source == "" {
		catalog, e := index()
		if e != nil {
			return fmt.Errorf("use --from with a matching publisher archive: %w", e)
		}
		system, e := macapp.SystemVersion()
		if e != nil {
			return e
		}
		source, err = brewRecoveryURL(catalog[token], token, app, system)
		if err != nil {
			return err
		}
		fmt.Printf("    Checking publisher archive %s\n", source)
	}
	if !registered && macapp.ImportCask(plan.app, source, approve, saved...) != 0 {
		return errors.New("app transfer canceled or verification failed. Use --from with the exact archive or --snapshot for an explicit local copy")
	}
	return macapp.WithCaskRecovery(plan.app, func(rec macapp.Record) error {
		if rec.InstalledPath != plan.app || rec.BundleID != app.ID || rec.BundleVersion != app.Version || rec.BundleBuild != app.Build {
			return errCaskChanged
		}
		if next == nil || next.apps[rec.Name] != "import" || rec.DMGSHA256 != approved.DMGSHA256 || rec.BundleID != approved.BundleID || rec.TeamID != approved.TeamID || rec.InstalledDigest != approved.InstalledDigest || rec.BundleDigest != approved.BundleDigest {
			return errors.New("check the app recovery record before retrying")
		}
		return archiveWithAssets(paths, brewPrefix, plan, next, assets, nil)
	})
}

func transferBrewInstaller(paths userPaths, cfg *userConfig, plan brewCask, confirm func(string, string) bool) error {
	tmp, err := os.MkdirTemp("", "nixmug-brew-pkg-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	id, rec, err := macapp.InspectInstaller(plan.pkg, tmp, true)
	if err != nil {
		return err
	}
	if id != plan.receiptID {
		return errors.New("the Cask and signed installer identify different receipts")
	}
	old, exists := cfg.installers[id]
	if exists && !old.SamePackage(rec) {
		return errors.New("recorded installer differs from the Cask")
	}
	if !exists {
		cfg, err = cfg.edit("installers", id, installerLine(id, rec))
		if err != nil {
			return err
		}
	}
	fmt.Printf("  Restore %s %s\n", id, rec.Receipts[id])
	fmt.Println("  Keep the installed app, services and macOS receipts. Homebrew will no longer manage their removal.")
	if !confirm(rec.Team, rec.SHA256) {
		return errors.New("transfer canceled")
	}
	undo := func() error { return nil }
	if !exists {
		undo, err = rec.Pin(paths.StateDir, tmp)
		if err != nil {
			return err
		}
	}
	err = rec.VerifyInstallation(paths.StateDir)
	if err == nil && exists && old.App != "" {
		err = old.CheckInstalled()
	}
	if err == nil {
		err = archiveBrewCask(paths, brewPrefix, plan, cfg)
	}
	if err != nil && !exists {
		raw, readErr := readConfigFile(paths)
		if readErr != nil || !bytes.Equal(paths.config.raw, raw) {
			return errors.Join(err, errors.New("configuration changed, so the verified PKG root was kept for recovery"))
		}
		return errors.Join(err, undo())
	}
	return err
}
