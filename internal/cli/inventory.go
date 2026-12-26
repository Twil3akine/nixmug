package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/userdir"
)

type inventoryReport struct {
	Online   bool            `json:"online"`
	Items    []inventoryItem `json:"items"`
	Warnings []string        `json:"warnings,omitempty"`
}

type inventoryOptions struct {
	update, offline, json, all, registries bool
	names                                  []string
	progress                               io.Writer
}

func parseInventoryOptions(update bool, args []string) (inventoryOptions, error) {
	opts := inventoryOptions{update: update}
	seen := map[string]bool{}
	for _, a := range args {
		if a == "" || !safeInventoryText(a) {
			return opts, fmt.Errorf("invalid target name")
		}
		if seen[a] {
			continue
		}
		seen[a] = true
		switch {
		case a == "--json":
			opts.json = true
		case update && a == "--offline":
			opts.offline = true
		case update && a == "--registries":
			opts.registries = true
		case a == "--all":
			opts.all = update
		case strings.HasPrefix(a, "-"):
			return opts, fmt.Errorf("unsupported option for a read-only check: %s", a)
		default:
			opts.names = append(opts.names, a)
		}
	}
	if opts.all && len(opts.names) > 0 {
		return opts, fmt.Errorf("--all cannot be combined with target names")
	}
	if opts.offline && opts.registries {
		return opts, fmt.Errorf("--offline cannot be combined with --registries")
	}
	return opts, nil
}

