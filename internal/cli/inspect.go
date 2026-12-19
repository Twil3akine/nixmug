package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
)

func listPackages(args []string) int { return listManaged(args, false) }

func listManaged(args []string, appsOnly bool) int {
	verbose := console.Verbose
	for _, name := range args {
		if !validAppFilter(name) {
			if appsOnly {
				return console.UsageError("use mug app list [--verbose] [NAME...]")
			}
			return console.UsageError("use list [--verbose] [NAME...] or list --all [--json] [NAME...]")
		}
	}
	paths, err := pathsForUser()
	if err != nil {
		console.Error("Cannot locate the NixMug state directory", err)
		return 1
	}
	state, err := loadState(paths)
	if err != nil {
		console.Error("Could not read NixMug state", err)
		return 1
	}
	paths.config, err = readConfig(paths)
	if err != nil {
		console.Error("Cannot read configuration", err)
		return 1
	}
	cfg := paths.config
	apps, appErr := managedApps(paths)
	missing := false
	if appErr != nil {
		console.Error("Cannot list app records", appErr)
		missing = true
	}
	var installers []inventoryItem
	if !appsOnly {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		installers = matchingInstallers(ctx, &macapp.ExtensionSnapshot{}, paths, args)
	}
	var names []string
	selectedApps := make(map[managedApp]bool)
	if len(args) == 0 && !appsOnly {
		names = sortedNames(state.Packages)
	}
	for _, filter := range args {
		var matches []string
		if !appsOnly {
			matches = packageMatches(state, inspectionTarget(state, filter), true)
		}
		names = append(names, matches...)
		if found := matchingApps(apps, filter); len(found) > 0 {
			for _, app := range found {
				selectedApps[app] = true
			}
		} else if len(matches) == 0 && !slices.ContainsFunc(installers, func(it inventoryItem) bool { return it.matchesName(filter) }) {
			fmt.Fprintf(os.Stderr, "No managed package, command or app named %s\n", filter)
			missing = true
		}
	}
	names = uniqueSorted(names)
	if len(names) > 0 {
		if verbose {
			printPackageDetails(paths, state, names)
		} else {
			printPackageSummary(os.Stdout, paths, state, names)
		}
	}
	if appsOnly && verbose && len(args) == 0 && appErr == nil {
		fmt.Printf("Managed apps (%d)\n", len(apps))
	}
	if len(args) == 0 || len(selectedApps) > 0 {
		listApplications(paths, apps, selectedApps, verbose)
	}
	for _, it := range installers {
		printInstallerDetails(it)
	}
	if appsOnly && len(args) == 0 {
		if verbose {
			return exitCode(macapp.Run([]string{"list"}) != 0 || missing)
		}
		if len(apps) == 0 && appErr == nil {
			fmt.Println("No managed Mac apps.")
		}
		if code := macapp.PrintCatalog(); code != 0 {
			return code
		}
		fmt.Println("Details and checks: mug app list -v")
	}
	if len(args) == 0 && !appsOnly {
		if len(names) == 0 && len(apps) == 0 && appErr == nil && (cfg == nil || len(cfg.installers)+len(cfg.providers) == 0) {
			fmt.Println("No packages are installed")
		}
		if verbose {
			macapp.Audit()
		} else if len(apps) > 0 {
			fmt.Println("Check running apps and archives: mug app list -v")
		}
		if cfg != nil && len(cfg.installers) > 0 {
			fmt.Printf("\nRecovery packages: %d  ·  Details: mug pkg list\n", len(cfg.installers))
		}
		if cfg != nil && len(cfg.providers) > 0 {
			counts := make(map[string]int)
			for _, target := range cfg.providers {
				counts[target.kind]++
			}
			var labels []string
			for _, kind := range sortedKeys(counts) {
				labels = append(labels, fmt.Sprintf("%s %d", kind, counts[kind]))
			}
			fmt.Printf("\nProviders: %s  ·  mug upgrade --external --dry-run\n", strings.Join(labels, ", "))
		}
	}
	return exitCode(missing)
}

