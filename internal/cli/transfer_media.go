package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"nixmug/internal/backup"
	"nixmug/internal/userdir"
)

const recoveryFolder = "NixMug Recovery"

type transferArchive struct {
	File   string `json:"file"`
	Hash   string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
	HasURL bool   `json:"has_url"`
	source string
	label  string
}

type transferMedia struct {
	Archives    []transferArchive   `json:"archives,omitempty"`
	ArchiveOnly []string            `json:"archive_only,omitempty"`
	Copies      []backup.Generation `json:"copies,omitempty"`
	Tasks       []string            `json:"manual,omitempty"`
	Tools       []transferTool      `json:"tools,omitempty"`
	Services    []transferService   `json:"services,omitempty"`
	RefreshApps bool                `json:"refresh_apps_on_upgrade,omitempty"`
	localBytes  int64
	staged      map[string]string // verified source directory by archive filename or group name
}

func (m *transferMedia) addArchive(name, label, path, hash string, hasURL bool) error {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || !storePathPattern.MatchString(path) || !backup.ValidID(hash) {
		return fmt.Errorf("missing or invalid recovery archive for %s", name)
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".dmg" && ext != ".zip" && ext != ".pkg" {
		return errors.New("unsupported recovery archive type")
	}
	for _, a := range m.Archives {
		if a.Hash == hash {
			return nil
		}
	}
	if label == "" {
		label = name
	}
	m.Archives = append(m.Archives, transferArchive{File: name + ext, Hash: hash, Bytes: st.Size(), HasURL: hasURL, source: path, label: terminalText(strings.TrimSuffix(label, ".app"))})
	return nil
}

func (m *transferMedia) collect(paths userPaths, cfg *userConfig, state lockState, includeServices bool) error {
	paths.config = cfg
	apps, err := appChanges(paths)
	if err != nil {
		return err
	}
	var updates []string
	review := false
	for _, name := range sortedKeys(apps) {
		ch := apps[name]
		if r := ch.record; r != nil {
			if err := m.addArchive(name, r.BundleName, r.StorePath, r.DMGSHA256, strings.HasPrefix(r.SourceURL, "https://")); err != nil {
				return err
			}
		}
		if ch.archived {
			m.ArchiveOnly = append(m.ArchiveOnly, name)
			continue
		}
		live, status := ch.installed(context.Background())
		switch status {
		case appSameVersion:
			continue
		case appDifferentBuild, appDifferentVersion:
			fmt.Printf("  Review  %s · %s (saved → installed)\n", ch.displayName(), ch.versionChange(live.Version, live.Build))
			updates = append(updates, ch.path)
		default:
			fmt.Printf("  Review  %s · %s. Saved copy remains a restore candidate (%s).\n", ch.displayName(), status, name)
			if status == appMissing {
				fmt.Printf("          Review before exporting: mug app recovery %s\n", name)
			}
			review = true
		}
	}
	var installers []inventoryItem
	if cfg != nil {
		for _, name := range sortedKeys(cfg.installers) {
			rec := cfg.installers[name]
			path, err := rec.StorePath(paths.StateDir)
			if err != nil {
				return err
			}
			if err := m.addArchive(name, rec.App, path, rec.SHA256, rec.Source != ""); err != nil {
				return err
			}
			it := inspectInstaller(context.Background(), paths, name, rec)
			if it.Status == "changed" && rec.App == "" {
				it.Installed, _ = rec.InstalledVersion(name)
			}
			installers = append(installers, it)
		}
	}
	printExportReviews(os.Stdout, updates, installers)
	if review {
		fmt.Println("Choose apps on the new Mac with mug sync --restore-apps NAME --dry-run. Omit --dry-run only for the names you want.")
	}
	if cfg == nil {
		return m.validateRequests()
	}
	s := backupStore(paths)
	copies := cfg.savedCopies()
	for _, name := range sortedKeys(copies) {
		g, err := s.Load(name, copies[name])
		if err != nil {
			return err
		}
		// A separate launcher group is not a copy of the app.
		if cfg.archived[name] != "" && apps[name].savedPath == "" {
			continue
		}
		for _, it := range g.Items {
			n, err := s.StoredSize(it)
			if err != nil {
				return err
			}
			m.localBytes += n
		}
		m.Copies = append(m.Copies, g)
	}
	if err := m.collectStaged(paths, apps); err != nil {
		return err
	}
	for _, name := range sortedKeys(cfg.apps) {
		if apps[name].record == nil {
			m.Tasks = append(m.Tasks, "Review missing app archive: "+name)
		}
	}
	m.RefreshApps = cfg.refreshAppsOnUpgrade
	m.collectTools(paths, cfg)
	for _, label := range sortedKeys(cfg.services) {
		reason := ""
		if includeServices {
			service, err := portableService(paths, state, label, cfg.services[label])
			if err == nil {
				m.Services = append(m.Services, service)
				continue
			}
			reason = " (" + err.Error() + ")"
			fmt.Printf("  Kept out %s · %s\n", label, err)
		}
		m.Tasks = append(m.Tasks, "Review the original setup for "+label+reason+". Recreate it in its app, then run mug service import "+label)
	}
	if len(cfg.storeApps) > 0 {
		m.Tasks = append(m.Tasks, fmt.Sprintf("Check %d App Store declarations with mug store sync --all after signing in.", len(cfg.storeApps)))
	}
	return m.validateRequests()
}

func printExportReviews(out io.Writer, updates []string, installers []inventoryItem) {
	hint := ""
	if len(updates) > 0 {
		hint = appRefreshHint(updates...)
	}
	for _, it := range installers {
		if !it.Changed {
			continue
		}
		detail := it.Next
		if it.Status == "changed" && it.Version != "" && it.Installed != "" && it.Installed != it.Version {
			detail = fmt.Sprintf("%s → %s (saved → installed)", it.Version, it.Installed)
			if it.refreshCandidate {
				hint = appRefreshHint()
			} else if it.Next != "" {
				detail += ". " + it.Next
			}
		}
		fmt.Fprintf(out, "  Review  %s · %s\n", it.displayName(false), terminalText(detail))
	}
	if hint != "" {
		fmt.Fprintln(out, "Export keeps the saved versions. Preview recovery updates:", hint)
	}
}

func (m transferMedia) validateRequests() error {
	if len(m.ArchiveOnly) != 0 {
		if _, err := m.applications(""); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, t := range m.Tools {
		key := strings.ToLower(t.Name)
		if !t.valid() || seen[key] {
			return errors.New("invalid or duplicate external tool in transfer")
		}
		seen[key] = true
	}
	labels := map[string]bool{}
	for _, s := range m.Services {
		key := strings.ToLower(s.Label)
		if !s.valid() || labels[key] {
			return errors.New("invalid or duplicate service in transfer")
		}
		labels[key] = true
	}
	return nil
}

func (m transferMedia) summary() {
	var archived, localOnly int64
	var keep []string
	var known, bundles, nixApps int
	for _, a := range m.Archives {
		archived += a.Bytes
		if a.HasURL {
			known++
		} else {
			localOnly += a.Bytes
			keep = append(keep, a.label)
		}
	}
	for _, g := range m.Copies {
		for _, it := range g.Items {
			if it.Kind == "bundle" {
				bundles++
				if it.Target != "" {
					nixApps++
				}
			}
		}
	}
	fmt.Printf("Archives  %d files, %s. %d have a source URL. All are included.\n", len(m.Archives), byteSize(archived), known)
	if len(keep) > 0 {
		fmt.Printf("No URL    %s (%s). Keep these files.\n", strings.Join(keep, ", "), byteSize(localOnly))
	}
	fmt.Printf("Recovery  %d groups, %d apps (%d from Nix), about %s of local data.\n", len(m.Copies), bundles, nixApps, byteSize(m.localBytes))
	if len(m.ArchiveOnly) != 0 {
		fmt.Printf("Archive only  %s. Included in this export and skipped during bulk restore.\n", strings.Join(m.ArchiveOnly, ", "))
	}
	if len(m.Tools) > 0 {
		fmt.Printf("External  %d version requests. Reinstallation needs your providers and their registries.\n", len(m.Tools))
	}
	if len(m.Services) > 0 {
		fmt.Printf("Services  %d user agents. Each requires a separate review and restore.\n", len(m.Services))
	}
	if m.RefreshApps {
		fmt.Println("Settings  Refresh app recovery after a full upgrade.")
	}
	fmt.Printf("Manual    %d follow-up items. No apps, installers or services will run.\n", len(m.Tasks))
}

func (m transferMedia) present() bool {
	return len(m.Copies)+len(m.Archives)+len(m.Tasks)+len(m.Tools)+len(m.Services) > 0
}

func (m transferMedia) write(paths userPaths, root string) error {
	if !m.present() {
		return nil
	}
	if err := os.Mkdir(root, 0700); err != nil {
		return err
	}
	for _, a := range m.Archives {
		if !a.valid() {
			return errors.New("invalid archive metadata")
		}
		if src := m.staged[a.File]; src != "" {
			media := transferMedia{Archives: []transferArchive{a}}
			if err := media.copyFiles(src, root); err != nil {
				return stagedCopyError(a.label, err)
			}
			continue
		}
		sum, err := transferFile(a.source, filepath.Join(root, a.File))
		if err != nil {
			return err
		}
		if sum != a.Hash {
			return fmt.Errorf("archive checksum mismatch: %s", a.File)
		}
	}
	for _, g := range m.Copies {
		if src := m.staged[g.Name]; src != "" {
			media := transferMedia{Copies: []backup.Generation{g}}
			if err := media.copyFiles(src, root); err != nil {
				return stagedCopyError(g.Name, err)
			}
			continue
		}
		if err := backupStore(paths).Restore(g, filepath.Join(root, g.Name)); err != nil {
			return fmt.Errorf("export %s: %w", g.Name, err)
		}
	}
	return m.instructions(root)
}

func (a transferArchive) valid() bool {
	ext := filepath.Ext(a.File)
	return (ext == ".dmg" || ext == ".zip" || ext == ".pkg") && validCommand(a.File) && a.Bytes > 0 && backup.ValidID(a.Hash)
}

func (m transferMedia) instructions(root string) error {
	var b strings.Builder
	b.WriteString("Review these files before using them. Staging alone installs no apps.\n")
	if apps, _ := m.applications(""); len(apps) > 0 {
		b.WriteString("After restoring with --verify, preview eligible apps with mug sync --restore-apps --dry-run.\n\n")
	}
	for _, name := range m.ArchiveOnly {
		fmt.Fprintf(&b, "Archive only. Keep this folder for future exports. After --verify, review with mug app recovery %s or preview an install with mug sync --restore-apps %s --dry-run.\n", name, name)
	}
	if len(m.Archives) > 0 {
		b.WriteString("Use mug add with a DMG or ZIP to review an app. Inspect a PKG with mug pkg install before confirming.\n")
		for _, a := range m.Archives {
			fmt.Fprintf(&b, "  %s  SHA-256 %s\n", a.File, a.Hash)
		}
	}
	if len(m.Copies) > 0 {
		b.WriteString("\nRestore selected files to the matching location after checking for existing copies. Home means your user directory. Review command links after installing the corresponding app. Use mug add with the final app path to register it.\n")
		for _, g := range m.Copies {
			for _, it := range g.Items {
				fmt.Fprintf(&b, "  %s/%s\n", g.Name, terminalText(it.Path))
			}
		}
	}
	if len(m.Tools) > 0 {
		b.WriteString("\nAfter --verify, check the providers and registries on this Mac, then run mug sync --external --dry-run.\n")
		for _, tool := range m.Tools {
			fmt.Fprintf(&b, "  %s  %s  %s\n", tool.Provider, tool.Name, tool.Version)
			if tool.Provider == "npm" {
				fmt.Fprintf(&b, "    Verify the original registry before selecting this package with mug sync --external %s.\n", tool.Name)
			}
		}
	}
	for _, s := range m.Services {
		fmt.Fprintf(&b, "Review the login item with mug service restore %s after --verify.\n", s.Label)
	}
	for _, task := range m.Tasks {
		fmt.Fprintln(&b, terminalText(task))
	}
	return os.WriteFile(filepath.Join(root, "NEXT-STEPS.txt"), []byte(b.String()), 0600)
}

// Verify from the original tree in a preview. During restore, copy to a
// private staging tree and verify those bytes before publishing anything.
func (m transferMedia) unpack(src, dest string) error {
	if !m.present() {
		return nil
	}
	if err := m.copyFiles(src, dest); err != nil {
		return err
	}
	if dest != "" {
		return m.instructions(dest)
	}
	return nil
}

func (m transferMedia) copyFiles(src, dest string) error {
	if real, err := filepath.EvalSymlinks(src); err != nil || real != src {
		return errors.New("missing or redirected recovery folder")
	}
	for _, a := range m.Archives {
		if !a.valid() {
			return errors.New("invalid archive metadata")
		}
		out := ""
		if dest != "" {
			out = filepath.Join(dest, a.File)
		}
		sum, err := transferFile(filepath.Join(src, a.File), out)
		if err != nil || sum != a.Hash {
			return fmt.Errorf("cannot verify %s", a.File)
		}
	}
	for _, g := range m.Copies {
		if !userdir.ValidName(g.Name) || g.Name == "config" || len(g.Items) == 0 {
			return errors.New("invalid recovery group")
		}
		for _, it := range g.Items {
			if !fs.ValidPath(it.Path) || it.Path == "." {
				return errors.New("invalid recovery path")
			}
			in := filepath.Join(src, g.Name, it.Path)
			if parent, err := filepath.EvalSymlinks(filepath.Dir(in)); err != nil || parent != filepath.Dir(in) {
				return errors.New("redirected recovery path")
			}
			if dest == "" {
				if err := it.Match(in); err != nil {
					return err
				}
				continue
			}
			out := filepath.Join(dest, g.Name, it.Path)
			if err := userdir.EnsureChain(dest, filepath.Dir(out), 0700); err != nil {
				return err
			}
			if _, err := os.Lstat(out); !os.IsNotExist(err) {
				return errors.New("duplicate recovery path")
			}
			if err := it.CopyMaterialized(in, out); err != nil {
				return err
			}
		}
	}
	return nil
}
