package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"

	"nixmug/internal/cask"
	"nixmug/internal/console"
	"nixmug/internal/macapp"
)

const brewUsage = "usage: mug migrate --brew [NAME...] [--from DMG] [--apply]"

func migrateBrew(args []string) int {
	var names []string
	var source string
	apply := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--apply" && !apply:
			apply = true
		case arg == "--from" && source == "" && i+1 < len(args):
			i++
			source = args[i]
			if !safeInventoryText(source) || !(strings.HasPrefix(source, "https://") || filepath.IsAbs(source) || strings.HasPrefix(source, "./")) {
				return console.UsageError("use a local DMG path or HTTPS URL after --from")
			}
		case cask.ValidToken(arg):
			if !slices.Contains(names, arg) {
				names = append(names, arg)
			}
		default:
			return console.UsageError(brewUsage)
		}
	}
	if apply && len(names) == 0 || source != "" && len(names) != 1 {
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
	failed := false
	for _, name := range names {
		if err := transferBrewCask(paths, name, source, apply, input); err != nil {
			fmt.Fprintf(os.Stderr, "  Keep %q: %v\n", name, err)
			failed = failed || !all
		}
	}
	return exitCode(failed)
}

func transferBrewCask(paths userPaths, token, source string, apply bool, input *bufio.Reader) error {
	plan, err := readBrewCask(brewPrefix, token)
	if err != nil {
		return err
	}
	if source != "" && plan.app == "" {
		return errors.New("--from is only for an app distributed as a DMG")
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
	explicitSource := source != ""
	if plan.app != "" {
		app, err := readInventoryPlist(context.Background(), plan.app)
		v, b, _ := strings.Cut(plan.version, ",")
		if err != nil || app.Version != v || b != "" && app.Build != b {
			return errCaskChanged
		}
		if source == "" {
			source = "cask:" + token
		}
		fmt.Printf("  Check %s %s  %s  (%s)\n", token, plan.version, plan.app, source)
	} else {
		fmt.Printf("  Check %s %s  %s\n", token, plan.version, plan.pkg)
	}
	if !apply {
		return nil
	}
	paths, unlock, _, code := beginMutation()
	if code != 0 {
		return errors.New("cannot lock NixMug state")
	}
	defer unlock()
	if paths.config == nil {
		return errors.New("run mug config init before migrating")
	}
	cfg, err := paths.config.withoutCask(token)
	if err != nil {
		return err
	}
	lock, err := lockBrewCask(brewPrefix, token)
	if err != nil {
		return err
	}
	defer lock.Close()
	if fresh, err := readBrewCask(brewPrefix, token); err != nil || fresh != plan {
		return errors.New("Cask changed before verification")
	}
	confirm := func(team, sha string) bool {
		fmt.Printf("  Team %s  SHA-256 %s\n", team, sha)
		fmt.Fprintf(os.Stderr, "Save recovery media in Nix and move %s out of Homebrew into a private backup? The app stays in place. No uninstall scripts will run. [yes/no] ", token)
		return confirmMigrationPrompt(input)
	}
	if plan.pkg != "" {
		return transferBrewInstaller(paths, cfg, plan, confirm)
	}
	records, warnings := macapp.InventoryRecords()
	if len(warnings) != 0 {
		return errors.New(strings.Join(warnings, ", "))
	}
	var next *userConfig
	var approved macapp.Record
	approve := func(r macapp.Record) bool {
		if r.InstalledDigest != "" {
			fmt.Println("  Matching contents. Cask data files have wider read permissions (0600 to 0644). Both hashes will be checked.")
		}
		next = cfg
		if kind, ok := cfg.apps[r.Name]; !ok {
			next, err = cfg.edit("apps", r.Name, toml.Key{r.Name}.String()+` = "import"`)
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
		if explicitSource {
			return errors.New("app already recorded. Omit --from to check the existing recovery DMG")
		}
		if previous.Placement != "external" || previous.AdHoc || !approve(previous) {
			return errors.New("app not eligible or transfer canceled")
		}
	}
	if !registered && macapp.ImportCask(plan.app, source, approve) != 0 {
		return errors.New("app transfer canceled or verification failed. For an older release use --from with the exact DMG")
	}
	return macapp.WithCaskRecovery(plan.app, func(rec macapp.Record) error {
		v, b, _ := strings.Cut(plan.version, ",")
		if rec.InstalledPath != plan.app || rec.BundleVersion != v || b != "" && rec.BundleBuild != b {
			return errCaskChanged
		}
		if next == nil || next.apps[rec.Name] != "import" || rec.DMGSHA256 != approved.DMGSHA256 || rec.BundleID != approved.BundleID || rec.TeamID != approved.TeamID || rec.InstalledDigest != approved.InstalledDigest || rec.BundleDigest != approved.BundleDigest {
			return errors.New("check the app recovery record before retrying")
		}
		return archiveBrewCask(paths, brewPrefix, plan, next)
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
