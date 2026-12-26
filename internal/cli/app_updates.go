package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"nixmug/internal/backup"
	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/userdir"
	"nixmug/internal/versions"
)

type appChange struct {
	name, path, oldVersion, oldBuild string
	bundleID, savedPath              string
	record                           *macapp.Record
	archived                         bool
}

func archiveChange(rec macapp.Record) appChange {
	return appChange{name: rec.Name, path: rec.InstalledPath, oldVersion: rec.BundleVersion, oldBuild: rec.BundleBuild, bundleID: rec.BundleID, record: &rec}
}

func (ch appChange) identity() macapp.SavedApp {
	return macapp.SavedApp{Name: ch.name, Path: ch.path, BundleID: ch.bundleID, Archived: ch.archived}
}

// Normal publisher records support reinstalling a missing app. The other
// records reserve their identities, even while there is no app on disk.
func savedAppIdentities(paths userPaths) ([]macapp.SavedApp, error) {
	changes, err := appChanges(paths)
	if err != nil {
		return nil, err
	}
	saved := paths.config.transferredNames()
	for _, ch := range changes {
		if ch.record == nil || ch.archived {
			saved = append(saved, ch.identity())
		}
	}
	return saved, nil
}

func checkSnapshot(paths userPaths, name, path, id string) error {
	if err := paths.config.checkTransferName(name); err != nil {
		return fmt.Errorf("%w. To keep both, preview mug app snapshot OTHER_NAME %s", err, console.ShellQuote(path))
	}
	changes, err := appChanges(paths)
	if err != nil {
		return err
	}
	for _, ch := range changes {
		// Only a refresh of the same active local copy can reuse its name.
		if ch.record == nil && !ch.archived && ch.name == name && ch.path == path && ch.bundleID == id {
			continue
		}
		if err := ch.identity().CheckConflict(name, path, id); err != nil {
			return err
		}
	}
	cfg := paths.config
	if cfg != nil && (cfg.apps[name] != "" || cfg.archived[name] != "" || cfg.providers[name].name != "") {
		return errors.New("conflicting management record")
	}
	return nil
}

func localChange(paths userPaths, name string, it backup.Item) (appChange, error) {
	saved, err := backupStore(paths).BundlePath(it)
	if err != nil {
		return appChange{}, err
	}
	meta, err := snapshotMetadata(context.Background(), saved)
	if err != nil {
		return appChange{}, err
	}
	return appChange{name: name, path: snapshotLocation(paths, it), oldVersion: meta.Version, oldBuild: meta.Build, bundleID: meta.ID, savedPath: saved}, nil
}

const (
	appMissing          = "Not found at recorded path"
	appUnreadable       = "Cannot read app"
	appDifferentID      = "Bundle ID differs"
	appDifferentVersion = "Version differs"
	appDifferentBuild   = "Build differs"
	appSameVersion      = "Version matches"
)

// Plist metadata helps explain a difference. Only the existing signature
// and content checks may authorize a refresh, removal or restore.
func (ch appChange) installed(ctx context.Context) (inventoryPlist, string) {
	info, err := os.Lstat(ch.path)
	if errors.Is(err, os.ErrNotExist) && ch.path != "" {
		return inventoryPlist{}, appMissing
	}
	if err != nil || !info.IsDir() {
		return inventoryPlist{}, appUnreadable
	}
	meta, err := snapshotMetadata(ctx, ch.path)
	if err != nil {
		return inventoryPlist{}, appUnreadable
	}
	return ch.compareInstalled(meta)
}

func (ch appChange) compareInstalled(meta inventoryPlist) (inventoryPlist, string) {
	switch {
	case meta.ID != ch.bundleID:
		return inventoryPlist{}, appDifferentID
	case meta.Version == "" || meta.Build == "" && ch.oldBuild != "":
		return inventoryPlist{}, appUnreadable
	case meta.Version != ch.oldVersion:
		return meta, appDifferentVersion
	case meta.Build != ch.oldBuild:
		return meta, appDifferentBuild
	default:
		return meta, appSameVersion
	}
}

