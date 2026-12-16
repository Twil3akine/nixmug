package cli

import (
	"fmt"
	"os"
	"path/filepath"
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
		if !validCommand(name) {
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
		macapp.Audit()
	}
	return exitCode(missing)
}

func printPackageDetails(paths userPaths, state lockState, names []string) {
	for _, name := range names {
		record := state.Packages[name]
		fmt.Printf("%s\tNixMug record revision: %s\t%s", name, record.Revision, strings.Join(record.Commands, ","))
		if record.VersionSpec != "" {
			fmt.Printf("\tpackage: %s\trequested: %s\tversion: %s\tNix attribute: %s", packageRecordPackageName(name, record), record.VersionSpec, record.ResolvedVersion, record.Attribute)
		}
		fmt.Println()
		printManagedPackagePathStatus(paths, state, name)
	}
}

func printManagedPackagePathStatus(paths userPaths, state lockState, packageName string) {
	record, exists := state.Packages[packageName]
	if !exists {
		return
	}
	for _, command := range record.Commands {
		candidates := pathCandidates(command)
		selectedMatchesRecord := false
		if len(candidates) == 0 {
			fmt.Printf("\t%s\tPATH candidates: none\n", command)
		} else {
			for i, candidate := range candidates {
				selection := "later"
				if candidate.selected {
					selection = "selected"
				}
				stateLabel := "unknown"
				switch candidate.state {
				case pathCandidateNonExecutable:
					stateLabel = "not executable"
				case pathCandidateExecutable:
					stateLabel = "executable"
				}
				metadata := inspectPathCandidate(paths, state, candidate)
				version := metadata.Version
				if version == "" {
					version = ownerUnknown
				}
				packageName := metadata.Package
				if packageName == "" {
					packageName = ownerUnknown
				}
				fmt.Printf("\t%s\tPATH candidate #%d (%s, %s): %s / source: %s / package: %s / version: %s",
					command, i+1, selection, stateLabel, candidate.path, metadata.Owner, packageName, version)
				if candidate.state == pathCandidateExecutable {
					if candidate.sameAs >= 0 {
						fmt.Printf(" / same executable: #%d", candidate.sameAs+1)
					} else {
						fmt.Printf(" / actual path: %s", candidate.resolvedPath)
					}
				}
				fmt.Println()
				if candidate.selected {
					selectedMatchesRecord = candidate.state == pathCandidateExecutable && metadata.Owner == ownerNixMug && metadata.Package == packageName
				}
			}
		}
		if !selectedMatchesRecord {
			fmt.Printf("\t%s\tMismatch: NixMug record %s (revision %s) does not match the selected executable on PATH. Check both paths\n", command, packageName, record.Revision)
			fmt.Printf("\t%s\tNext step: mug doctor %s\n", command, command)
			fmt.Printf("\t%s\tPATH order: printf '%%s\\n' \"$PATH\"\n", command)
		}
	}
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

	fmt.Printf("%s diagnostics\n", command)
	recordedPackage, recorded := findCommandOwner(state, command)
	aliasStatus := "unknown (no NixMug record for this command)"
	if recorded {
		record := state.Packages[recordedPackage]
		if record.VersionSpec != "" {
			fmt.Printf("NixMug record: %s (package %s / requested %s / version %s / Nix attribute %s / revision %s / alias: %s)\n", recordedPackage, packageRecordPackageName(recordedPackage, record), record.VersionSpec, record.ResolvedVersion, record.Attribute, record.Revision, record.Alias)
		} else {
			fmt.Printf("NixMug record: %s (revision %s / alias: unknown)\n", recordedPackage, record.Revision)
		}
		aliasStatus = "unknown (no alias information in the record)"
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

	selectedOwner := ownerUnknown
	selectedPackage := ""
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
		if packageName == "" {
			packageName = ownerUnknown
		}
		fmt.Printf("  Source: %s / package: %s / alias: %s / version: %s\n", metadata.Owner, packageName, aliasStatus, version)
		fmt.Printf("  Evidence: %s\n", metadata.Evidence)
		fmt.Printf("  Next step: %s\n", candidateCheckCommand(metadata, candidate))
		if candidate.selected {
			selectedOwner = metadata.Owner
			selectedPackage = metadata.Package
		}
	}

	if distinctExecutables > 1 {
		fmt.Println("Conflict: multiple distinct executables are available on PATH")
	}
	if recorded && (selectedOwner != ownerNixMug || selectedPackage != recordedPackage) {
		fmt.Printf("Mismatch: NixMug record %s does not match the selected PATH candidate\n", recordedPackage)
		fmt.Printf("Next step: printf '%%s\\n' \"$PATH\" to check the order, and adjust your shell PATH if needed\n")
	}
	return 0
}

func candidateCheckCommand(metadata candidateMetadata, candidate pathCandidate) string {
	switch metadata.Owner {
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
