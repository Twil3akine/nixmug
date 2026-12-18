package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"nixmug/internal/cask"
	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/userdir"
)

// A provider declaration opts an existing installation into explicit, native
// updates. Never infer consent from PATH, a Cask name match or a registry hit.
type providerTarget struct {
	kind string
	name string
}

var (
	errCaskChanged   = errors.New("installed app differs from the Homebrew receipt. Check the in-app updater")
	errCaskManual    = errors.New("cannot verify a single installed app. Check with Homebrew")
	errRestoreManual = errors.New("restore this installation with its original provider")
)

func skipCask(err error) bool {
	return errors.Is(err, errCaskChanged) || errors.Is(err, errCaskManual)
}

func parseProviders(table map[string]any, cfg *userConfig) error {
	cfg.providers = make(map[string]providerTarget)
	for kind, raw := range table {
		if kind != "cask" && kind != "npm" && kind != "uv" && kind != "cargo" {
			return fmt.Errorf("unknown provider %q", kind)
		}
		values, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("providers.%s requires an array of package names", kind)
		}
		for _, value := range values {
			name, ok := value.(string)
			if !ok || !validProviderName(kind, name) {
				return fmt.Errorf("invalid package in providers.%s: %q", kind, name)
			}
			key := name
			if kind == "cask" {
				key = filepath.Base(name)
			}
			if _, dup := cfg.providers[key]; dup || cfg.apps[key] != "" || cfg.packages[key].Condition.Name != "" {
				return fmt.Errorf("multiple declarations for %q", key)
			}
			cfg.providers[key] = providerTarget{kind, name}
		}
	}
	return nil
}

func validProviderName(kind, name string) bool {
	switch kind {
	case "cask":
		parts := strings.Split(name, "/")
		return cask.ValidToken(name) || len(parts) == 3 && cask.ValidToken(parts[0]) && cask.ValidToken(parts[1]) && cask.ValidToken(parts[2])
	case "npm":
		return validNPMName(name)
	case "cargo", "uv":
		return publicToolName.MatchString(name)
	}
	return false
}

func (t providerTarget) installed(items []inventoryItem) (*inventoryItem, error) {
	name := t.name
	source := t.kind
	if source == "cask" {
		source = "homebrew-cask"
		name = filepath.Base(name)
	}
	var found *inventoryItem
	for i := range items {
		it := &items[i]
		if it.Source != source || it.Name != name {
			continue
		}
		if found != nil {
			return nil, errors.New("multiple installations found")
		}
		found = it
	}
	return found, nil
}

