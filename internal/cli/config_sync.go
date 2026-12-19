package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"nixmug/internal/cask"
	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/userdir"
)

func previewSync(requireFile bool) int {
	paths, err := pathsForUser()
	if err == nil {
		paths.config, err = readConfig(paths)
	}
	if err != nil {
		console.Error("Cannot read config.toml", err)
		return 1
	}
	state, err := loadState(paths)
	if err != nil {
		console.Error("Cannot read package records", err)
		return 1
	}
	if err := checkUnrecordedLinks(paths, state); err != nil {
		console.Error("Cannot sync", err)
		return 1
	}
	if paths.config == nil {
		for _, name := range sortedNames(state.Packages) {
			if _, err := needsRepair(paths, name, state.Packages[name]); err != nil {
				console.Error("Cannot sync "+name, err)
				return 1
			}
		}
		fmt.Println(paths.scope())
		if len(state.Packages) == 0 && !requireFile {
			fmt.Println("No CLI tools yet. Start with mug add ripgrep.")
			fmt.Println("Preview only. No changes made.")
			return 0
		}
		fmt.Println("No config.toml. Create one with mug config init.")
		if requireFile {
			return 1
		}
		fmt.Println("Without a configuration, mug sync rebuilds all registered CLI tools.")
		return 0
	}
	return syncConfigured(paths, state, true)
}

// A plan names the requested tool. Only include internal attributes and the
// serialized declaration when the user asks for details.
func (spec packageSpec) summary(channel string) string {
	if console.Verbose {
		return spec.line(channel)
	}
	name := spec.Condition.Name + spec.Condition.Requested
	if spec.Alias != "" {
		name += " as " + spec.Alias
	}
	if spec.source != "" {
		return name + " (custom source)"
	}
	if spec.channel != channel {
		name += " (" + spec.channel + ")"
	}
	return name
}

