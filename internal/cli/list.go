package cli

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
)

func listPackageNames(state lockState, filters []string) ([]string, bool) {
	if len(filters) == 0 {
		return sortedNames(state.Packages), false
	}
	var names []string
	missing := false
	for _, filter := range filters {
		found := false
		for name, record := range state.Packages {
			if record.PackageName == filter {
				names = append(names, name)
				found = true
			}
		}
		if _, ok := state.Packages[filter]; ok {
			names = append(names, filter)
		} else if owner, ok := findCommandOwner(state, filter); ok {
			names = append(names, owner)
		} else if !found {
			fmt.Fprintf(os.Stderr, "No managed package or command named %s\n", filter)
			missing = true
		}
	}
	return uniqueSorted(names), missing
}

func printPackageSummary(out io.Writer, paths userPaths, state lockState, names []string) {
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "PACKAGE\tVERSION\tCOMMANDS")
	total := 0
	for _, name := range names {
		record := state.Packages[name]
		version := record.listVersion()
		pkg := packageRecordPackageName(name, record) + record.VersionSpec
		fmt.Fprintf(table, "%s\t%s\t%s", pkg, version, commandSummary(name, record))
		total += len(record.Commands)

		var issues []string
		for _, command := range record.Commands {
			if !managedCommandSelected(paths, state, name, command, pathCandidates(command)) {
				issues = append(issues, command)
			}
		}
		if len(issues) > 0 {
			fmt.Fprintf(table, "\t! PATH mismatch  →  mug doctor %s", issues[0])
			if len(issues) > 1 {
				fmt.Fprintf(table, " (+%d more)", len(issues)-1)
			}
		}
		fmt.Fprintln(table)
	}
	table.Flush()
	fmt.Fprintf(out, "\nPackages: %d  Commands: %d  ·  Details: mug list -v [NAME]\n", len(names), total)
}

func (record packageRecord) listVersion() string {
	version := record.displayVersion()
	if version == "" {
		return ownerUnknown
	}
	return version
}

func commandSummary(name string, record packageRecord) string {
	commands := record.Commands
	if len(commands) <= 3 {
		if text := strings.Join(commands, ", "); len(commands) == 1 || len(text) <= 24 {
			return text
		}
	}
	for _, preferred := range []string{record.MainProgram, name} {
		if slices.Contains(commands, preferred) {
			return fmt.Sprintf("%s +%d", preferred, len(commands)-1)
		}
	}
	return fmt.Sprintf("%d commands", len(commands))
}

// A second link to the same executable is common after a migration.
// Only flag the command when the managed file is missing or another file wins.
func managedCommandSelected(paths userPaths, state lockState, name, command string, candidates []pathCandidate) bool {
	selected := -1
	for i, candidate := range candidates {
		if candidate.selected {
			selected = i
		} else if selected < 0 || candidate.sameAs != selected {
			continue
		}
		if meta, ok := nixMugMetadata(paths, state, command, candidate); ok && meta.Package == name {
			return true
		}
	}
	return false
}
