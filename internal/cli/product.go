package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/versions"
)

// An installer is a recovery record. Its root, the app on disk and any CLI
// matching the search stay distinct. These aliases never authorize a change.
func installerRecord(paths userPaths, name string, rec macapp.Installer) inventoryItem {
	it := inventoryItem{Name: name, Source: "nixmug-pkg", Kind: "installer",
		Version: rec.Receipts[name], Path: rec.Root(paths.StateDir), Status: "reference",
		Via: "pkgutil", Next: "Receipts match. Verify the PKG with mug pkg restore " + name}
	if rec.App != "" {
		it.Application = filepath.Join("/Applications", rec.App)
		it.Aliases = []string{rec.App, strings.TrimSuffix(rec.App, ".app"), snapshotName(rec.App, name)}
	}
	return it
}

func inspectInstaller(ctx context.Context, paths userPaths, name string, rec macapp.Installer) inventoryItem {
	it := installerRecord(paths, name, rec)
	verified, change := rec.InspectInstalled(ctx)
	if rec.App != "" {
		p, err := readInventoryPlist(ctx, it.Application)
		switch {
		case err != nil || !macapp.ValidBundleID(p.ID) || p.Version == "":
			if verified {
				verified, change = false, fmt.Errorf("cannot verify the app identity and version for %s", rec.App)
			}
		case verified:
			it.Via, it.Installed, it.BundleID = "codesign", p.Version, p.ID
		default:
			// A plist may locate a broken installation but cannot link it
			// to another record as a verified product.
			it.Aliases = append(it.Aliases, p.ID)
		}
	}
	if _, err := rec.StorePath(paths.StateDir); err != nil {
		it.Status, it.Next = "missing", err.Error()
	} else if !verified {
		it.Status, it.Changed, it.Next = "unknown", true, change.Error()
	} else if change != nil {
		it.Status, it.Changed, it.Next = "changed", true, change.Error()
		if rec.Source != "" && (rec.App == "" || versions.UpdateStatus(it.Version, "", it.Installed, "") == "available") {
			it.Next += ". Preview with mug pkg fetch " + name
			it.refreshCandidate = rec.App != ""
		}
	} else if rec.App != "" {
		it.Next = "Signed app matches. Verify the PKG with mug pkg restore " + name
	}
	return it
}

// Carry search names only across the recorded location and verified identity.
// Never join unrelated rows just because a title or command happens to match.
func linkInstallerAliases(items []inventoryItem) {
	for i := range items {
		pkg := &items[i]
		if pkg.Kind != "installer" || pkg.Application == "" || pkg.BundleID == "" {
			continue
		}
		for j := range items {
			app := &items[j]
			if app.Kind != "app" || app.Path != pkg.Application || app.BundleID != pkg.BundleID {
				continue
			}
			app.Aliases = append(app.Aliases, pkg.Name)
			pkg.Aliases = append(pkg.Aliases, app.Name)
			pkg.Aliases = uniqueSorted(append(pkg.Aliases, app.Commands...))
		}
	}
}

func (it inventoryItem) matchesName(name string) bool {
	keys := []string{it.Name, it.BundleID, it.cask}
	if it.Kind == "app" {
		keys = append(keys, appKeys(strings.TrimSuffix(filepath.Base(it.Path), ".app"), it.BundleID)...)
	}
	keys = append(keys, it.Aliases...)
	keys = append(keys, it.Commands...)
	return slices.ContainsFunc(keys, func(key string) bool {
		return key != "" && strings.EqualFold(key, name)
	})
}

// Inspect only candidates. In particular a normal CLI lookup must not invoke
// pkgutil or codesign on every unrelated installer on this Mac.
func matchingInstallers(ctx context.Context, extensions *macapp.ExtensionSnapshot, paths userPaths, names []string) []inventoryItem {
	if paths.config == nil || len(names) == 0 {
		return nil
	}
	var matches []inventoryItem
	for _, id := range sortedKeys(paths.config.installers) {
		rec := paths.config.installers[id]
		ref := installerRecord(paths, id, rec)
		if !slices.ContainsFunc(names, ref.matchesName) {
			if rec.App == "" || !slices.ContainsFunc(names, macapp.ValidBundleID) {
				continue
			}
			p, err := readInventoryPlist(ctx, ref.Application)
			if err != nil || !slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(p.ID, name) }) {
				continue
			}
		}
		it := inspectInstaller(ctx, paths, id, rec)
		if slices.ContainsFunc(names, it.matchesName) {
			it.Extensions = extensions.Inspect(ctx, it.Application, it.BundleID, rec.Team)
			matches = append(matches, it)
		}
	}
	return matches
}

func printInstallerDetails(it inventoryItem) bool {
	name := it.displayName(false)
	if it.Installed != "" {
		fmt.Printf("Application  %s  %s\n", strings.TrimSuffix(name, " PKG"), terminalText(it.Installed))
	}
	fmt.Printf("Recovery     %s  %s", name, terminalText(it.Version))
	if it.Status == "reference" {
		fmt.Print("  ·  Matches")
	}
	fmt.Println()
	if console.Verbose {
		fmt.Printf("  %s  %s\n", it.Name, terminalText(it.Path))
	}
	if it.Changed || it.Status == "missing" {
		fmt.Println("  " + terminalText(it.nextStep(console.Verbose)))
	}
	return printExtensions(os.Stdout, it.Extensions) && it.Status != "missing" && it.Status != "unknown"
}

