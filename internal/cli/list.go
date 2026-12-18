package cli

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
)

// An exact registered name selects that package. Listing can also show aliases.
func packageMatches(state lockState, target string, list bool) []string {
	if _, exact := state.Packages[target]; exact && !list {
		return []string{target}
	}
	var owners, aliases []string
	for name, r := range state.Packages {
		if name == target || slices.Contains(r.Commands, target) || r.VersionSpec != "" && packageRecordPackageName(name, r)+r.VersionSpec == target {
			owners = append(owners, name)
		} else if r.PackageName == target {
			aliases = append(aliases, name)
		}
	}
	if list || len(owners) == 0 {
		owners = append(owners, aliases...)
	}
	slices.Sort(owners)
	return owners
}

func resolvePackages(state lockState, targets []string) ([]string, error) {
	var names []string
	for _, target := range targets {
		matches := packageMatches(state, target, false)
		switch len(matches) {
		case 0:
			return nil, fmt.Errorf("Package is not installed: %s", target)
		case 1:
			if !slices.Contains(names, matches[0]) {
				names = append(names, matches[0])
			}
		default:
			return nil, fmt.Errorf("%s matches several packages. Specify one of %s", target, strings.Join(matches, ", "))
		}
	}
	return names, nil
}

func validTarget(name string) bool {
	if validCommand(name) {
		return true
	}
	_, err := parsePackageVersionCondition(name)
	return err == nil
}

func listPackageNames(state lockState, filters []string) ([]string, bool) {
	if len(filters) == 0 {
		return sortedNames(state.Packages), false
	}
	var names []string
	missing := false
	for _, filter := range filters {
		matches := packageMatches(state, filter, true)
		if len(matches) == 0 {
			fmt.Fprintf(os.Stderr, "No managed package or command named %s\n", filter)
			missing = true
		}
		names = append(names, matches...)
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

		issues := unselectedCommands(paths, state, name)
		if len(issues) > 0 {
			fmt.Fprintf(table, "\t! PATH mismatch  →  mug doctor %s", issues[0])
			if len(issues) > 1 {
				fmt.Fprintf(table, " (+%d more)", len(issues)-1)
			}
		}
		fmt.Fprintln(table)
	}
	table.Flush()
	fmt.Fprintf(out, "\nPackages: %d  Commands: %d  ·  User  ·  Details: mug list -v [NAME]\n", len(names), total)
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

func unselectedCommands(paths userPaths, state lockState, name string) []string {
	var issues []string
	for _, cmd := range state.Packages[name].Commands {
		if !managedCommandSelected(paths, state, name, cmd, pathCandidates(cmd)) {
			issues = append(issues, cmd)
		}
	}
	return issues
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