func (t providerTarget) command(paths userPaths, items []inventoryItem, restore bool) (*exec.Cmd, error) {
	name := t.name
	if t.kind == "cask" {
		name = filepath.Base(name)
	}
	found, err := t.installed(items)
	if err != nil {
		return nil, err
	}
	if found == nil && !restore {
		return nil, errors.New("missing installation")
	}
	if restore && t.kind != "cask" {
		tool, err := t.transferred(paths)
		if found != nil && errors.Is(err, errRestoreManual) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if found != nil {
			if err := tool.checkInventory(paths, items); err != nil {
				return nil, fmt.Errorf("%w. Keeping the existing installation", err)
			}
			fmt.Printf("  %s %s matches the transfer.\n", t.name, tool.Version)
			return nil, nil
		}
		cmd, err := tool.installCommand(paths)
		if err != nil {
			return nil, err
		}
		return prepareProviderCommand(paths, cmd)
	}
	var cmd *exec.Cmd
	switch t.kind {
	case "cask":
		// Target the same prefix and tap as the recorded Cask.
		tap := "homebrew/cask"
		if t.name != name {
			tap = filepath.Dir(t.name)
		}
		const prefix = "/opt/homebrew"
		if found != nil {
			if found.brewPrefix != prefix || found.tap != tap || found.Status == "unknown" {
				return nil, errors.New("cannot verify the selected Homebrew tap and receipt")
			}
			if restore {
				return nil, nil
			}
			// Homebrew may compare against an older receipt after an in-app
			// update. It could replace the newer bundle with an older one.
			if found.Kind != "app" || filepath.Dir(found.Path) != "/Applications" {
				return nil, errCaskManual
			}
			app, err := readInventoryPlist(context.Background(), found.Path)
			if err != nil || app.Version == "" {
				return nil, errCaskManual
			}
			if app.Version != found.Recorded || found.RecordedBuild != "" && app.Build != found.RecordedBuild {
				return nil, errCaskChanged
			}
		} else if tap != "homebrew/cask" {
			return nil, errRestoreManual
		} else if _, err := os.Lstat(filepath.Join(prefix, "Caskroom", name)); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("cannot confirm this Cask is missing")
		}
		action := "upgrade"
		if restore {
			action = "install"
		}
		cmd = exec.Command(filepath.Join(prefix, "bin", "brew"), action, "--cask", tap+"/"+name)
		cmd.Env = append(os.Environ(), "HOMEBREW_CASK_OPTS=", "HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_INSTALL_CLEANUP=1", "HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK=1")
	case "npm":
		prefix := filepath.Join(paths.Home, ".npm-global")
		if filepath.Dir(found.Path) != filepath.Join(prefix, "bin") {
			return nil, errors.New("only the ~/.npm-global prefix is supported")
		}
		home, err := filepath.EvalSymlinks(paths.Home)
		if err != nil {
			return nil, err
		}
		root := filepath.Join(home, ".npm-global", "lib", "node_modules", name)
		actual, err := filepath.EvalSymlinks(root)
		target, targetErr := filepath.EvalSymlinks(found.Path)
		if err != nil || targetErr != nil || actual != root || !userdir.Within(root, target) {
			return nil, errors.New("npm executable does not belong to the declared global package")
		}
		cmd = exec.Command("npm", "update", "--global", "--prefix", prefix, "--", name)
	case "uv":
		if err := verifyUVLinks(paths, *found); err != nil {
			return nil, err
		}
		cmd = exec.Command("uv", "tool", "upgrade", name)
		cmd.Env = append(os.Environ(), "UV_TOOL_DIR="+filepath.Join(paths.Home, ".local", "share", "uv", "tools"), "UV_TOOL_BIN_DIR="+paths.BinDir)
	case "cargo":
		if !found.publicRegistry || filepath.Dir(found.Path) != filepath.Join(paths.Home, ".cargo", "bin") {
			return nil, errors.New("requires a crates.io installation")
		}
		cmd = exec.Command("cargo", "install", "--locked", "--root", filepath.Join(paths.Home, ".cargo"), "--registry", "crates-io", name)
	default:
		return nil, errors.New("unsupported provider")
	}
	return prepareProviderCommand(paths, cmd)
}

func prepareProviderCommand(paths userPaths, cmd *exec.Cmd) (*exec.Cmd, error) {
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	if !filepath.IsAbs(cmd.Path) || !safeInventoryText(cmd.Path) {
		return nil, errors.New("provider executable needs a safe absolute path")
	}
	if info, err := os.Stat(cmd.Path); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return nil, fmt.Errorf("cannot find %s", cmd.Path)
	}
	cmd.Dir = paths.Home
	return cmd, nil
}

