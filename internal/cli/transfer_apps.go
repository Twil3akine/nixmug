package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"nixmug/internal/backup"
	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/macos"
	"nixmug/internal/userdir"
)

const verifiedTransfer = "verified-transfer.json"

func restoreAppsCommand(args []string) int {
	preview := false
	names := map[string]bool{}
	for _, arg := range args {
		switch {
		case arg == "--dry-run" && !preview:
			preview = true
		case validAppSource(arg, "dmg") && !names[arg]:
			names[arg] = true
		default:
			return console.UsageError(transferHelp)
		}
	}
	paths, err := pathsForUser()
	if err == nil {
		err = restoreTransferredApps(paths, names, preview)
	}
	if err != nil {
		console.Error("Cannot restore apps", err)
		return 1
	}
	return 0
}

type transferredApp struct {
	name, source string
	archive      *transferArchive
	group        *backup.Generation
	bundle       *backup.Item
}

// Only top-level application records are eligible. Extra files, shell
// completions and command links remain in the recovery folder for review.
func (m transferMedia) applications(root string, selected ...string) (map[string]transferredApp, error) {
	apps := map[string]transferredApp{}
	for i, a := range m.Archives {
		if !a.valid() {
			return nil, errors.New("invalid recovery archive")
		}
		if filepath.Ext(a.File) == ".pkg" {
			continue
		}
		name := strings.TrimSuffix(a.File, filepath.Ext(a.File))
		if !validAppSource(name, "dmg") || apps[name].name != "" {
			return nil, errors.New("invalid or duplicate app name")
		}
		apps[name] = transferredApp{name: name, source: filepath.Join(root, a.File), archive: &m.Archives[i]}
	}
	for _, g := range m.Copies {
		for i, item := range g.Items {
			if item.Kind != "bundle" {
				continue
			}
			if !userdir.ValidName(g.Name) || g.Name == "config" || apps[g.Name].name != "" ||
				!fs.ValidPath(item.Path) || !strings.HasSuffix(item.Path, ".app") ||
				!(strings.HasPrefix(item.Path, "Home/Applications/") || strings.HasPrefix(item.Path, "Applications/")) {
				return nil, errors.New("invalid or duplicate recovery bundle")
			}
			apps[g.Name] = transferredApp{name: g.Name, source: filepath.Join(root, g.Name, item.Path), group: &g, bundle: &g.Items[i]}
		}
	}
	seen := map[string]bool{}
	for _, name := range m.ArchiveOnly {
		if _, ok := apps[name]; !ok || seen[name] {
			return nil, errors.New("invalid or duplicate archive-only app")
		}
		seen[name] = true
		if !slices.Contains(selected, name) {
			delete(apps, name)
		}
	}
	return apps, nil
}

type transferAppPlan struct {
	paths               userPaths
	dest                string
	preview             bool
	byID, byName        map[string]string
	registered          map[string]appChange
	ready, kept, manual int
}

func restoreTransferredApps(paths userPaths, names map[string]bool, preview bool) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("app restoration requires Apple Silicon macOS")
	}
	if !preview {
		unlock, err := lockUser(paths)
		if err != nil {
			return err
		}
		defer unlock()
	}
	cfg, err := readConfig(paths)
	if err != nil {
		return err
	}
	home, err := filepath.EvalSymlinks(paths.Home)
	if err != nil {
		return err
	}
	media, err := verifiedRecovery(paths)
	if err != nil {
		return err
	}
	if cfg == nil {
		return errors.New("missing configuration for the restored transfer")
	}
	root := filepath.Join(home, recoveryFolder)
	paths.config = cfg
	registered, err := appChanges(paths)
	if err != nil {
		return err
	}
	plan := transferAppPlan{paths: paths, dest: filepath.Join(paths.Home, "Applications", "NixMug"), preview: preview,
		registered: registered, byID: map[string]string{}, byName: map[string]string{}}
	// A successful restore replaces the transfer choice with a local record.
	// A named retry should keep that app, but never revive a forgotten one.
	selected := sortedKeys(cfg.transferApps)
	for name := range names {
		if plan.alreadyRegistered(name) {
			selected = append(selected, name)
		}
	}
	apps, err := media.applications(root, selected...)
	if err != nil {
		return err
	}
	for name := range names {
		if _, ok := apps[name]; !ok {
			return fmt.Errorf("no transferred app named %s", name)
		}
	}
	if len(names) == 0 {
		for _, name := range media.ArchiveOnly {
			if cfg.transferApps[name] == "archive" {
				delete(apps, name)
				fmt.Printf("  Archive only  %s · skipped. Preview with mug sync --restore-apps %s --dry-run\n", name, name)
			}
		}
	}
	if len(apps) == 0 {
		fmt.Println("No eligible apps to restore. No changes made.")
		return nil
	}
	if err := userdir.VerifyDirectory(root, true); err != nil {
		return err
	}
	if err := plan.inventory(); err != nil {
		return err
	}
	fmt.Println("Missing verified apps only. Existing apps stay in place. Nothing will launch.")
	var failures []error
	for _, name := range sortedKeys(apps) {
		if len(names) > 0 && !names[name] {
			continue
		}
		if err := plan.restore(apps[name]); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
		}
	}
	action := "Restored"
	if preview {
		action = "Preview only. Ready"
	}
	fmt.Printf("%s %d, kept %d, manual %d, failed %d. See ~/%s/NEXT-STEPS.txt for installers and other files.\n", action, plan.ready, plan.kept, plan.manual, len(failures), recoveryFolder)
	return errors.Join(failures...)
}

