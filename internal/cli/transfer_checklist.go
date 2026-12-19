package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nixmug/internal/console"
)

func (m *transferMedia) collectServices(paths userPaths, state lockState, services map[string]string, include bool) {
	for _, label := range sortedKeys(services) {
		job, err := inspectService(paths.Home, label)
		if err != nil || job.digest != services[label] {
			m.Tasks = append(m.Tasks, label+" · Missing, changed or unverified login item. Check mug service list on this Mac.")
			continue
		}
		if hint := job.retryHint(paths.Home); hint != "" {
			m.Tasks = append(m.Tasks, label+" · "+hint+" Resolve the failed launch before transferring this item.")
			continue
		}
		if paths.config != nil && paths.config.serviceInputs[label].Digest != "" {
			c := paths.config.serviceInputs[label]
			if !include {
				m.Tasks = append(m.Tasks, label+" · Login item excluded. Review mug export --include-services --dry-run.")
				continue
			}
			s, err := c.resolve(paths, state, job)
			if err != nil {
				m.Tasks = append(m.Tasks, label+" · "+err.Error())
			} else {
				m.Services = append(m.Services, s)
			}
			continue
		}
		service, err := portableService(paths, state, job)
		switch {
		case err == nil && include:
			m.Services = append(m.Services, service)
		case err == nil:
			m.Tasks = append(m.Tasks, label+" · Login settings excluded. Export with --include-services to carry this one.")
		case job.portableCommand != "":
			m.Tasks = append(m.Tasks, label+" · "+err.Error()+". Review the command and run mug service list.")
		default:
			m.Tasks = append(m.Tasks, label+" · "+servicePreparation(paths.Home, job))
		}
	}
}

// A launch definition can suggest dependencies but cannot prove that a
// project is complete. Never emit the arguments, environment or local paths.
func servicePreparation(home string, job userService) string {
	var missing []string
	for _, dep := range []struct{ path, kind string }{
		{job.directory, "working directory"}, {job.script, "script"}, {job.profile, "configuration file"},
	} {
		if dep.path == "" {
			continue
		}
		path := dep.path
		if !filepath.IsAbs(path) && filepath.IsAbs(job.directory) {
			path = filepath.Join(job.directory, path)
		}
		if !strings.HasPrefix(filepath.Clean(path), home+"/") {
			continue
		}
		st, err := os.Stat(path)
		if err != nil || (dep.kind == "working directory" && !st.IsDir()) || (dep.kind != "working directory" && !st.Mode().IsRegular()) {
			missing = append(missing, dep.kind)
		}
	}
	if len(missing) != 0 {
		return "Missing or unreadable " + strings.Join(missing, ", ") + ". Repair before moving. Other dependencies unverified."
	}
	switch {
	case job.profile != "":
		if job.directory != "" && job.label != "" {
			return "Set up the project, private profile and credentials separately. Review mug service import " + job.label + " --project-job."
		}
		return "Set up the program and configuration file separately. Check credentials before connecting. Dependencies unverified."
	case job.directory != "":
		if job.label != "" {
			return "Restore the project and runtime separately. Check eligibility with mug service import " + job.label + " --project-job."
		}
		return "Restore the project and runtime separately. Dependencies unverified."
	case job.script != "":
		if job.label != "" && job.program == systemPython {
			return "Review mug service import " + job.label + " --script. Check for extra hooks and required tools."
		}
		return "Copy the script and required files separately. Dependencies unverified."
	case strings.Contains(job.program, ".app/Contents/") || strings.HasPrefix(job.program, filepath.Join(home, "Library", "Application Support")+"/"):
		return "Possible app helper. Check for re-registration after restoring its app."
	default:
		return "Dependencies unverified. Review the original login settings and recreate them separately."
	}
}