func externalChanges(args []string, restore bool) int {
	paths, err := pathsForUser()
	if err == nil {
		paths.config, err = readConfig(paths)
	}
	if err != nil {
		console.Error("Cannot read config.toml", err)
		return 1
	}
	cfg := paths.config
	if cfg == nil || len(cfg.providers) == 0 {
		fmt.Fprintln(os.Stderr, "Declare packages under [providers] in config.toml first.")
		return 1
	}
	selected := map[string]providerTarget{}
	preview := false
	for _, arg := range args {
		if arg == "--dry-run" {
			preview = true
			continue
		}
		t, ok := cfg.providers[arg]
		if !ok {
			return console.UsageError(fmt.Sprintf("not declared under [providers]: %q", arg))
		}
		selected[arg] = t
	}
	named := len(selected) > 0
	if !named {
		selected = cfg.providers
	}
	items, warnings := collectLocalTools(paths, nil)
	if len(warnings) > 0 {
		fmt.Fprintln(os.Stderr, strings.Join(warnings, "\n"))
		return 1
	}
	commands := map[string]*exec.Cmd{}
	destinations := map[string]string{}
	unresolved := 0
	for _, key := range sortedKeys(selected) {
		t := selected[key]
		if restore && !named && t.kind == "npm" {
			if found, err := t.installed(items); err == nil && found == nil {
				if _, err := t.transferred(paths); err == nil {
					fmt.Printf("  Review the original npm registry before running mug sync --external %s.\n", t.name)
					unresolved++
					continue
				}
			}
		}
		cmd, err := t.command(paths, items, restore)
		if restore && !named && errors.Is(err, exec.ErrNotFound) {
			fmt.Printf("  Skip %s. Install %s first.\n", key, t.kind)
			unresolved++
			continue
		}
		if skipCask(err) || errors.Is(err, errRestoreManual) {
			fmt.Printf("  Skip %s: %s.\n", key, err)
			if errors.Is(err, errRestoreManual) {
				unresolved++
			}
			continue
		}
		if err != nil {
			console.Error("Cannot manage "+t.name, err)
			if restore && t.kind != "cask" {
				unresolved++
				continue
			}
			return 1
		}
		if cmd == nil {
			continue
		}
		if restore && t.kind != "cask" {
			tool, err := t.transferred(paths)
			if err != nil {
				console.Error("Cannot restore "+t.name, err)
				return 1
			}
			for _, name := range tool.Commands {
				k := strings.ToLower(name)
				if other := destinations[k]; other != "" {
					fmt.Fprintf(os.Stderr, "Both %s and %s provide %s. Select one package by name.\n", other, key, name)
					return 1
				}
				destinations[k] = key
			}
			if t.kind == "npm" {
				fmt.Println("  Check the original npm registry. The source is not guaranteed by a package name and version.")
			}
		}
		fmt.Println("  " + cmd.String())
		commands[key] = cmd
	}
	if len(commands) == 0 {
		if unresolved != 0 {
			fmt.Printf("Unresolved: %d. No provider ran.\n", unresolved)
			return 1
		}
		fmt.Println("No provider commands to run.")
		return 0
	}
	if restore {
		fmt.Println("Check the registries on this Mac. Package downloads and dependencies come from those providers.")
	}
	if unresolved != 0 {
		fmt.Printf("Unresolved: %d. Only the listed commands can run.\n", unresolved)
	}
	if preview {
		return exitCode(unresolved != 0)
	}
	fmt.Fprint(os.Stderr, "These providers may run package scripts, request privileges or restart apps. NixMug cannot roll back their changes. Continue? [yes/no] ")
	if !confirmMigrationPrompt(bufio.NewReader(os.Stdin)) {
		fmt.Println("Canceled. No provider ran.")
		return exitCode(unresolved != 0)
	}
	unlock, err := lockUser(paths)
	if err != nil {
		console.Error("Cannot lock user state", err)
		return 1
	}
	defer unlock()
	current, err := readConfigFile(paths)
	if err != nil || !bytes.Equal(current, cfg.raw) {
		fmt.Fprintln(os.Stderr, "Configuration changed. Check the plan again.")
		return 1
	}
	items, warnings = collectLocalTools(paths, nil)
	if len(warnings) > 0 {
		fmt.Fprintln(os.Stderr, strings.Join(warnings, "\n"))
		return 1
	}
	for key, was := range commands {
		now, err := selected[key].command(paths, items, restore)
		if err != nil || now == nil || now.Path != was.Path || !slices.Equal(now.Args, was.Args) || !slices.Equal(now.Env, was.Env) {
			fmt.Fprintf(os.Stderr, "The provider or installation for %s changed. Review the plan again.\n", key)
			return 1
		}
	}
	if restore {
		casks := map[string]*exec.Cmd{}
		for name, cmd := range commands {
			if selected[name].kind == "cask" {
				casks[name] = cmd
			}
		}
		if len(casks) > 0 {
			if err := checkCaskDestinations(paths, casks); err != nil {
				console.Error("Cask install canceled", err)
				return 1
			}
			for key := range commands {
				if selected[key].kind == "cask" && casks[key] == nil {
					delete(commands, key)
					unresolved++
				}
			}
		}
	}
	for _, key := range sortedKeys(commands) {
		cmd := commands[key]
		var tool transferTool
		if restore && selected[key].kind != "cask" {
			// An earlier provider may have changed a destination or PATH.
			tool, err = selected[key].transferred(paths)
			now, planErr := selected[key].command(paths, appendUserTools(paths, nil), true)
			if err != nil || planErr != nil || now == nil || now.Path != cmd.Path || !slices.Equal(now.Args, cmd.Args) || !slices.Equal(now.Env, cmd.Env) {
				fmt.Fprintf(os.Stderr, "Destination or provider changed for %s. Review the plan again.\n", key)
				return 1
			}
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			console.Error("Provider failed: "+cmd.String(), err)
			unresolved++
		} else if tool.Name != "" {
			if err := tool.checkInstalled(paths); err != nil {
				console.Error("Review "+key+" in its original provider", err)
				unresolved++
			} else {
				fmt.Printf("Restored %s %s via %s.\n", tool.Name, tool.Version, tool.Provider)
			}
		}
	}
	return exitCode(unresolved != 0)
}

