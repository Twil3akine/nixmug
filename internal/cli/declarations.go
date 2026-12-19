package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
)

// Selection is explicit for operations that may involve many installations.
func selection(args []string) (names []string, apply bool, err error) {
	for _, a := range args {
		switch {
		case a == "--apply" && !apply:
			apply = true
		case a == "--all":
			names = append(names, a)
		case a == "" || strings.HasPrefix(a, "-") || !safeInventoryText(a):
			return nil, false, errors.New("invalid selection")
		default:
			names = append(names, a)
		}
	}
	if len(names) == 1 && names[0] == "--all" {
		return nil, apply, nil
	}
	if len(names) == 0 {
		return nil, false, errors.New("select names or --all")
	}
	for _, n := range names {
		if n == "--all" {
			return nil, false, errors.New("choose names or --all")
		}
	}
	return names, apply, nil
}

func configuredPaths() (userPaths, error) {
	return declarationPaths(false)
}

// Read-only discovery works before the first config has been saved. Never
// substitute an empty config for an unreadable or malformed file.
func declarationPaths(allowMissing bool) (userPaths, error) {
	paths, err := pathsForUser()
	if err == nil {
		paths.config, err = readConfig(paths)
		if err == nil && paths.config == nil {
			if allowMissing {
				paths.config, err = parseConfig(nil)
			} else {
				err = errors.New("run mug config init first")
			}
		}
	}
	return paths, err
}

// Edit the verified snapshot in memory, then commit the whole selection
// under the user lock. writeConfig detects edits since the preview.
func saveDeclarations(paths userPaths, section string, values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	cfg := paths.config
	for _, key := range sortedKeys(values) {
		line := fmt.Sprintf("%s = %q", toml.Key{key}.String(), values[key])
		var err error
		if section == "services" && cfg.services[key] != "" {
			cfg, err = cfg.edit(section, key, "")
			if err != nil {
				return err
			}
		}
		cfg, err = cfg.edit(section, key, line)
		if err != nil {
			return err
		}
	}
	unlock, err := lockUser(paths)
	if err != nil {
		return err
	}
	defer unlock()
	return writeConfig(paths, paths.config.raw, cfg.raw)
}
