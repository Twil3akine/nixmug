package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
)

type pathRow struct {
	dir, status, source, version string
}

type commandGroup struct {
	commands []string
	rows     []pathRow
	mismatch bool
}

func printPackageDetails(paths userPaths, state lockState, names []string) {
	for i, name := range names {
		if i > 0 {
			fmt.Println()
		}
		record := state.Packages[name]
		fmt.Printf("%s  %s\n", name, record.listVersion())
		if record.VersionSpec != "" {
			fmt.Printf("  Package  %s%s  (Nix attribute %s)\n", packageRecordPackageName(name, record), record.VersionSpec, record.Attribute)
		}
		if record.Source != "" {
			fmt.Printf("  Source   %s\n", record.Source)
		} else {
			fmt.Printf("  nixpkgs  %s @ %s\n", packageNixpkgsRef(record), record.Revision)
		}
		for v, i := record.Previous, 1; v != nil; v, i = v.Previous, i+1 {
			fmt.Printf("  Generation %d  %s  ·  %s rollback %s --generation %d\n", i, packageRecordFromVersion(record, *v).listVersion(), paths.mug(), name, i)
		}
		printManagedPackagePathStatus(paths, state, name, false)
	}
	if len(names) > 0 {
		command := "COMMAND"
		if cmds := state.Packages[names[0]].Commands; len(names) == 1 && len(cmds) > 0 {
			command = cmds[0]
		}
		fmt.Printf("\nFull paths  mug doctor %s -v\n", command)
	}
}

// Group by the full ordered set of displayed candidates, not just the first
// match. Helpers from the same package can be shadowed independently.
func printManagedPackagePathStatus(paths userPaths, state lockState, name string, mismatchesOnly bool) {
	var groups []commandGroup
	for _, command := range state.Packages[name].Commands {
		candidates := pathCandidates(command)
		mismatch := !managedCommandSelected(paths, state, name, command, candidates)
		if mismatchesOnly && !mismatch {
			continue
		}
		var rows []pathRow
		for _, candidate := range candidates {
			meta := inspectPathCandidate(paths, state, candidate)
			source := meta.Owner
			if candidate.sameAs < 0 && meta.Package != "" && meta.Package != name {
				source += " (" + meta.Package + ")"
			}
			version := meta.Version
			if candidate.sameAs >= 0 && version == "" {
				version = rows[candidate.sameAs].version
			}
			if version == "" {
				version = "unknown"
			}
			dir := filepath.Dir(candidate.path)
			if paths.Home != "" && strings.HasPrefix(dir, paths.Home+"/") {
				dir = "~" + strings.TrimPrefix(dir, paths.Home)
			}
			rows = append(rows, pathRow{dir, candidateStatus(candidate), source, version})
		}
		index := slices.IndexFunc(groups, func(g commandGroup) bool {
			return g.mismatch == mismatch && slices.Equal(g.rows, rows)
		})
		if index < 0 {
			index = len(groups)
			groups = append(groups, commandGroup{rows: rows, mismatch: mismatch})
		}
		groups[index].commands = append(groups[index].commands, command)
	}
	for _, group := range groups {
		fmt.Println()
		printCommandNames(group.commands)
		if len(group.rows) == 0 {
			fmt.Println("  No candidates on PATH")
		} else {
			table := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(table, "  #\tSTATUS\tVERSION\tSOURCE\tDIRECTORY")
			for i, row := range group.rows {
				fmt.Fprintf(table, "  %d\t%s\t%s\t%s\t%s\n", i+1, row.status, row.version, row.source, row.dir)
			}
			table.Flush()
		}
		if group.mismatch {
			fmt.Printf("  ! PATH mismatch for %s  →  mug doctor %s\n", name, group.commands[0])
		}
	}
}

func candidateStatus(c pathCandidate) string {
	switch {
	case c.selected:
		return "Active"
	case c.state == pathCandidateNonExecutable:
		return "Not executable"
	case c.state == pathCandidateUnknown:
		return "Unknown"
	case c.sameAs >= 0:
		return fmt.Sprintf("Same as %d", c.sameAs+1)
	default:
		return "Other"
	}
}

func printCommandNames(commands []string) {
	const prefix = "  Commands  "
	line := prefix
	for i, command := range commands {
		if i > 0 {
			if len(line)+2+len(command) > 78 {
				fmt.Println(line + ",")
				line = strings.Repeat(" ", len(prefix))
			} else {
				line += ", "
			}
		}
		line += command
	}
	fmt.Println(line)
}
