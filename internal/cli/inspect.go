package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
)

func listPackages(args []string) int { return listManaged(args, false) }

func listManaged(args []string, appsOnly bool) int {
	verbose := len(args) > 0 && (args[0] == "--verbose" || args[0] == "-v")
	if verbose {
		args = args[1:]
	}
	for _, name := range args {
		if !validAppFilter(name) {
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
	var names []string
	showApps := len(args) == 0
	if len(args) == 0 && !appsOnly {
		names = sortedNames(state.Packages)
	}
	for _, filter := range args {
		var matches []string
		if !appsOnly {
			matches = packageMatches(state, filter, true)
		}
		names = append(names, matches...)
		if len(matchingApps(apps, filter)) > 0 {
			showApps = true
		} else if len(matches) == 0 {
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
	if showApps {
		listApplications(apps, args, verbose)
	}
	if appsOnly && len(args) == 0 {
		if verbose {
			return macapp.Run([]string{"list"})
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
		if len(names) == 0 && len(apps) == 0 && appErr == nil {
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

	candidates := pathCandidates(command)
	if len(candidates) == 0 {
		fmt.Println("PATH candidates: none")
		fmt.Printf("Next step: printf '%%s\\n' \"$PATH\"\n")
		if recorded {
			fmt.Printf("Mismatch: no PATH candidate corresponds to NixMug record %s\n", recordedPackage)
			fmt.Printf("Next step: printf '%%s\\n' \"$PATH\" to check the order, and adjust your shell PATH if needed\n")
		}
		return 0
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
	return 0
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