func syncConfigured(paths userPaths, state lockState, preview bool) int {
	cfg := paths.config
	if console.Verbose {
		fmt.Println("User  " + configPath(paths))
	} else {
		fmt.Println("User configuration")
	}
	var missing []installRequest
	var changes []installRequest
	var repair []string
	planned := cloneState(state)
	blocked := 0
	for _, name := range sortedKeys(cfg.packages) {
		spec := cfg.packages[name]
		rec, exists := state.Packages[name]
		old := fromRecord(name, rec)
		needs := false
		if exists {
			var err error
			needs, err = needsRepair(paths, name, rec)
			if err != nil {
				console.Error("Cannot sync "+name, err)
				blocked++
				continue
			}
		}
		if !exists || spec.canReplace(old) {
			commands, err := localCommands(spec)
			if err == nil && len(commands) != 0 {
				if rec.Migration != nil {
					err = checkMigratedPackageUpgrade(paths, name, rec, commands, planned)
				} else {
					err = checkPackageConflicts(paths, name, commands, planned)
				}
			}
			if err != nil {
				console.Error("Cannot install "+name, err)
				blocked++
				continue
			}
			planned.Packages[name] = packageRecord{Commands: append(append([]string{}, rec.Commands...), commands...)}
			if !exists {
				fmt.Printf("  Install  %s\n", spec.summary(cfg.channel))
				missing = append(missing, spec.installRequest)
			} else {
				fmt.Printf("  Change   %s -> %s (keep the current release for rollback)\n", old.summary(cfg.channel), spec.summary(cfg.channel))
				changes = append(changes, spec.installRequest)
			}
			if len(commands) == 0 {
				fmt.Println("    Commands will be checked for conflicts before installation.")
			}
			continue
		}
		if spec != old {
			fmt.Fprintf(os.Stderr, "%s changes package identity or source. Restore its declaration or import it under a new name.\n", name)
			blocked++
			continue
		}
		if needs {
			fmt.Println("  Repair  " + name)
			repair = append(repair, name)
		}
	}
	for _, name := range sortedNames(state.Packages) {
		if _, ok := cfg.packages[name]; !ok {
			// A removed declaration leaves ownership of the locked commands intact.
			needs, err := needsRepair(paths, name, state.Packages[name])
			switch {
			case err != nil:
				console.Error("Cannot sync "+name, err)
				blocked++
			case needs:
				fmt.Printf("  Repair  %s (keep the locked version, leave undeclared)\n", name)
				repair = append(repair, name)
			default:
				fmt.Printf("  Keep    %s (undeclared, remove explicitly with mug remove %s)\n", name, name)
			}
		}
	}
	apps, err := recordedApps()
	if err != nil {
		console.Error("Cannot verify app records", err)
		return 1
	}
	var addApps []string
	var saved []macapp.SavedApp
	var catalog map[string]macapp.Distribution
	// On a new Mac, local restore records and native tools may still be
	// missing. Report them without blocking unrelated Nix installations.
	incomplete := 0
	for _, issue := range archiveProblems(paths, cfg) {
		fmt.Fprintln(os.Stderr, issue)
		incomplete++
	}
	for _, name := range sortedKeys(cfg.apps) {
		want := cfg.apps[name]
		if source, ok := apps[name]; ok {
			if source != want {
				fmt.Fprintf(os.Stderr, "App %s uses %s, config.toml requests %s. Keeping the existing copy.\n", name, source, want)
				blocked++
			}
			continue
		}
		if want == "import" || want == "dmg" {
			fmt.Fprintf(os.Stderr, "Missing restore record for %s. Use mug app import or mug app install with the original source.\n", name)
			incomplete++
			continue
		}
		if catalog == nil {
			catalog, err = macapp.LoadCatalog()
			if err != nil {
				console.Error("Cannot read personal catalog", err)
				return 1
			}
			saved, err = savedAppIdentities(paths)
			if err != nil {
				console.Error("Cannot check saved apps", err)
				return 1
			}
		}
		entry, inCatalog := catalog[name]
		if inCatalog != (want == "catalog") {
			fmt.Fprintf(os.Stderr, "Cannot verify the requested %s source for %s.\n", want, name)
			blocked++
			continue
		}
		var installPath string
		if inCatalog {
			if existingApp(paths.Home, entry.BundleName) {
				fmt.Fprintf(os.Stderr, "%s is already installed. Use mug app import with the existing path.\n", name)
				blocked++
				continue
			}
			installPath = filepath.Join(paths.Home, "Applications", "NixMug", entry.BundleName)
		}
		if err := macapp.CheckSavedApps(saved, name, installPath, entry.BundleID); err != nil {
			console.Error("Cannot install "+name, err)
			blocked++
			continue
		}
		fmt.Printf("  Install app  %s (%s)\n", name, want)
		addApps = append(addApps, name)
	}
	if len(cfg.services) > 0 {
		if console.Verbose {
			fmt.Printf("  LaunchAgents  %d declarations. Inspect with mug service list.\n", len(cfg.services))
		}
		for _, it := range serviceInventory(paths, cfg) {
			if it.Changed {
				fmt.Printf("  Service  %s  %s\n", it.Name, it.Next)
				incomplete++
			}
		}
	}
	if len(cfg.storeApps) > 0 {
		apps, err := storeApps(paths)
		if err != nil {
			console.Error("Check App Store apps", err)
			incomplete++
		}
		if console.Verbose {
			fmt.Printf("  App Store  %d declarations. Preview missing apps with mug store sync --all.\n", len(cfg.storeApps))
		}
		for _, it := range apps {
			if it.Managed && it.Status != "" {
				fmt.Printf("  App Store  %s  %s  ·  mug store list\n", it.Name, it.Status)
				incomplete++
			}
		}
	}
	for _, name := range sortedKeys(cfg.installers) {
		if err := installerStatus(paths, cfg.installers[name]); err != nil {
			console.Error("Check installer "+name, err)
			incomplete++
		} else if !console.Verbose {
			continue
		} else if rec := cfg.installers[name]; rec.App != "" {
			fmt.Printf("  PKG  %s  signed app matches (%s)\n", name, rec.App)
		} else {
			fmt.Printf("  PKG  %s  receipts match\n", name)
		}
	}
	var copies, outputs, checked int
	for _, name := range sortedKeys(cfg.recovery) {
		g, err := backupStore(paths).Load(name, cfg.recovery[name])
		if err == nil {
			err = checkLocalRecovery(paths, g, false)
		}
		if err != nil {
			console.Error("Check local recovery "+name, err)
			incomplete++
		} else {
			checked++
			for _, item := range g.Items {
				if item.Kind == "bundle" {
					if item.Target != "" {
						outputs++
					} else {
						copies++
					}
				}
			}
		}
	}
	if checked > 0 && console.Verbose {
		fmt.Printf("  Recovery  %d local app copies, %d Nix app outputs, %d groups checked. Check installed versions with mug doctor.\n", copies, outputs, checked)
	}
	if len(cfg.providers) > 0 {
		items, warnings := collectLocalTools(paths, nil)
		for _, w := range warnings {
			fmt.Fprintln(os.Stderr, w)
			incomplete++
		}
		if console.Verbose {
			fmt.Printf("Via existing providers: %d. Preview with mug upgrade --external --dry-run.\n", len(cfg.providers))
		}
		for _, key := range sortedKeys(cfg.providers) {
			if _, err := cfg.providers[key].command(paths, items, false); skipCask(err) {
				fmt.Printf("  Keep %s (%s): %s.\n", key, cfg.providers[key].kind, err)
			} else if err != nil {
				console.Error("  Check "+key+" ("+cfg.providers[key].kind+")", err)
				incomplete++
			}
		}
	}
	fmt.Printf("Configured: %d CLI packages, %d app archives. Pending: %d installs, %d repairs, %d changes. Unresolved: %d.\n", len(cfg.packages), len(cfg.apps), len(missing)+len(addApps), len(repair), len(changes), blocked+incomplete)
	if preview {
		fmt.Println("Preview only. No changes made.")
	}
	if preview || blocked != 0 {
		return exitCode(blocked+incomplete != 0)
	}
	failed := incomplete != 0
	if len(repair) > 0 && rebuildPackages(paths, &state, repair) != 0 {
		failed = true
	}
	if requests := append(changes, missing...); len(requests) > 0 && installRequests(paths, state, requests, true) != 0 {
		failed = true
	}
	for _, name := range addApps {
		if macapp.Run([]string{"install", name}, saved...) != 0 {
			failed = true
		}
	}
	return exitCode(failed)
}

