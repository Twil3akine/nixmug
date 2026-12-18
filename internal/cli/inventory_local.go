package cli

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"nixmug/internal/userdir"
)

// Inventory never runs the software it discovers, even for --version.
func inventoryJSON(path string, value any) error {
	return inventoryJSONLimit(path, value, 2<<20)
}

func inventoryJSONLimit(path string, value any, limit int64) error {
	b, err := readInventoryData(path, limit)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, value)
}

func readInventoryData(path string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("management data has an invalid format")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, errors.New("cannot read management data")
	}
	return b, nil
}

func homebrewPrefixes() []string {
	prefixes := []string{"/opt/homebrew", "/usr/local"}
	if p := os.Getenv("HOMEBREW_PREFIX"); filepath.IsAbs(p) && p != "/" && !slices.Contains(prefixes, filepath.Clean(p)) {
		prefixes = append(prefixes, filepath.Clean(p))
	}
	return prefixes
}

func collectLocalTools(paths userPaths, items []inventoryItem) ([]inventoryItem, []string) {
	var warnings []string
	for _, prefix := range homebrewPrefixes() {
		if _, err := os.Stat(filepath.Join(prefix, "bin", "brew")); err != nil {
			continue
		}
		found, w := brewInstallations(prefix)
		warnings = append(warnings, w...)
		items = append(items, found...)
	}
	return appendUserTools(paths, items), warnings
}

// Use receipts and the installed Caskroom links, not the current catalog,
// for the locally recorded version. brew need not be on PATH.
func brewInstallations(prefix string) ([]inventoryItem, []string) {
	var items []inventoryItem
	var warnings []string
	for _, kind := range []string{"Cellar", "Caskroom"} {
		root := filepath.Join(prefix, kind)
		entries, err := os.ReadDir(root)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			warnings = append(warnings, "Cannot read Homebrew "+kind)
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			name := e.Name()
			base := filepath.Join(root, name)
			if kind == "Cellar" {
				versions, _ := os.ReadDir(base)
				for _, v := range versions {
					if !v.IsDir() || strings.HasPrefix(v.Name(), ".") {
						continue
					}
					dir := filepath.Join(base, v.Name())
					var r struct{ Source struct{ Tap string } }
					if inventoryJSON(filepath.Join(dir, "INSTALL_RECEIPT.json"), &r) != nil {
						warnings = append(warnings, "Cannot read Homebrew formula install record: "+name)
						continue
					}
					commands, _ := packageCommands(dir)
					items = append(items, inventoryItem{Name: name, Source: "homebrew-formula", Kind: "package", Path: dir, Commands: commands, Version: v.Name(), tap: r.Source.Tap, Next: "Check the Homebrew formula"})
				}
				continue
			}
			var r struct{ Source struct{ Tap, Version string } }
			it := inventoryItem{Name: name, Kind: "package", Source: "homebrew-cask", Path: base, cask: name, brewPrefix: prefix, Next: "Check the Homebrew Cask"}
			if inventoryJSON(filepath.Join(base, ".metadata", "INSTALL_RECEIPT.json"), &r) != nil ||
				!filepath.IsLocal(r.Source.Version) || filepath.Base(r.Source.Version) != r.Source.Version || r.Source.Version == "." {
				warnings = append(warnings, "Cannot read Cask install record: "+name)
				it.Status = "unknown"
				items = append(items, it)
				continue
			}
			it.tap = r.Source.Tap
			it.Version, it.Build, _ = strings.Cut(r.Source.Version, ",")
			it.Recorded, it.RecordedBuild = it.Version, it.Build
			dir := filepath.Join(base, r.Source.Version)
			artifacts, err := os.ReadDir(dir)
			if err != nil {
				it.Notes = append(it.Notes, "Cannot read the Cask install location")
				it.Status = "unknown"
			}
			var targets []string
			for _, a := range artifacts {
				if !strings.HasSuffix(a.Name(), ".app") {
					continue
				}
				p, err := os.Readlink(filepath.Join(dir, a.Name()))
				if err == nil && filepath.IsAbs(p) && strings.HasSuffix(p, ".app") {
					targets = append(targets, filepath.Clean(p))
				} else {
					it.Status = "unknown"
				}
			}
			if len(targets) == 1 {
				it.Kind = "app"
				it.Path = targets[0]
			}
			items = append(items, it)
		}
	}
	return items, warnings
}

