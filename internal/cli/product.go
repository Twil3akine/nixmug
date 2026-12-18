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
	verified, change := rec.InspectInstalled()
	if verified {
		it.Via = "codesign"
		if p, err := readInventoryPlist(ctx, it.Application); err == nil {
			it.Installed, it.BundleID = p.Version, p.ID
		}
	}
	if _, err := rec.StorePath(paths.StateDir); err != nil {
		it.Status, it.Next = "missing", err.Error()
	} else if change != nil {
		it.Status, it.Changed, it.Next = "changed", true, change.Error()
		if rec.Source != "" {
			it.Next += ". Preview with mug pkg fetch " + name
			it.refreshCandidate = versions.UpdateStatus(it.Version, "", it.Installed, "") == "available"
		}
	} else if verified {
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
func matchingInstallers(paths userPaths, names []string) []inventoryItem {
	if paths.config == nil || len(names) == 0 {
		return nil
	}
	var matches []inventoryItem
	ctx := context.Background()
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
			it.Extensions = macapp.InspectExtensions(ctx, it.Application, it.BundleID, rec.Team)
			matches = append(matches, it)
		}
	}
	return matches
}

func printInstallerDetails(it inventoryItem) {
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
	printExtensions(os.Stdout, it.Extensions)
}

func printAppCheck(app managedApp) bool {
	if app.path == "" {
		fmt.Printf("App Store    %s  ·  registered\n", terminalText(app.title))
		return true
	}
	live, err := snapshotMetadata(context.Background(), app.path)
	if err != nil || live.ID != app.bundleID {
		fmt.Printf("Application  %s  ·  Cannot verify installed app\n", terminalText(app.title))
	} else {
		fmt.Printf("Application  %s  %s\n", terminalText(app.title), terminalText(live.Version))
	}
	fmt.Printf("Recovery     %s  %s", app.label(), terminalText(app.oldVersion))
	if err == nil && live.ID == app.bundleID && (live.Version != app.oldVersion || live.Build != app.oldBuild) {
		fmt.Print("  ·  Review with mug sync --refresh-apps --dry-run")
	}
	fmt.Println()
	if err == nil && live.ID == app.bundleID {
		var team string
		if app.record != nil {
			team = app.record.TeamID
		}
		printExtensions(os.Stdout, macapp.InspectExtensions(context.Background(), app.path, app.bundleID, team))
	}
	return err == nil && live.ID == app.bundleID
}

func (it inventoryItem) extensionDiffers() bool {
	return slices.ContainsFunc(it.Extensions, func(c macapp.ExtensionCheck) bool { return c.State == "different" })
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
	} else if c.State == "not enabled" {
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

func printExtensions(out io.Writer, checks []macapp.ExtensionCheck) {
	for _, check := range checks {
		fmt.Fprintln(out, "   ", extensionSummary(check))
	}
}