func (m transferMedia) checklist(out io.Writer, cfg *userConfig) {
	if len(m.Tools) > 0 {
		fmt.Fprintln(out, "Reinstall from registries · Check sources, then run mug sync --external --dry-run.")
		providers := map[string][]string{}
		for _, tool := range m.Tools {
			providers[tool.Provider] = append(providers[tool.Provider], tool.Name+"@"+tool.Version)
		}
		for _, name := range sortedKeys(providers) {
			fmt.Fprintf(out, "  %s  %s\n", name, strings.Join(providers[name], ", "))
		}
	}
	if len(m.Services) > 0 {
		fmt.Fprintln(out, "Review login settings on the new Mac · Nothing starts automatically during restore.")
		for _, s := range m.Services {
			fmt.Fprintln(out, "  mug service restore "+s.Label)
			if s.Project != nil {
				s.Project.describe(out, s.Command)
			}
			if s.Script != nil {
				s.Script.describe(out)
				if s.Command != "" {
					fmt.Fprintln(out, "  Required command:", s.Command)
				}
			}
		}
	}
	if len(m.Tasks) > 0 {
		fmt.Fprintf(out, "Follow-up checklist (%d)\n", len(m.Tasks))
		for _, task := range m.Tasks {
			fmt.Fprintln(out, "  "+terminalText(task))
		}
		if cfg != nil && len(cfg.storeApps) > 0 {
			var names []string
			for _, name := range cfg.storeApps {
				names = append(names, terminalText(name))
			}
			slices.Sort(names)
			fmt.Fprintln(out, "App Store apps  "+strings.Join(names, ", "))
		}
	}
	fmt.Fprintln(out, "Not included · Back up Nix settings, projects and app data separately. Set up credentials on the new Mac.")
}

func (m transferMedia) mediaChoices(out io.Writer) {
	var apps, installers, extras []string
	for _, a := range m.Archives {
		if filepath.Ext(a.File) == ".pkg" {
			installers = append(installers, a.label)
		} else if !slices.Contains(m.ArchiveOnly, strings.TrimSuffix(a.File, filepath.Ext(a.File))) {
			apps = append(apps, a.label)
		}
	}
	for _, g := range m.Copies {
		for _, item := range g.Items {
			if item.Kind != "bundle" {
				if !slices.Contains(extras, g.Name) {
					extras = append(extras, g.Name)
				}
			} else if !slices.Contains(m.ArchiveOnly, g.Name) {
				apps = append(apps, terminalText(strings.TrimSuffix(filepath.Base(item.Path), ".app")))
			}
		}
	}
	if len(apps) > 0 {
		slices.Sort(apps)
		fmt.Fprintf(out, "Choose apps (%d) · Preview on the new Mac with mug sync --restore-apps --dry-run.\n  %s\n", len(apps), strings.Join(apps, ", "))
	}
	if len(m.ArchiveOnly) > 0 {
		fmt.Fprintf(out, "Archive only  %s. Skipped during bulk restore. Preview one with mug sync --restore-apps NAME --dry-run.\n", strings.Join(m.ArchiveOnly, ", "))
	}
	if len(installers) > 0 {
		fmt.Fprintln(out, "PKG installers · Review with mug pkg install before installing.\n  "+strings.Join(installers, ", "))
	}
	if len(extras) > 0 {
		fmt.Fprintln(out, "Files and links · Review NEXT-STEPS.txt before copying.\n  "+strings.Join(extras, ", "))
	}
}

func printTransferCLI(count, outputs int, pinned []string, compact bool) {
	if compact {
		fmt.Printf("CLI requests only  %d packages. Exact builds must be available separately.\n", count)
	} else {
		fmt.Printf("CLI tools  %d packages · Preview on the new Mac with mug sync --from DIRECTORY --verify SHA256 --dry-run.\n", count)
	}
	if console.Verbose {
		fmt.Printf("  %d unique outputs\n", outputs)
	}
	if len(pinned) > 0 {
		fmt.Printf("Pinned builds · Local sources stay on this Mac. Reconnect before updating: %s\n", strings.Join(pinned, ", "))
	}
}