// Inspect available local outputs without realizing a package. The channel
// may advance, so installRequests also checks the exact built commands.
func localCommands(spec packageSpec) ([]string, error) {
	if spec.Alias != "" {
		return []string{spec.Alias}, nil
	}
	if spec.source != "" {
		record, err := resolveCustomRecord(context.Background(), spec.source, true)
		if err != nil {
			return nil, nil
		}
		if _, err := os.Stat(record.Output); errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return packageCommands(record.Output)
	}
	for _, attr := range candidateAttributes(spec.Condition) {
		ref := "github:NixOS/nixpkgs/" + spec.channel + "#" + legacyAarch64DarwinPackageSet + "." + attr
		r, err := resolveCustomRecord(context.Background(), ref, true)
		if err != nil || spec.Condition.Kind != versionConditionNone && !spec.Condition.matches(r.ResolvedVersion) {
			continue
		}
		if commands, err := packageCommands(r.Output); err == nil {
			return commands, nil
		}
		break
	}
	return nil, nil
}

func needsRepair(paths userPaths, name string, rec packageRecord) (bool, error) {
	if err := verifyPackageRoot(paths, name, rec); err != nil {
		return false, err
	}
	return checkCommandLinks(paths, name, rec)
}

func checkCommandLinks(paths userPaths, name string, rec packageRecord) (bool, error) {
	repair := false
	for _, cmd := range rec.Commands {
		path := filepath.Join(paths.BinDir, cmd)
		target := commandTarget(paths, name, rec, cmd)
		actual, err := os.Readlink(path)
		if errors.Is(err, os.ErrNotExist) {
			repair = true
			continue
		}
		if err != nil || actual != target {
			return false, fmt.Errorf("will not replace an unrelated file or link: %s", path)
		}
		if info, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
			repair = true
		} else if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return false, fmt.Errorf("cannot verify executable: %s", path)
		}
	}
	return repair, nil
}