func (p *transferAppPlan) inventory() error {
	found := map[string]bool{}
	home := p.paths.Home
	for _, dir := range []string{filepath.Join(home, "Applications"), p.dest} {
		if err := userdir.VerifyDirectory(dir, false); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, dir := range []string{"/Applications", filepath.Join(home, "Applications")} {
		if err := inventoryAppPaths(dir, 2, found); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	for _, path := range sortedKeys(found) {
		p.byName[strings.ToLower(filepath.Base(path))] = path
		if meta, err := readInventoryPlist(context.Background(), path); err == nil {
			p.byID[strings.ToLower(meta.ID)] = path
		}
	}
	for _, app := range p.registered {
		p.byID[strings.ToLower(app.bundleID)] = app.path
		p.byName[strings.ToLower(filepath.Base(app.path))] = app.path
	}
	return nil
}

func (p *transferAppPlan) alreadyRegistered(name string) bool {
	cfg := p.paths.config
	_, found := p.registered[name]
	return found || cfg.apps[name] != "" || cfg.recovery[name] != "" || cfg.archived[name] != "" || cfg.providers[name].name != ""
}

func (p *transferAppPlan) restore(a transferredApp) (err error) {
	cfg := p.paths.config
	if p.alreadyRegistered(a.name) {
		fmt.Printf("  Keep     %s (already registered)\n", a.name)
		p.kept++
		return nil
	}
	dir := filepath.Dir(a.source)
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
		return errors.New("missing or redirected recovery directory")
	}

	var next *userConfig
	var target, bundleID string
	var item backup.Item
	// Commit the declaration before publication. Restore the old bytes on
	// failure only if nobody edited the configuration in the meantime.
	written := false
	defer func() {
		if written && err != nil {
			err = errors.Join(err, writeConfig(p.paths, next.raw, cfg.raw))
		}
	}()
	review := func(rec macapp.Record) (bool, error) {
		if filepath.Base(rec.BundleName) != rec.BundleName || !strings.HasSuffix(rec.BundleName, ".app") ||
			!safeInventoryText(rec.BundleName) || !safeInventoryText(rec.BundleVersion) || rec.BundleBuild == "" {
			return false, errors.New("invalid app name or release")
		}
		target = filepath.Join(p.dest, rec.BundleName)
		id, file := strings.ToLower(rec.BundleID), strings.ToLower(rec.BundleName)
		_, statErr := os.Lstat(target)
		if p.byID[id] != "" || p.byName[file] != "" || !os.IsNotExist(statErr) ||
			existingApp(p.paths.Home, rec.BundleName) || cfg.storeApps[rec.BundleID] != "" {
			fmt.Printf("  Keep     %s (existing app or declaration)\n", a.name)
			p.kept++
			return false, nil
		}
		if running, err := macos.RunningAppCode(rec.BundleID); err != nil || running.Found {
			fmt.Printf("  Review   %s (running or unable to check)\n", a.name)
			p.manual++
			return false, nil
		}
		section, value := "apps", "dmg"
		var err error
		if a.bundle != nil {
			// Expanded Nix apps become independent local copies. The new
			// record never depends on the old Mac's store or absolute paths.
			item = backup.Item{Kind: "bundle", Path: "Home/Applications/NixMug/" + rec.BundleName,
				Hash: rec.BundleDigest + "-" + strings.ToLower(rec.BundleCDHash)}
			section = "recovery"
			_, value, err = (backup.Generation{Name: a.name, Items: []backup.Item{item}}).Encode()
			if err != nil {
				return false, err
			}
		}
		next, err = cfg.recordRestoredApp(section, a.name, fmt.Sprintf("%s = %q", toml.Key{a.name}.String(), value))
		if err != nil {
			return false, err
		}
		fmt.Printf("  Restore  %s  %s  →  %s\n", a.name, rec.BundleVersion, target)
		if !p.preview {
			if err := writeConfig(p.paths, cfg.raw, next.raw); err != nil {
				return false, err
			}
			written = true
		}
		bundleID = id
		return !p.preview, nil
	}
	if a.archive != nil {
		if err := macapp.RestoreArchive(a.source, a.name, a.archive.Hash, review); err != nil {
			if errors.Is(err, macapp.ErrIncompatibleApp) && !written {
				fmt.Printf("  Review   %s (%s)\n", a.name, terminalText(err.Error()))
				p.manual++
				return nil
			}
			return err
		}
	} else {
		if err := a.bundle.Match(a.source); err != nil {
			return err
		}
		rec, err := macapp.InspectRecoveryBundle(a.source)
		if err != nil {
			fmt.Printf("  Review   %s (%s)\n", a.name, terminalText(err.Error()))
			p.manual++
			return nil
		}
		apply, err := review(rec)
		if err != nil {
			return err
		}
		if apply {
			if err := p.publishBundle(a, item, target, next.recovery[a.name]); err != nil {
				return err
			}
		}
	}
	if next == nil {
		return nil
	}
	p.byID[bundleID], p.byName[strings.ToLower(filepath.Base(target))] = target, target
	p.paths.config = next
	p.ready++
	return nil
}

func (p *transferAppPlan) publishBundle(a transferredApp, item backup.Item, target, expectedID string) error {
	if err := userdir.EnsureChain(p.paths.Home, p.dest, 0700); err != nil {
		return err
	}
	if err := userdir.VerifyDirectory(p.dest, false); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(p.dest, ".restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	path := filepath.Join(stage, filepath.Base(target))
	if err := a.bundle.CopyMaterialized(a.source, path); err != nil {
		return err
	}
	if err := macos.Quarantine(path, (&url.URL{Scheme: "file", Path: a.source}).String()); err != nil {
		return err
	}
	id, err := backupStore(p.paths).Save(a.name, []backup.Input{{Source: path, Item: item}})
	if err != nil {
		return err
	}
	if id != expectedID {
		return errors.New("changed recovery generation")
	}
	return macos.PublishNoReplace(path, target)
}