func printAppCheck(ctx context.Context, extensions *macapp.ExtensionSnapshot, paths userPaths, app managedApp, apps []managedApp) bool {
	if app.section == "transfer_apps" {
		if _, _, err := stagedCopies(paths, []string{app.name}); err != nil {
			console.Error("Cannot verify transferred copy", err)
			return false
		}
		fmt.Printf("%s  %s  ·  transferred copy verified. Review with mug app recovery %s\n", recoveryMode(app.archived), app.name, app.name)
		return true
	}
	if app.archived {
		if err := app.verifyStoredCopy(paths); err != nil {
			console.Error("Cannot verify archived copy", err)
			return false
		}
		fmt.Printf("Archive only  %s  %s  ·  saved copy verified\n", terminalText(app.title), terminalText(app.oldVersion))
		if live, _ := app.installed(ctx); live.ID != "" {
			fmt.Printf("Preview adding it back: mug app recovery %s include\n", app.name)
		}
		return true
	}
	if app.section == "app_store" {
		items, err := storeAppsContext(ctx, paths)
		if err != nil {
			console.Error("Cannot inspect App Store apps", err)
			return false
		}
		for _, it := range items {
			if it.BundleID != app.bundleID {
				continue
			}
			if !it.Managed || it.Source != "app-store" || it.Status == "conflict" || it.Status == "missing" {
				fmt.Printf("App Store    %s  ·  %s\n", terminalText(app.title), terminalText(it.Status))
				return false
			}
			fmt.Printf("App Store    %s  %s\n", terminalText(app.title), terminalText(it.Version))
			return printExtensions(os.Stdout, extensions.Inspect(ctx, it.Path, app.bundleID, ""))
		}
		fmt.Printf("App Store    %s  ·  Cannot verify installed app\n", terminalText(app.title))
		return false
	}
	live, status := app.installed(ctx)
	if live.ID == "" {
		fmt.Printf("Application  %s  ·  %s\n", terminalText(app.title), status)
	} else {
		fmt.Printf("Application  %s  %s\n", terminalText(app.title), terminalText(live.Version))
	}
	fmt.Printf("Recovery     %s  %s", app.label(), terminalText(app.oldVersion))
	if status == appDifferentVersion || status == appDifferentBuild {
		fmt.Print("  ·  ", status, ". Preview with ", appRefreshHint(app.path))
	} else if status == appMissing {
		fmt.Print("  ·  Review with mug app recovery ", app.lookupKey(apps))
	}
	fmt.Println()
	if live.ID != "" {
		var team string
		if app.record != nil {
			team = app.record.TeamID
		}
		return printExtensions(os.Stdout, extensions.Inspect(ctx, app.path, app.bundleID, team))
	}
	return false
}

func (it inventoryItem) reviewExtensions() bool {
	return slices.ContainsFunc(it.Extensions, macapp.ExtensionCheck.NeedsReview)
}

func extensionSummary(c macapp.ExtensionCheck) string {
	if c.Bundled == "" {
		return "System extension  ·  Unable to verify"
	}
	version := func(v, build string) string {
		if v == "" {
			return "unconfirmed"
		}
		if console.Verbose || c.State == "different" && (c.Bundled == c.Registered && c.Build != c.RegisteredBuild ||
			c.Bundled == c.ProcessVersion && c.Build != c.ProcessBuild) {
			return v + " (" + build + ")"
		}
		return v
	}
	line := "System extension  " + version(c.Bundled, c.Build)
	if !console.Verbose && c.State == "enabled" && c.ProcessVersion != "" && !c.Pending {
		return terminalText(line + "  ·  registration and process bundle match")
	}
	if c.Registered != "" {
		line += "  ·  registered " + version(c.Registered, c.RegisteredBuild)
	} else if c.Unregistered || c.State == "not enabled" {
		line += "  ·  no active registration"
	} else if c.Pending {
		line += "  ·  activation pending"
	} else {
		line += "  ·  registration unknown"
	}
	if c.Registered != "" && c.Pending {
		line += "  ·  change pending"
	}
	if c.Registered != "" || c.ProcessVersion != "" {
		line += "  ·  process bundle " + version(c.ProcessVersion, c.ProcessBuild)
	}
	if c.State == "different" {
		line += "  ·  Versions differ. Recheck after the app finishes updating."
	}
	if console.Verbose {
		line += "  " + c.ID
	}
	return terminalText(line)
}

func printExtensions(out io.Writer, checks []macapp.ExtensionCheck) bool {
	verified := true
	for _, check := range checks {
		fmt.Fprintln(out, "   ", extensionSummary(check))
		if check.Bundled == "" {
			verified = false
		}
	}
	return verified
}