func validAppSource(name, source string) bool {
	if !userdir.ValidName(name) && !cask.ValidToken(name) {
		return false
	}
	switch source {
	case "cask":
		return cask.ValidToken(name)
	case "catalog", "import", "dmg":
		return true
	}
	return false
}

func recordedApps() (map[string]string, error) {
	records, warnings := macapp.InventoryRecords()
	if len(warnings) != 0 {
		return nil, errors.New(strings.Join(warnings, ", "))
	}
	out := make(map[string]string)
	for _, r := range records {
		out[r.Name] = recordedAppSource(r)
	}
	return out, nil
}

func recordedAppSource(r macapp.Record) string {
	switch {
	case r.Placement == "external":
		return "import"
	case r.SourceKind == "homebrew-cask" || r.SourceToken != "":
		return "cask"
	case r.SourceKind == "catalog" || r.SourceCatalog == "personal":
		return "catalog"
	default:
		return "dmg"
	}
}

func existingApp(home, bundle string) bool {
	for _, dir := range []string{"/Applications", filepath.Join(home, "Applications"), filepath.Join(home, "Applications", "Home Manager Apps")} {
		if _, err := os.Lstat(filepath.Join(dir, bundle)); !errors.Is(err, os.ErrNotExist) {
			return true
		}
	}
	return false
}

// The app manager checks the bundle and chooses the managed name. Only record
// a confirmed addition. Direct sources and local paths remain in private state.
func registerApp(args []string) int {
	paths, err := pathsForUser()
	if err != nil {
		console.Error("Cannot locate configuration", err)
		return 1
	}
	unlock, err := lockUser(paths)
	if err != nil {
		console.Error("Cannot lock user state", err)
		return 1
	}
	defer unlock()
	cfg, err := readConfig(paths)
	if err != nil {
		console.Error("Cannot read config.toml", err)
		return 1
	}
	if cfg == nil {
		return macapp.Run(args)
	}
	paths.config = cfg
	saved, err := savedAppIdentities(paths)
	if err != nil {
		console.Error("Cannot check saved apps", err)
		return 1
	}
	before, err := recordedApps()
	if err != nil {
		console.Error("Cannot read app records", err)
		return 1
	}
	if code := macapp.Run(args, saved...); code != 0 {
		return code
	}
	after, err := recordedApps()
	if err != nil {
		console.Error("Check the new app record before editing config.toml", err)
		return 1
	}
	for name, source := range after {
		if _, ok := before[name]; ok {
			continue
		}
		if want, ok := cfg.apps[name]; ok {
			if want != source {
				fmt.Fprintf(os.Stderr, "App %s was recorded as %s. Review the conflicting entry in config.toml.\n", name, source)
				return 1
			}
			continue
		}
		line := fmt.Sprintf("%s = %q", toml.Key{name}.String(), source)
		next, err := cfg.registerApp("apps", name, line)
		if err == nil {
			err = writeConfig(paths, cfg.raw, next.raw)
		}
		if err != nil {
			console.Error("App recorded. Add this line under [apps] in config.toml: "+line, err)
			return 1
		}
		cfg = next
	}
	return 0
}
