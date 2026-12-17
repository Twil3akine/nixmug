package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"nixmug/internal/backup"
	"nixmug/internal/macapp"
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
	Archives   []transferArchive   `json:"archives,omitempty"`
	Copies     []backup.Generation `json:"copies,omitempty"`
	Tasks      []string            `json:"manual,omitempty"`
	localBytes int64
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

func (m *transferMedia) collect(paths userPaths, cfg *userConfig) error {
	records, warnings := macapp.InventoryRecords()
	if len(warnings) > 0 {
		return errors.New(strings.Join(warnings, ", "))
	}
	covered := map[string]bool{}
	for _, path := range sortedKeys(records) {
		r := records[path]
		covered[r.Name] = true
		if err := m.addArchive(r.Name, r.BundleName, r.StorePath, r.DMGSHA256, strings.HasPrefix(r.SourceURL, "https://")); err != nil {
			return err
		}
	}
	if cfg == nil {
		return nil
	}
	for _, name := range sortedKeys(cfg.installers) {
		rec := cfg.installers[name]
		path, err := rec.StorePath(paths.StateDir)
		if err != nil {
			return err
		}
		if err := m.addArchive(name, rec.App, path, rec.SHA256, rec.Source != ""); err != nil {
			return err
		}
	}
	s := backupStore(paths)
	for _, name := range sortedKeys(cfg.recovery) {
		g, err := s.Load(name, cfg.recovery[name])
		if err != nil {
			return err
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
	for _, name := range sortedKeys(cfg.apps) {
		if !covered[name] {
			m.Tasks = append(m.Tasks, "Review missing app archive: "+name)
		}
	}
	for _, name := range sortedKeys(cfg.providers) {
		target := cfg.providers[name]
		m.Tasks = append(m.Tasks, "Reinstall with "+target.kind+": "+target.name)
	}
	for _, name := range sortedKeys(cfg.services) {
		m.Tasks = append(m.Tasks, "Recreate user service after checking its paths: "+name)
	}
	if len(cfg.storeApps) > 0 {
		m.Tasks = append(m.Tasks, fmt.Sprintf("Check %d App Store declarations with mug store sync --all after signing in.", len(cfg.storeApps)))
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
	fmt.Printf("Manual    %d follow-up items. No apps, installers or services will run.\n", len(m.Tasks))
}

func (m transferMedia) present() bool {
	return len(m.Copies)+len(m.Archives)+len(m.Tasks) > 0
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
		sum, err := transferFile(a.source, filepath.Join(root, a.File))
		if err != nil {
			return err
		}
		if sum != a.Hash {
			return fmt.Errorf("archive checksum mismatch: %s", a.File)
		}
	}
	for _, g := range m.Copies {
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
	b.WriteString("After restoring with --verify, preview eligible apps with mug sync --restore-apps --dry-run.\n\n")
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
	if dest != "" {
		return m.instructions(dest)
	}
	return nil
}