func inventoryCLI(update bool, args []string) int {
	opts, err := parseInventoryOptions(update, args)
	if err != nil {
		return console.UsageError(err.Error())
	}
	paths, err := pathsForUser()
	if err != nil {
		console.Error("cannot determine the user's home directory", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	if opts.update && !opts.json && console.Interactive() {
		opts.progress = os.Stderr
	}
	report, missing := inventory(ctx, paths, opts)
	if opts.json {
		if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
			return 1
		}
	} else {
		printInventory(os.Stdout, report, !opts.update || opts.all || len(opts.names) > 0 || opts.offline)
	}
	return exitCode(missing || len(report.Warnings) > 0)
}

func inventory(ctx context.Context, paths userPaths, opts inventoryOptions) (inventoryReport, bool) {
	report := inventoryReport{Online: opts.update && !opts.offline}
	if opts.progress != nil {
		fmt.Fprintln(opts.progress, "Scanning installed apps and packages…")
	}
	managed, err := loadState(paths)
	if err != nil {
		report.Warnings = append(report.Warnings, "Cannot read NixMug CLI records")
		managed = lockState{}
	}
	items, warnings := collectNixInventory(ctx, paths, managed)
	report.Warnings = append(report.Warnings, warnings...)
	items, warnings = collectLocalTools(paths, items)
	report.Warnings = append(report.Warnings, warnings...)
	items, warnings = collectInstalledApps(ctx, paths, items)
	report.Warnings = append(report.Warnings, warnings...)
	cfg, err := readConfig(paths)
	paths.config = cfg
	if err != nil {
		report.Warnings = append(report.Warnings, "Cannot read recovery records from config.toml")
	} else if cfg != nil {
		items = collectRecovery(ctx, paths, cfg, &report, items)
		items = storeInventory(items, cfg.storeApps, false)
		items = append(items, serviceInventory(paths, cfg)...)
		for _, name := range sortedKeys(cfg.installers) {
			items = append(items, inspectInstaller(ctx, paths, name, cfg.installers[name]))
		}
		linkInstallerAliases(items)
	}
	missingAppHints(paths, items)

	// Detect two owners before filtering, so asking for a single package
	// still tells the user about a competing copy under another name.
	markInventoryConflicts(items)
	filtered, missing := selectInventory(items, opts.names)
	report.Items = filtered
	for _, name := range missing {
		report.Warnings = append(report.Warnings, "Not found: "+name)
	}
	if report.Online && len(report.Items) > 0 {
		if opts.progress != nil {
			fmt.Fprintf(opts.progress, "Checking for updates…  Items: %d\n", len(report.Items))
		}
		report.Warnings = append(report.Warnings, checkInventory(ctx, report.Items, opts.registries)...)
	}
	var extensions macapp.ExtensionSnapshot
	for i := range report.Items {
		it := &report.Items[i]
		if ctx.Err() == nil && it.Kind == "app" && it.Status != "missing" {
			var team string
			if it.app != nil {
				team = it.app.TeamID
			}
			it.Extensions = extensions.Inspect(ctx, it.Path, it.BundleID, team)
		}
		if it.Status == "" {
			it.Status = "unchecked"
			if report.Online {
				it.Status = "unknown"
			}
		}
	}
	if ctx.Err() != nil {
		report.Warnings = append(report.Warnings, "Inventory incomplete. Retry the check.")
	}
	sort.SliceStable(report.Items, func(i, j int) bool {
		a, b := report.Items[i], report.Items[j]
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Path < b.Path
	})
	return report, len(missing) != 0
}

func safeInventoryText(s string) bool {
	return len(s) <= 512 && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
}

func selectInventory(items []inventoryItem, names []string) ([]inventoryItem, []string) {
	selected := make([]inventoryItem, 0, len(items))
	found := make(map[string]bool)
	for _, it := range items {
		matched := len(names) == 0
		for _, n := range names {
			if it.matchesName(n) {
				matched = true
				found[n] = true
			}
		}
		if matched {
			selected = append(selected, it)
		}
	}
	var missing []string
	for _, name := range names {
		if !found[name] {
			missing = append(missing, name)
		}
	}
	return selected, missing
}

func markInventoryConflicts(items []inventoryItem) {
	first := map[string]int{}
	conflicts := map[string]bool{}
	for i, it := range items {
		keys := []string{"package:" + it.Name}
		for _, cmd := range it.Commands {
			if validCommand(cmd) {
				keys = append(keys, "command:"+cmd)
			}
		}
		if it.Kind == "app" {
			keys = nil
			if it.BundleID != "" {
				keys = []string{"app:" + it.BundleID}
			}
		} else if it.Kind == "flake" || it.Kind == "installer" || it.Kind == "service" || it.Kind == "font" {
			continue
		}
		for _, k := range keys {
			if j, ok := first[k]; ok {
				if i == j || it.Path != "" && it.Path == items[j].Path {
					continue
				}
				items[i].Duplicate = true
				items[j].Duplicate = true
				if cmd, ok := strings.CutPrefix(k, "command:"); ok {
					conflicts[cmd] = true
				}
			} else {
				first[k] = i
			}
		}
	}
	// A second file on disk is not necessarily the one selected by the
	// current shell. Do not execute either file to determine precedence.
	for i := range items {
		it := &items[i]
		for _, cmd := range it.Commands {
			if !conflicts[cmd] {
				continue
			}
			path := it.Path
			if it.Source == "npm" || it.Source == "cargo" {
				// These records store one bin path for all commands in the package.
				path = filepath.Join(filepath.Dir(path), cmd)
			}
			target, err := filepath.EvalSymlinks(path)
			if err != nil {
				continue
			}
			for _, candidate := range pathCandidates(cmd) {
				if candidate.selected && (candidate.path == path || userdir.Within(target, candidate.resolvedPath)) {
					it.Selected = append(it.Selected, cmd)
					break
				}
			}
		}
	}
}

var inventoryStatus = map[string]string{
	"available": "Updates available", "current": "Matches published version", "ahead": "Installed version is newer",
	"unknown": "unknown", "pinned": "pinned", "unchecked": "not checked", "missing": "not found",
	"changed": "unapplied changes", "blocked": "not supported on this system",
	"reference": "reference only", "conflict": "conflict",
}

var inventorySources = map[string]string{
	"nixmug": "NixMug", "nixmug-app": "NixMug apps", "nixmug-local": "Local recovery", "nixmug-output": "Nix recovery", "nixmug-pkg": "Recovery installers", "mac-app": "Mac apps",
	"home-manager": "Home Manager", "nix-profile": "Nix profile", "app-store": "App Store",
	"homebrew-cask": "Homebrew Cask", "homebrew-formula": "Homebrew Formula", "macos": "macOS",
	"local": "Other CLI tools", "flake": "flake.lock", "cargo": "Cargo",
}

func terminalText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return '�'
		}
		return r
	}, s)
}

func (it inventoryItem) displayName(detailed bool) string {
	if !detailed && it.Kind == "installer" && it.Application != "" {
		return terminalText(strings.TrimSuffix(filepath.Base(it.Application), ".app")) + " PKG"
	}
	if !detailed && it.Kind == "app" && strings.HasSuffix(it.Path, ".app") {
		return terminalText(strings.TrimSuffix(filepath.Base(it.Path), ".app"))
	}
	return it.Name
}

func (it inventoryItem) nextStep(detailed bool) string {
	if !detailed && it.Changed {
		switch it.Kind {
		case "flake":
			return "System changes pending. Compare with mug update --offline -v " + it.Name
		case "installer", "app":
			if it.refreshCandidate {
				return "Preview recovery updates with mug sync --refresh-apps --dry-run"
			}
		}
	}
	return it.Next
}

