package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"nixmug/internal/userdir"
)

// Native providers can repeat a version request. They cannot reproduce
// an entire Nix closure, including all dependencies and build options.
type transferTool struct {
	Provider string            `json:"provider"`
	Name     string            `json:"name"`
	Version  string            `json:"version"`
	Commands []string          `json:"commands"`
	With     map[string]string `json:"with,omitempty"`
}

var exactToolVersion = regexp.MustCompile(`^(0|[1-9][0-9]{0,15})(\.(0|[1-9][0-9]{0,15})){2}$`)

var pythonToolVersion = regexp.MustCompile(`^[0-9]{1,16}(\.[0-9]{1,16}){0,4}$`)

func toolVersion(kind, version string) bool {
	if kind == "uv" {
		return pythonToolVersion.MatchString(version)
	}
	return exactToolVersion.MatchString(version)
}

func (t transferTool) valid() bool {
	if t.Provider == "cask" || len(t.Name) > 214 || !validProviderName(t.Provider, t.Name) || !toolVersion(t.Provider, t.Version) || len(t.Commands) == 0 || len(t.Commands) > 128 {
		return false
	}
	if len(t.With) > 16 {
		return false
	}
	for name, version := range t.With {
		if t.Provider != "uv" || !validProviderName("uv", name) || strings.EqualFold(name, t.Name) || !toolVersion(t.Provider, version) {
			return false
		}
	}
	seen := map[string]bool{}
	for _, cmd := range t.Commands {
		key := strings.ToLower(cmd)
		if !validCommand(cmd) || len(cmd) > 255 || key == "mug" || key == "nixmug" || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

func (m *transferMedia) collectTools(paths userPaths, cfg *userConfig) {
	if len(cfg.providers) == 0 {
		return
	}
	items := appendUserTools(paths, nil)
	for _, key := range sortedKeys(cfg.providers) {
		t := cfg.providers[key]
		tool, err := t.portableTool(paths, items)
		if err != nil {
			name := t.name
			if item, _ := t.installed(items); item != nil && toolVersion(t.kind, item.Version) {
				name += " " + item.Version
			}
			fmt.Printf("  Review %s (%s) · %s\n", name, t.kind, err)
			m.Tasks = append(m.Tasks, fmt.Sprintf("Review %s with %s (%s)", name, t.kind, err))
			continue
		}
		m.Tools = append(m.Tools, tool)
	}
}

func (t providerTarget) portableTool(paths userPaths, items []inventoryItem) (transferTool, error) {
	if t.kind == "cask" {
		return transferTool{}, errors.New("review the app and tap on the destination Mac")
	}
	found, err := t.installed(items)
	if err != nil || found == nil {
		return transferTool{}, errors.New("cannot identify one installation")
	}
	tool := transferTool{Provider: t.kind, Name: t.name, Version: found.Version, Commands: slices.Clone(found.Commands)}
	slices.Sort(tool.Commands)
	if !tool.valid() {
		return transferTool{}, errors.New("unsupported version or entry points")
	}
	if _, err := t.command(paths, items, false); err != nil {
		return transferTool{}, errors.New("cannot verify the provider and command ownership")
	}
	switch t.kind {
	case "uv":
		if !tool.readUVRequirements(*found) || !tool.valid() {
			return transferTool{}, errors.New("review the uv requirements and package source")
		}
	case "npm":
		if !completeNPMTool(paths, tool) {
			return transferTool{}, errors.New("review the original npm source and command links")
		}
	case "cargo":
		if !found.defaultBuild {
			return transferTool{}, errors.New("review custom Cargo build settings")
		}
	}
	return tool, nil
}

// Modern global npm installs can omit the registry and integrity fields.
// Require explicit selection at restore time, even when a URL was recorded.
func completeNPMTool(paths userPaths, t transferTool) bool {
	var pkg struct {
		Name, Version string
		Private       bool
		Resolved      string `json:"_resolved"`
		Bin           json.RawMessage
	}
	file := filepath.Join(paths.Home, ".npm-global/lib/node_modules", t.Name, "package.json")
	if inventoryJSON(file, &pkg) != nil || pkg.Private || pkg.Name != t.Name || pkg.Version != t.Version {
		return false
	}
	if pkg.Resolved != "" && pkg.Resolved != "https://registry.npmjs.org/"+t.Name+"/-/"+filepath.Base(t.Name)+"-"+t.Version+".tgz" {
		return false
	}
	// npmMetadata already matched each discovered link to one bin entry.
	var target string
	if json.Unmarshal(pkg.Bin, &target) == nil {
		return target != "" && len(t.Commands) == 1 && t.Commands[0] == filepath.Base(t.Name)
	}
	var bins map[string]string
	return json.Unmarshal(pkg.Bin, &bins) == nil && slices.Equal(sortedKeys(bins), t.Commands)
}

func (t *transferTool) readUVRequirements(found inventoryItem) bool {
	data, err := readInventoryData(filepath.Join(found.Path, "uv-receipt.toml"), maxConfigSize)
	if err != nil || !found.defaultBuild {
		return false
	}
	var r struct {
		Tool struct {
			Requirements []struct{ Name, Specifier string }
			Entrypoints  []struct {
				Name, From string
				Path       string `toml:"install-path"`
			}
		}
	}
	meta, err := toml.Decode(string(data), &r)
	if err != nil || len(meta.Undecoded()) != 0 || len(r.Tool.Requirements) == 0 || len(r.Tool.Requirements) > 17 || len(r.Tool.Entrypoints) != len(found.Commands) {
		return false
	}
	for _, e := range r.Tool.Entrypoints {
		if (e.From != "" && e.From != t.Name) || !slices.Contains(t.Commands, e.Name) {
			return false
		}
	}
	t.With = map[string]string{}
	main := false
	for _, req := range r.Tool.Requirements {
		if !validProviderName("uv", req.Name) {
			return false
		}
		version, registry := uvToolVersion(found.Path, req.Name)
		if !registry || version == "" || (req.Specifier != "" && req.Specifier != "=="+version) {
			return false
		}
		if req.Name == t.Name {
			if main || version != t.Version {
				return false
			}
			main = true
		} else {
			if _, ok := t.With[req.Name]; ok {
				return false
			}
			t.With[req.Name] = version
		}
	}
	return main
}

// These declarations are derived only after the separate source digest has
// matched. The portable config itself stays free of native provider actions.
func (m transferMedia) verifiedConfig(cfg *userConfig) ([]byte, error) {
	groups := map[string][]string{}
	for _, t := range m.Tools {
		groups[t.Provider] = append(groups[t.Provider], t.Name)
	}
	var err error
	for _, kind := range sortedKeys(groups) {
		names, _ := json.Marshal(groups[kind])
		cfg, err = cfg.edit("providers", kind, kind+" = "+string(names))
		if err != nil {
			return nil, err
		}
	}
	// Staged apps have no install record. Keep their explicit choices
	// separate from the original, verified manifest and its saved files.
	for _, name := range m.ArchiveOnly {
		cfg, err = cfg.edit("transfer_apps", name, toml.Key{name}.String()+` = "archive"`)
		if err != nil {
			return nil, err
		}
	}
	if m.RefreshApps {
		cfg, err = cfg.edit("settings", "refresh_apps_on_upgrade", "refresh_apps_on_upgrade = true")
		if err != nil {
			return nil, err
		}
	}
	if len(cfg.raw) > maxConfigSize {
		return nil, errors.New("verified configuration is too large")
	}
	return cfg.raw, nil
}

func (t providerTarget) transferred(paths userPaths) (transferTool, error) {
	if paths.config == nil || paths.config.providers[t.name] != t {
		return transferTool{}, errRestoreManual
	}
	m, err := verifiedRecovery(paths)
	if err != nil {
		if _, statErr := os.Lstat(filepath.Join(paths.StateDir, verifiedTransfer)); os.IsNotExist(statErr) {
			return transferTool{}, errRestoreManual
		}
		return transferTool{}, err
	}
	for _, tool := range m.Tools {
		if tool.Provider == t.kind && tool.Name == t.name {
			return tool, nil
		}
	}
	return transferTool{}, errRestoreManual
}

// Refuse a pre-existing link, a partially installed package or a redirected
// parent, even when that installation was absent from the inventory.
func missingDestination(home, path string) error {
	if !filepath.IsAbs(home) || filepath.Clean(home) != home || !userdir.Within(home, path) {
		return errors.New("destination outside the user directory")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return fmt.Errorf("keeping existing destination %s", path)
	}
	for dir := filepath.Dir(path); dir != home; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			if err := userdir.VerifyDirectory(dir, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t transferTool) installCommand(paths userPaths) (*exec.Cmd, error) {
	if !t.valid() {
		return nil, errors.New("invalid native tool request")
	}
	state, err := loadState(paths)
	if err != nil {
		return nil, err
	}
	npm, cargo, uv := filepath.Join(paths.Home, ".npm-global"), filepath.Join(paths.Home, ".cargo"), filepath.Join(paths.Home, ".local/share/uv/tools")
	destBin := paths.BinDir
	switch t.Provider {
	case "npm":
		destBin = filepath.Join(npm, "bin")
	case "cargo":
		destBin = filepath.Join(cargo, "bin")
	}
	for _, name := range t.Commands {
		if _, owned := findCommandOwner(state, name); owned {
			return nil, fmt.Errorf("%s belongs to NixMug", name)
		}
		for _, bin := range []string{paths.BinDir, filepath.Join(cargo, "bin"), filepath.Join(npm, "bin")} {
			path := filepath.Join(bin, name)
			if bin == destBin {
				if err := missingDestination(paths.Home, path); err != nil {
					return nil, err
				}
			} else if _, err := os.Lstat(path); !os.IsNotExist(err) {
				return nil, fmt.Errorf("keeping existing command %s", path)
			}
		}
	}
	switch t.Provider {
	case "npm":
		if err := missingDestination(paths.Home, filepath.Join(npm, "lib/node_modules", t.Name)); err != nil {
			return nil, err
		}
		return exec.Command("npm", "install", "--global", "--prefix", npm, "--", t.Name+"@"+t.Version), nil
	case "uv":
		if err := missingDestination(paths.Home, filepath.Join(uv, t.Name)); err != nil {
			return nil, err
		}
		args := []string{"tool", "install", t.Name + "==" + t.Version}
		for _, name := range sortedKeys(t.With) {
			args = append(args, "--with", name+"=="+t.With[name])
		}
		cmd := exec.Command("uv", args...)
		cmd.Env = append(os.Environ(), "UV_TOOL_DIR="+uv, "UV_TOOL_BIN_DIR="+paths.BinDir)
		return cmd, nil
	case "cargo":
		args := []string{"install", "--locked", "--root", cargo, "--registry", "crates-io", "--version", "=" + t.Version}
		for _, bin := range t.Commands {
			args = append(args, "--bin", bin)
		}
		return exec.Command("cargo", append(args, t.Name)...), nil
	}
	return nil, errRestoreManual
}

func (t transferTool) checkInstalled(paths userPaths) error {
	return t.checkInventory(paths, appendUserTools(paths, nil))
}

// Compare an existing tool and a newly installed one by the same rules.
func (t transferTool) checkInventory(paths userPaths, items []inventoryItem) error {
	provider := providerTarget{kind: t.Provider, name: t.Name}
	item, err := provider.installed(items)
	if err != nil || item == nil || item.Version == "" || item.Version == ownerUnknown {
		return fmt.Errorf("cannot verify the installed version (requested %s)", t.Version)
	}
	if item.Version != t.Version {
		return fmt.Errorf("installed %s, requested %s", terminalText(item.Version), t.Version)
	}
	if actual, expected := uniqueSorted(item.Commands), uniqueSorted(t.Commands); !slices.Equal(actual, expected) {
		return fmt.Errorf("installed commands %v, requested %v", actual, expected)
	}
	if t.Provider == "uv" {
		// A transitive dependency at the requested version is not proof that
		// the user explicitly installed that extra with the tool.
		actual := t
		if !actual.readUVRequirements(*item) {
			return fmt.Errorf("cannot verify uv requirements for %s", t.Name)
		}
		for _, name := range sortedKeys(t.With) {
			version, ok := actual.With[name]
			if !ok {
				return fmt.Errorf("missing uv requirement %s (requested %s)", name, t.With[name])
			}
			if version != t.With[name] {
				return fmt.Errorf("uv requirement %s: installed %s, requested %s", name, version, t.With[name])
			}
		}
		for _, name := range sortedKeys(actual.With) {
			if _, ok := t.With[name]; !ok {
				return fmt.Errorf("additional uv requirement %s %s", name, actual.With[name])
			}
		}
	}
	if _, err := provider.command(paths, items, false); err != nil {
		return fmt.Errorf("cannot verify the provider and its commands: %v", err)
	}
	return nil
}