func verifyUVLinks(paths userPaths, found inventoryItem) error {
	var receipt struct {
		Tool struct {
			Entrypoints []struct {
				Name string
				Path string `toml:"install-path"`
			}
		}
	}
	data, err := readInventoryData(filepath.Join(found.Path, "uv-receipt.toml"), maxConfigSize)
	if err != nil {
		return err
	}
	if _, err := toml.Decode(string(data), &receipt); err != nil || len(receipt.Tool.Entrypoints) == 0 {
		return errors.New("cannot verify the uv entry points")
	}
	state, err := loadState(paths)
	if err != nil {
		return err
	}
	home, err := filepath.EvalSymlinks(paths.Home)
	if err != nil {
		return err
	}
	for _, entry := range receipt.Tool.Entrypoints {
		cmd := entry.Name
		if !validCommand(cmd) || entry.Path != filepath.Join(paths.BinDir, cmd) {
			return errors.New("uv entry point outside ~/.local/bin")
		}
		target, err := filepath.EvalSymlinks(entry.Path)
		_, managed := findCommandOwner(state, cmd)
		if err != nil || managed || target != filepath.Join(home, ".local/share/uv/tools", found.Name, "bin", cmd) {
			return fmt.Errorf("cannot verify ownership of uv command %s", cmd)
		}
	}
	return nil
}

// Never install a missing receipt over an app discovered outside Homebrew.
// Check the signed catalog only after explicit install confirmation.
func checkCaskDestinations(paths userPaths, commands map[string]*exec.Cmd) error {
	index, err := cask.FetchIndex()
	if err != nil {
		return err
	}
	version, err := macapp.SystemVersion()
	if err != nil {
		return err
	}
	catalog := catalogForInventory(index, version)
	records, warnings := macapp.InventoryRecords()
	if len(warnings) > 0 {
		return errors.New(strings.Join(warnings, ", "))
	}
	for token := range commands {
		matched := false
		for bundle, entries := range catalog.byBundle {
			for _, entry := range entries {
				if entry.token != token {
					continue
				}
				matched = true
				if existingApp(paths.Home, bundle) {
					return fmt.Errorf("%s already exists", bundle)
				}
				for _, rec := range records {
					if rec.BundleName == bundle {
						return fmt.Errorf("%s is already recorded", bundle)
					}
				}
			}
		}
		if !matched {
			fmt.Fprintf(os.Stderr, "Cannot verify a destination for %s. Restore with Homebrew manually.\n", token)
			delete(commands, token)
		}
	}
	return nil
}