func printInventory(out io.Writer, report inventoryReport, showAll bool) {
	updates, changed, duplicates, unknown, references, blocked := 0, 0, 0, 0, 0, 0
	for _, it := range report.Items {
		switch it.Status {
		case "available":
			updates++
		case "blocked":
			blocked++
		case "reference":
			references++
		}
		if it.Changed {
			changed++
		}
		if it.Duplicate {
			duplicates++
		}
		if it.Status == "unknown" || it.Status == "missing" || slices.ContainsFunc(it.Extensions, func(c macapp.ExtensionCheck) bool { return c.State == "unknown" }) {
			unknown++
		}
	}
	fmt.Fprintf(out, "Items checked: %d  Differences from records: %d  Duplicate candidates: %d", len(report.Items), changed, duplicates)
	if report.Online {
		fmt.Fprintf(out, "\nUpdates available: %d  Not supported: %d  Reference only: %d  Unknown or missing: %d", updates, blocked, references, unknown)
	}
	fmt.Fprintln(out)
	last := ""
	hiddenChecks := false
	for _, it := range report.Items {
		if !showAll && !it.Changed && !it.reviewExtensions() && !it.Duplicate && it.Status != "available" && it.Status != "changed" && it.Status != "missing" && it.Status != "conflict" && it.Status != "blocked" {
			if it.Status == "reference" || it.Status == "unknown" || it.Status == "unchecked" {
				hiddenChecks = true
			}
			continue
		}
		if last != it.Source {
			label := inventorySources[it.Source]
			if !console.Verbose {
				switch it.Source {
				case "flake":
					label = "System configuration"
				case "launchd":
					label = "Services"
				}
			}
			if label == "" {
				label = it.Source
			}
			fmt.Fprintf(out, "\n[%s]\n", terminalText(label))
			last = it.Source
		}
		v, recorded := it.Version, it.Recorded
		line := it.displayName(console.Verbose)
		if it.Kind == "flake" && !console.Verbose {
			v, recorded = "", ""
		} else if v == "" {
			v = "version unknown"
		}
		showLatestBuild := it.LatestBuild != "" && it.LatestBuild != it.Build && (console.Verbose || it.Version == it.Latest)
		showRecordedBuild := it.RecordedBuild != "" && it.Changed && (console.Verbose || it.Version == it.Recorded)
		if it.Build != "" && (showLatestBuild || showRecordedBuild) {
			v += " (" + it.Build + ")"
		}
		if v != "" {
			line += "  " + v
		}
		showLatest := it.Latest != "" && it.Status != "current" &&
			(console.Verbose || it.Kind != "flake" && (it.Latest != it.Version || showLatestBuild))
		if showLatest {
			if it.Status == "available" {
				line += " → " + it.Latest
			} else {
				line += "  Published " + it.Latest
			}
			if showLatestBuild {
				line += " (" + it.LatestBuild + ")"
			}
		}
		status := inventoryStatus[it.Status]
		if it.Kind == "installer" && it.Status == "changed" {
			status = ""
		}
		if status != "" && it.Status != "unchecked" && (it.Status != "unknown" || it.Version != "") &&
			(console.Verbose || it.Status != "available" || !showLatest) {
			line += "  " + status
		}
		if console.Verbose && it.Via != "" {
			line += " [" + it.Via + "]"
		}
		if it.Duplicate {
			line += "  possible duplicate"
		}
		if console.Verbose && len(it.Selected) > 0 {
			line += "  first in PATH: " + strings.Join(it.Selected, ", ")
		}
		if it.Installed != "" {
			line += "  ·  installed " + it.Installed
		}
		if it.Changed {
			if it.Kind != "flake" {
				line += "  differs from record"
			}
			if recorded != "" {
				line += " (recorded " + recorded
				if showRecordedBuild {
					line += " / " + it.RecordedBuild
				}
				line += ")"
			}
		}
		fmt.Fprintln(out, " ", terminalText(line))
		printExtensions(out, it.Extensions)
		if console.Verbose || it.Changed || it.Duplicate || it.Status != "unchecked" && it.Status != "current" {
			for _, note := range it.Notes {
				fmt.Fprintln(out, "   ", terminalText(note))
			}
		}
		if console.Verbose && showAll && it.ImportSource != "" {
			fmt.Fprintln(out, "    Restore DMG match candidate:", terminalText(it.ImportSource), "(unverified)")
		}
		if it.Next != "" && (it.Changed || it.Status == "missing" || it.Status == "conflict" || showAll && (it.Duplicate || it.Status == "available" || it.Status == "unknown" || it.Status == "reference" && console.Verbose)) {
			fmt.Fprintln(out, "   ", terminalText(it.nextStep(console.Verbose)))
		}
	}
	for _, w := range report.Warnings {
		fmt.Fprintln(out, "Warning:", terminalText(w))
	}
	if duplicates > 0 {
		fmt.Fprintln(out, "\nCheck which executable runs with `mug doctor <command>`.")
	}
	if report.Online && hiddenChecks {
		fmt.Fprintln(out, "Run `mug update --all` to include reference-only and unchecked items.")
	}
	fmt.Fprintln(out, "No changes were made.")
}