var zenBetaVersion = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+b$`)

// Only compare Zen's numeric beta releases within the same channel. Keep
// publisher archives and other apps on the general version rules.
func (ch appChange) isUpgrade(meta inventoryPlist) bool {
	old, next := ch.oldVersion, meta.Version
	if ch.record == nil && ch.bundleID == "app.zen-browser.zen" && meta.ID == ch.bundleID &&
		zenBetaVersion.MatchString(old) && zenBetaVersion.MatchString(next) {
		old, next = strings.TrimSuffix(old, "b"), strings.TrimSuffix(next, "b")
	}
	return versions.UpdateStatus(old, ch.oldBuild, next, meta.Build) == "available"
}

func appRefreshHint(paths ...string) string {
	if len(paths) == 1 && paths[0] != "" {
		return "mug add " + console.ShellQuote(paths[0])
	}
	return "mug sync --refresh-apps --dry-run"
}

func appChanges(paths userPaths) (map[string]appChange, error) {
	records, warnings := macapp.InventoryRecords()
	if len(warnings) > 0 {
		return nil, errors.New(strings.Join(warnings, ", "))
	}
	changes := make(map[string]appChange)
	for _, rec := range records {
		changes[rec.Name] = archiveChange(rec)
	}
	stored, warnings := macapp.ArchivedRecords()
	if len(warnings) > 0 {
		return nil, errors.New(strings.Join(warnings, ", "))
	}
	for _, rec := range stored {
		if _, exists := changes[rec.Name]; exists {
			return nil, fmt.Errorf("duplicate app name %s", rec.Name)
		}
		ch := archiveChange(rec)
		ch.archived = true
		changes[rec.Name] = ch
	}
	if paths.config != nil {
		store := backupStore(paths)
		for name, id := range paths.config.savedCopies() {
			g, err := store.Load(name, id)
			if err != nil {
				return nil, err
			}
			for _, it := range g.Items {
				if it.Kind != "bundle" {
					continue
				}
				change, err := localChange(paths, name, it)
				if err != nil {
					return nil, err
				}
				if _, exists := changes[name]; exists {
					return nil, fmt.Errorf("duplicate app name %s", name)
				}
				change.archived = paths.config.archived[name] != ""
				changes[name] = change
			}
		}
	}
	return changes, nil
}

func snapshotLocation(paths userPaths, it backup.Item) string {
	if strings.HasPrefix(it.Path, "Home/Applications/") {
		return filepath.Join(paths.Home, strings.TrimPrefix(it.Path, "Home/"))
	}
	if strings.HasPrefix(it.Path, "Applications/") {
		return "/" + it.Path
	}
	return ""
}

func snapshotMetadata(ctx context.Context, path string) (inventoryPlist, error) {
	if strings.HasPrefix(path, "/nix/store/") {
		// A wrapper can point Info.plist at the unwrapped Nix app.
		info, err := filepath.EvalSymlinks(filepath.Join(path, "Contents/Info.plist"))
		if err != nil || !strings.HasPrefix(info, "/nix/store/") || !strings.HasSuffix(info, "/"+filepath.Base(path)+"/Contents/Info.plist") {
			return inventoryPlist{}, errors.New("unrecognized Nix app metadata")
		}
		path = filepath.Dir(filepath.Dir(info))
	}
	return readInventoryPlist(ctx, path)
}

func (ch appChange) displayName() string {
	if console.Verbose || !strings.HasSuffix(ch.path, ".app") {
		return ch.name
	}
	return terminalText(strings.TrimSuffix(filepath.Base(ch.path), ".app"))
}

func (ch appChange) versionChange(version, build string) string {
	if console.Verbose || ch.oldVersion == version {
		return fmt.Sprintf("%s (%s) → %s (%s)", ch.oldVersion, ch.oldBuild, version, build)
	}
	return ch.oldVersion + " → " + version
}

func appAdoptAll(args []string) int {
	apply := len(args) == 1 && args[0] == "--apply"
	if len(args) != 0 && !apply {
		return console.UsageError("mug app adopt --all [--apply]")
	}
	paths, err := pathsForUser()
	if err == nil {
		paths.config, err = readConfig(paths)
	}
	if err != nil {
		console.Error("Cannot read configuration", err)
		return 1
	}
	changes, err := appChanges(paths)
	if err != nil {
		console.Error("Cannot read recovery records", err)
		return 1
	}
	checked, failed, changed, adopted, eligible := 0, 0, 0, 0, 0
	for _, key := range sortedKeys(changes) {
		ch := changes[key]
		if ch.archived {
			continue
		}
		checked++
		meta, err := readInventoryPlist(context.Background(), ch.path)
		if err != nil || meta.Version == "" || (meta.Build == "" && ch.oldBuild != "") || ch.bundleID != meta.ID {
			fmt.Fprintf(os.Stderr, "  Check %s: missing or unrecognized app\n", ch.displayName())
			failed++
			continue
		}
		if ch.oldVersion == meta.Version && ch.oldBuild == meta.Build {
			continue
		}
		changed++
		fmt.Printf("  %s  %s\n", ch.displayName(), ch.versionChange(meta.Version, meta.Build))
		if !ch.isUpgrade(meta) {
			fmt.Println("    Kept the existing record. No comparable upgrade.")
			failed++
			continue
		}
		if strings.HasPrefix(ch.savedPath, "/nix/store/") {
			fmt.Printf("    Kept the Nix output. Use mug app snapshot %s %s --store OUTPUT with the matching output, or preview a local copy with %s.\n", ch.name, console.ShellQuote(ch.path), appRefreshHint(ch.path))
			failed++
			continue
		}
		if !apply {
			if ch.record == nil {
				if err := macapp.CheckSnapshotSigner(ch.savedPath, ch.path, ch.bundleID); err != nil {
					console.Error("Kept "+ch.displayName(), err)
					failed++
					continue
				}
			}
			eligible++
			continue
		}
		if ch.record != nil {
			if macapp.AdoptChanged(*ch.record) != 0 {
				failed++
				continue
			}
		} else if err := saveLocalApp(paths, ch.name, ch.path, "", true, true); err != nil {
			console.Error("Kept "+ch.name, err)
			failed++
			continue
		}
		adopted++
	}
	fmt.Printf("Checked %d apps. Changed %d, completed %d, need attention %d.\n", checked, changed, adopted, failed)
	candidates, pkgStatus := refreshInstallers(paths, nil, apply)
	if !apply && (eligible > 0 || candidates > 0) {
		fmt.Println("Preview only. Run mug sync --refresh-apps to verify and save matching releases.")
	}
	return exitCode(failed != 0 || pkgStatus != 0)
}

func snapshotCommand(args []string) int {
	apply := len(args) > 0 && args[len(args)-1] == "--apply"
	if apply {
		args = args[:len(args)-1]
	}
	output := ""
	if len(args) == 4 && args[2] == "--store" && storePathPattern.MatchString(args[3]) {
		output, args = args[3], args[:2]
	}
	if len(args) != 2 || !userdir.ValidName(args[0]) || args[0] == "config" || !filepath.IsAbs(args[1]) {
		return console.UsageError("mug app snapshot NAME /absolute/Example.app [--store OUTPUT] [--apply]")
	}
	paths, err := pathsForUser()
	if err == nil {
		err = saveLocalApp(paths, args[0], args[1], output, apply, false)
	}
	if err != nil {
		console.Error("Cannot save local app", err)
		return 1
	}
	return 0
}

// A local snapshot is deliberately separate from a publisher archive. It
// can preserve ad-hoc apps but never gives them an automatic upgrade path.
func saveLocalApp(paths userPaths, name, path, output string, apply, batch bool) error {
	if apply {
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
	if cfg == nil && !apply {
		cfg = &userConfig{}
	}
	if cfg == nil {
		return errors.New("run mug config init first")
	}
	rel := strings.TrimPrefix(path, "/")
	if userdir.Within(paths.Home, path) {
		rel = "Home/" + strings.TrimPrefix(path, paths.Home+"/")
	}
	if real, err := filepath.EvalSymlinks(path); err != nil || real != path || !strings.HasSuffix(path, ".app") ||
		!(strings.HasPrefix(rel, "Applications/") || strings.HasPrefix(rel, "Home/Applications/")) {
		return errors.New("use a real app in /Applications or ~/Applications")
	}
	if _, err := os.Lstat(filepath.Join(path, "Contents/_MASReceipt/receipt")); !os.IsNotExist(err) {
		return errors.New("use mug store for App Store software")
	}
	meta, err := readInventoryPlist(context.Background(), path)
	if err != nil || (meta.Build == "" && output == "") || meta.Version == "" {
		return errors.New("no app identity, version or build")
	}
	paths.config = cfg
	if err := checkSnapshot(paths, name, path, meta.ID); err != nil {
		return err
	}
	store := backupStore(paths)
	var inputs []backup.Input
	previous := ""
	if id := cfg.recovery[name]; id != "" {
		g, err := store.Load(name, id)
		if err != nil {
			return err
		}
		for _, it := range g.Items {
			if it.Kind == "bundle" {
				if it.Path != rel || previous != "" {
					return errors.New("a different app is registered under this name")
				}
				if err := store.Verify(g); err != nil {
					return err
				}
				saved, e := localChange(paths, name, it)
				if e != nil || saved.bundleID != meta.ID {
					return errors.New("bundle identifier changed")
				}
				previous = saved.savedPath
				if saved.oldVersion == meta.Version && saved.oldBuild == meta.Build {
					if err := it.Match(path); err != nil {
						return errors.New("same release with different contents")
					}
					fmt.Println(name, "already matches the local recovery copy")
					return nil
				}
				if batch {
					if !saved.isUpgrade(meta) {
						return errors.New("not a comparable update")
					}
					if err := macapp.CheckSnapshotSigner(previous, path, meta.ID); err != nil {
						return err
					}
				}
				continue
			}
			src := filepath.Join(paths.Home, it.Path)
			if err := it.Match(src); err != nil {
				return err
			}
			if it.Kind == "link" {
				src = it.Target
			}
			inputs = append(inputs, backup.Input{Item: it, Source: src})
		}
	}
	if (batch || cfg.recovery[name] != "") && previous == "" {
		return errors.New("missing prior local app record")
	}
	var in backup.Input
	if output != "" {
		in, err = backup.InspectNixBundle(path, rel, output)
	} else {
		in, err = backup.Inspect(path, rel, "bundle")
	}
	if err != nil {
		return err
	}
	kind := "Local copy"
	if output != "" {
		kind = "Nix output"
		if !apply {
			if err := in.VerifyNixCopy(); err != nil {
				return err
			}
		}
	}
	version := meta.Version
	if meta.Build != "" && meta.Build != meta.Version {
		version += " (" + meta.Build + ")"
	}
	fmt.Printf("  %s  %s  %s  %s\n", kind, name, version, path)
	if !apply {
		fmt.Println("Preview only. Add --apply to keep this recovery source without publisher verification.")
		return nil
	}
	id, err := store.Save(name, append(inputs, in))
	if err != nil {
		return err
	}
	copyPath, err := store.BundlePath(in.Item)
	if err != nil {
		return err
	}
	if copied, err := snapshotMetadata(context.Background(), copyPath); err != nil || copied != meta {
		return errors.New("app metadata changed during backup")
	}
	if batch {
		if err := macapp.CheckSnapshotSigner(previous, copyPath, meta.ID); err != nil {
			return err
		}
	}
	if err := in.Match(path); err != nil {
		return err
	}
	next := cfg
	if previous != "" {
		next, err = cfg.edit("recovery", name, "")
		if err != nil {
			return err
		}
	}
	next, err = next.registerApp("recovery", name, fmt.Sprintf("%s = %q", toml.Key{name}.String(), id))
	if err != nil {
		return err
	}
	if err := writeConfig(paths, cfg.raw, next.raw); err != nil {
		return err
	}
	fmt.Printf("Saved a local recovery copy for %s.\n", name)
	if previous == "" {
		fmt.Println("To take the app to another Mac, preview a full transfer with mug export --dry-run. The configuration alone contains no app files.")
	}
	console.Debugf("Backup ID: %s\n", id)
	return nil
}
