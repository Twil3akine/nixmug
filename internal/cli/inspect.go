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

func listPackages(args []string) int {
	verbose := len(args) > 0 && (args[0] == "--verbose" || args[0] == "-v")
	if verbose {
		args = args[1:]
	}
	for _, name := range args {
		if !validTarget(name) {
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
	if len(args) == 0 && len(state.Packages) == 0 {
		fmt.Println("No packages are installed")
	}
	names, missing := listPackageNames(state, args)
	if verbose {
		printPackageDetails(paths, state, names)
	} else if len(names) > 0 {
		printPackageSummary(os.Stdout, paths, state, names)
	}
	if len(args) == 0 {
		if verbose {
			macapp.Audit()
		} else {
			macapp.AuditSummary()
		}
		cfg, err := readConfig(paths)
		if err != nil {
			console.Error("Cannot list configured providers", err)
			return 1
		}
		if cfg != nil && len(cfg.installers) > 0 {
			fmt.Printf("\nRecovery packages: %d  ·  Details: mug pkg list\n", len(cfg.installers))
		}
		if cfg != nil && len(cfg.storeApps) > 0 {
			fmt.Printf("App Store: %d  ·  Details: mug store list\n", len(cfg.storeApps))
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