func doctorCommand(command string) int {
	paths, err := pathsForUser()
	if err != nil {
		console.Error("Cannot locate the NixMug state directory", err)
		return 1
	}
	state, err := loadState(paths)
	if err != nil {
		console.Error("Could not read NixMug state", err)
		return 1
	}

	paths.config, err = readConfig(paths)
	failed := err != nil
	if err != nil {
		console.Error("Cannot read configuration", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var extensions macapp.ExtensionSnapshot
	installers := matchingInstallers(ctx, &extensions, paths, []string{command})
	allApps, err := managedApps(paths)
	if err != nil {
		console.Error("Cannot inspect app records", err)
		failed = true
	}
	apps := matchingApps(allApps, command)
	target := inspectionTarget(state, command)
	onlyCLI := len(apps)+len(installers) == 0
	if onlyCLI && !validTarget(target) {
		if failed {
			return 1
		}
		if strings.Contains(command, " ") {
			fmt.Printf("No managed app named %s. Check mug list --all for other installations.\n", terminalText(command))
			return 0
		}
		return console.UsageError("doctor requires one valid command name or managed app")
	}
	if onlyCLI || validTarget(target) && (len(packageMatches(state, target, false)) > 0 || len(pathCandidates(target)) > 0) {
		if code := doctorCLI(paths, state, target); code != 0 {
			failed = true
		}
	}
	for _, app := range apps {
		if !printAppCheck(ctx, &extensions, paths, app, allApps) {
			failed = true
		}
	}
	for _, it := range installers {
		if !printInstallerDetails(it) {
			failed = true
		}
	}
	if ctx.Err() != nil {
		console.Error("Inspection incomplete", ctx.Err())
		failed = true
	}
	return exitCode(failed)
}

// Product titles often capitalize a CLI name. Keep exact command names
// first and never use this fallback to select a target for a change.
func inspectionTarget(state lockState, name string) string {
	lower := strings.ToLower(name)
	if lower == name || len(packageMatches(state, name, true)) != 0 {
		return name
	}
	if len(packageMatches(state, lower, true)) != 0 {
		return lower
	}
	// On a case-insensitive volume, Lstat alone cannot tell whether the
	// link is named "Demo" or "demo". Keep the first executable's spelling.
	if validCommand(name) {
		for _, c := range pathCandidates(name) {
			if !c.selected {
				continue
			}
			entries, _ := os.ReadDir(filepath.Dir(c.path))
			for _, entry := range entries {
				if entry.Name() == name || entry.Name() == lower {
					return entry.Name()
				}
			}
			return name
		}
		if len(pathCandidates(lower)) != 0 {
			return lower
		}
	}
	return name
}

func doctorCLI(paths userPaths, state lockState, command string) int {
	if matches := packageMatches(state, command, false); len(matches) > 0 {
		if len(matches) > 1 {
			console.Error("Select a package", fmt.Errorf("%s matches %s", command, strings.Join(matches, ", ")))
			return 1
		}
		r := state.Packages[matches[0]]
		if len(r.Commands) == 0 {
			return console.UsageError(command + " publishes no commands")
		}
		if !slices.Contains(r.Commands, command) {
			commands := r.Commands
			if slices.Contains(commands, r.MainProgram) {
				commands = []string{r.MainProgram}
			}
			code := 0
			for _, cmd := range commands {
				if doctorExecutable(paths, state, cmd) != 0 {
					code = 1
				}
			}
			return code
		}
	}
	return doctorExecutable(paths, state, command)
}

func doctorExecutable(paths userPaths, state lockState, command string) int {
	recordedPackage, recorded := findCommandOwner(state, command)
	record := state.Packages[recordedPackage]
	candidates := pathCandidates(command)
	if console.Verbose {
		printDoctorDetails(paths, state, command, candidates)
	}
	selected := slices.IndexFunc(candidates, func(c pathCandidate) bool { return c.selected })
	if selected < 0 {
		switch {
		case recorded:
			if inPath, _ := pathStatus(paths, command); !inPath {
				fmt.Printf("%s is installed. Add %s to PATH in this terminal.\n", command, paths.BinDir)
			} else {
				fmt.Printf("%s is missing. Preview a repair with mug sync --dry-run.\n", command)
			}
		case len(candidates) > 0:
			fmt.Printf("%s exists but cannot run. Check its permissions.%s\n", command, console.DetailHint())
		default:
			fmt.Printf("%s was not found. Use mug add PACKAGE to install the tool that provides it.\n", command)
			fmt.Println("Example: mug add ripgrep installs rg.")
		}
		return 0
	}
	if console.Verbose {
		return 0
	}
	managed := recorded && managedCommandSelected(paths, state, recordedPackage, command, candidates)
	if managed {
		fmt.Printf("✓ %s  %s  ·  NixMug", command, record.listVersion())
		if recordedPackage != command {
			fmt.Printf(" (%s)", recordedPackage)
		}
	} else {
		meta := inspectPathCandidate(paths, state, candidates[selected])
		source := meta.Owner
		if source == ownerUnknown {
			source = "outside NixMug"
		}
		fmt.Printf("%s  ·  %s", strings.TrimSpace(command+"  "+meta.Version), source)
	}
	count := 0
	for _, c := range candidates {
		if c.state == pathCandidateExecutable && c.sameAs < 0 {
			count++
		}
	}
	if recorded && !managed {
		fmt.Printf("\n  This terminal selects a different copy. Check mug doctor %s -v.", command)
	} else if count > 1 {
		fmt.Printf("\n  %d copies found. Check mug doctor %s -v.", count, command)
	}
	fmt.Println()
	return 0
}

func printDoctorDetails(paths userPaths, state lockState, command string, candidates []pathCandidate) {
	fmt.Printf("%s diagnostics\n", command)
	recordedPackage, recorded := findCommandOwner(state, command)
	record := state.Packages[recordedPackage]
	alias := record.Alias
	if alias == "" {
		alias = "none"
	}
	if recorded {
		if record.Source != "" {
			fmt.Printf("NixMug record: %s (source %s)\n", recordedPackage, record.Source)
		} else if record.VersionSpec != "" {
			fmt.Printf("NixMug record: %s (package %s / requested %s / version %s / Nix attribute %s / revision %s / alias: %s)\n", recordedPackage, packageRecordPackageName(recordedPackage, record), record.VersionSpec, record.ResolvedVersion, record.Attribute, record.Revision, alias)
		} else {
			fmt.Printf("NixMug record: %s (revision %s / alias: none)\n", recordedPackage, record.Revision)
		}
	} else if name, _ := localCommandOwner(paths, command); name != "" {
		fmt.Printf("NixMug record: %s (app command)\n", name)
	} else {
		fmt.Println("NixMug record: none (command is not registered)")
	}

	if len(candidates) == 0 {
		fmt.Println("PATH candidates: none")
		if recorded {
			fmt.Printf("Mismatch: no PATH candidate corresponds to NixMug record %s\n", recordedPackage)
		}
		return
	}

	distinctExecutables := 0
	for i, candidate := range candidates {
		selected := "later on PATH"
		if candidate.selected {
			selected = "selected"
		}
		fmt.Printf("PATH candidate #%d (%s): %s\n", i+1, selected, candidate.path)
		switch candidate.state {
		case pathCandidateUnknown:
			fmt.Println("  executable status and actual path: unknown")
		case pathCandidateNonExecutable:
			fmt.Printf("  executable: not executable / actual path: %s\n", candidate.resolvedPath)
		case pathCandidateExecutable:
			if candidate.sameAs >= 0 {
				fmt.Printf("  actual path: same executable (#%d)\n", candidate.sameAs+1)
			} else {
				distinctExecutables++
				fmt.Printf("  actual path: %s\n", candidate.resolvedPath)
			}
		}

		metadata := inspectPathCandidate(paths, state, candidate)
		version := metadata.Version
		if version == "" {
			version = ownerUnknown
		}
		packageName := metadata.Package
		aliasStatus := "unknown"
		if recorded && metadata.Owner == ownerNixMug && packageName == recordedPackage {
			packageName = packageRecordPackageName(recordedPackage, record)
			aliasStatus = alias
		}
		if packageName == "" {
			packageName = ownerUnknown
		}
		fmt.Printf("  Source: %s / package: %s / alias: %s / version: %s\n", metadata.Owner, packageName, aliasStatus, version)
		fmt.Printf("  Evidence: %s\n", metadata.Evidence)
		fmt.Printf("  Next step: %s\n", candidateCheckCommand(metadata, candidate))
	}

	if distinctExecutables > 1 {
		fmt.Println("Conflict: multiple distinct executables are available on PATH")
	}
	if recorded && !managedCommandSelected(paths, state, recordedPackage, command, candidates) {
		fmt.Printf("Mismatch: NixMug record %s does not match the selected PATH candidate\n", recordedPackage)
		fmt.Printf("Next step: printf '%%s\\n' \"$PATH\" to check the order, and adjust your shell PATH if needed\n")
	}
}

func candidateCheckCommand(metadata candidateMetadata, candidate pathCandidate) string {
	switch metadata.Owner {
	case ownerMugApp:
		return "mug list --all " + console.ShellQuote(metadata.Package)
	case ownerNixMug:
		return "mug list"
	case ownerNixProfile:
		return "nix profile list"
	case ownerHomeManager:
		return "home-manager generations"
	case ownerHomebrew:
		if metadata.Package != "" {
			return "brew list --versions " + console.ShellQuote(metadata.Package)
		}
	case ownerNPM:
		if metadata.Package != "" {
			return "npm ls -g --depth=0 " + console.ShellQuote(metadata.Package)
		}
	}
	path := candidate.path
	if !filepath.IsAbs(path) && !strings.HasPrefix(path, "./") {
		path = filepath.Join(".", path)
	}
	return "ls -l " + console.ShellQuote(path)
}