func appendUserTools(paths userPaths, items []inventoryItem) []inventoryItem {
	home := paths.Home
	seen := map[string]bool{}
	managed := map[string]bool{}
	for _, it := range items {
		if it.Source == "nixmug" {
			for _, cmd := range it.Commands {
				seen[filepath.Join(paths.BinDir, cmd)] = true
				managed[cmd] = !it.Changed
			}
		}
	}
	cargo := filepath.Join(home, ".cargo")
	var crates struct {
		Installs map[string]struct {
			Bins, Features    []string
			Profile           string
			AllFeatures       bool `json:"all_features"`
			NoDefaultFeatures bool `json:"no_default_features"`
		}
	}
	if inventoryJSON(filepath.Join(cargo, ".crates2.json"), &crates) == nil {
		for spec, meta := range crates.Installs {
			parts := strings.Fields(spec)
			if len(parts) < 3 || !userdir.ValidName(parts[0]) {
				continue
			}
			it := inventoryItem{Source: "cargo", Kind: "cli", Name: parts[0], Version: parts[1], publicRegistry: parts[2] == "(registry+https://github.com/rust-lang/crates.io-index)"}
			for _, cmd := range meta.Bins {
				if !validCommand(cmd) {
					continue
				}
				p := filepath.Join(cargo, "bin", cmd)
				if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
					continue
				}
				if it.Path == "" {
					it.Path = p
				}
				it.Commands = append(it.Commands, cmd)
				seen[p] = true
			}
			if it.Path != "" {
				it.defaultBuild = len(meta.Features) == 0 && !meta.AllFeatures && !meta.NoDefaultFeatures &&
					meta.Profile == "release" && len(it.Commands) == len(meta.Bins)
				items = append(items, it)
			}
		}
	}
	uvRoot := filepath.Join(home, ".local/share/uv/tools")
	tools, _ := os.ReadDir(uvRoot)
	uv := map[string]int{}
	// Match resolved executable paths even when HOME has an alias such as /var.
	realHome, _ := filepath.EvalSymlinks(home)
	for _, tool := range tools {
		if !tool.IsDir() || strings.HasPrefix(tool.Name(), ".") {
			continue
		}
		root := filepath.Join(uvRoot, tool.Name())
		if fi, err := os.Lstat(filepath.Join(root, "uv-receipt.toml")); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if realHome != "" {
			uv[filepath.Join(realHome, ".local/share/uv/tools", tool.Name())] = len(items)
		}
		version, registry := uvToolVersion(root, tool.Name())
		items = append(items, inventoryItem{Source: "uv", Kind: "cli", Path: root, Name: tool.Name(), Version: version, defaultBuild: registry, Next: "Check with `uv tool list --outdated`"})
	}
	mise := filepath.Join(home, ".local/share/mise/installs")
	plugins, _ := os.ReadDir(mise)
	for _, plugin := range plugins {
		if !plugin.IsDir() || strings.HasPrefix(plugin.Name(), ".") {
			continue
		}
		versions, _ := os.ReadDir(filepath.Join(mise, plugin.Name()))
		for _, v := range versions {
			if v.IsDir() && !strings.HasPrefix(v.Name(), ".") {
				items = append(items, inventoryItem{Name: plugin.Name(), Version: v.Name(), Source: "mise", Kind: "package", Path: filepath.Join(mise, plugin.Name(), v.Name()), Next: "Check the pin with `mise`"})
			}
		}
	}
	dirs := []string{filepath.Join(home, ".npm-global/bin"), paths.BinDir, filepath.Join(cargo, "bin"), filepath.Join(home, "go/bin"), filepath.Join(home, ".bun/bin"), filepath.Join(home, ".local/share/pnpm")}
	var cellars, npmOnly []string
	for _, prefix := range homebrewPrefixes() {
		bin := filepath.Join(prefix, "bin")
		if prefix != "/usr/local" && !slices.Contains(dirs, bin) {
			npmOnly = append(npmOnly, bin)
		}
		dirs = append(dirs, bin)
		if cellar, err := filepath.EvalSymlinks(filepath.Join(prefix, "Cellar")); err == nil {
			cellars = append(cellars, cellar)
		}
	}
	for _, prefix := range []string{os.Getenv("NPM_CONFIG_PREFIX"), os.Getenv("npm_config_prefix")} {
		if filepath.IsAbs(prefix) && prefix != "/" {
			dirs = append(dirs, filepath.Join(prefix, "bin"))
		}
	}
	npm := map[string]int{}
	visited := map[string]bool{}
	for _, dir := range dirs {
		if dir == "" || visited[dir] {
			continue
		}
		visited[dir] = true
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			name := e.Name()
			if !validCommand(name) || strings.HasPrefix(name, ".") || e.IsDir() {
				continue
			}
			p := filepath.Join(dir, name)
			if seen[p] || (managed[name] && forwardsToCommand(p, filepath.Join(paths.BinDir, name))) {
				continue
			}
			resolved, err := filepath.EvalSymlinks(p)
			if err != nil || slices.ContainsFunc(cellars, func(root string) bool { return userdir.Within(root, resolved) }) {
				continue
			}
			info, err := os.Stat(resolved)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
				continue
			}
			if ix, ok := uv[filepath.Dir(filepath.Dir(resolved))]; ok {
				items[ix].Commands = append(items[ix].Commands, name)
				continue
			}
			if resolved == filepath.Join(home, ".local/share/nixmug/cli/nixmug") {
				continue
			}
			if m, ok := npmMetadata(name, pathCandidate{path: p, resolvedPath: resolved}); ok {
				seen[p], seen[resolved] = true, true
				key := filepath.Join(dir, m.Package)
				if ix, ok := npm[key]; ok {
					items[ix].Commands = append(items[ix].Commands, name)
					continue
				}
				npm[key] = len(items)
				items = append(items, inventoryItem{Name: m.Package, Version: m.Version, Commands: []string{name}, Path: p, Kind: "cli", Source: "npm", Next: "Review migration with `mug migrate " + name + "`"})
				continue
			}
			if slices.Contains(npmOnly, dir) || seen[resolved] || strings.Contains(resolved, ".app/Contents/") {
				continue
			}
			seen[p], seen[resolved] = true, true
			it := inventoryItem{Name: name, Source: "local", Kind: "cli", Path: p, Commands: []string{name}}
			if filepath.Dir(resolved) == filepath.Join(home, ".local/share/claude/versions") && name == "claude" {
				it.Version = knownVersion(filepath.Base(resolved))
			}
			items = append(items, it)
		}
	}
	return items
}

func uvToolVersion(root, name string) (string, bool) {
	registry := false
	// A version belongs to the requested tool only, not its dependencies.
	libs, _ := os.ReadDir(filepath.Join(root, "lib"))
	var versions []string
	for _, lib := range libs {
		if !lib.IsDir() || !strings.HasPrefix(lib.Name(), "python") {
			continue
		}
		entries, _ := os.ReadDir(filepath.Join(root, "lib", lib.Name(), "site-packages"))
		prefix := strings.NewReplacer("-", "_", ".", "_").Replace(strings.ToLower(name)) + "-"
		for _, e := range entries {
			n := strings.ToLower(e.Name())
			if e.IsDir() && strings.HasPrefix(n, prefix) && strings.HasSuffix(n, ".dist-info") {
				versions = append(versions, strings.TrimSuffix(strings.TrimPrefix(n, prefix), ".dist-info"))
				_, err := os.Lstat(filepath.Join(root, "lib", lib.Name(), "site-packages", e.Name(), "direct_url.json"))
				registry = os.IsNotExist(err)
			}
		}
	}
	sort.Strings(versions)
	if len(versions) == 1 {
		return versions[0], registry
	}
	return "", false
}
