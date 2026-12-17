package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"

	"nixmug/internal/userdir"
)

const maxConfigSize = 1 << 20

// Remove only the selected provider value. Keep comments, ordering, other
// tables and multiline formatting, and verify the whole parsed document.
func (cfg *userConfig) withoutCask(token string) (*userConfig, error) {
	t, found := cfg.providers[filepath.Base(token)]
	if !found {
		return cfg, nil
	}
	if t != (providerTarget{"cask", token}) {
		return nil, errors.New("the configured provider does not match the installed Cask")
	}
	var want map[string]map[string]any
	if _, err := toml.Decode(string(cfg.raw), &want); err != nil {
		return nil, err
	}
	values, _ := want["providers"]["cask"].([]any)
	idx := slices.Index(values, any(token))
	if idx < 0 {
		return nil, errors.New("missing Cask declaration")
	}
	want["providers"]["cask"] = slices.Delete(values, idx, idx+1)
	expr := regexp.MustCompile(`["']` + regexp.QuoteMeta(token) + `["'](?:[ \t]*,)?`)
	for _, at := range expr.FindAllIndex(cfg.raw, 16) {
		start := bytes.LastIndexByte(cfg.raw[:at[0]], '\n') + 1
		if n := bytes.IndexByte(cfg.raw[at[1]:], '\n'); n >= 0 &&
			len(bytes.TrimSpace(cfg.raw[start:at[0]])) == 0 &&
			len(bytes.TrimSpace(cfg.raw[at[1]:at[1]+n])) == 0 {
			at[0], at[1] = start, at[1]+n+1
		}
		data := slices.Delete(slices.Clone(cfg.raw), at[0], at[1])
		var got map[string]map[string]any
		if _, err := toml.Decode(string(data), &got); err == nil && reflect.DeepEqual(want, got) {
			if len(values) == 1 {
				// Do not erase comments or unrelated TOML formatting.
				empty := regexp.MustCompile("(?m)^[ \t]*cask[ \t]*=[ \t]*\\[[ \t\r\n]*\\][ \t]*\r?\n")
				cleaned := empty.ReplaceAll(data, nil)
				delete(want["providers"], "cask")
				var check map[string]map[string]any
				if _, err := toml.Decode(string(cleaned), &check); err == nil && reflect.DeepEqual(want, check) {
					return parseConfig(cleaned)
				}
			}
			return parseConfig(data)
		}
	}
	return nil, errors.New("cannot safely remove this Cask from providers.cask")
}

func readConfigFile(paths userPaths) ([]byte, error) {
	if _, err := os.Lstat(configPath(paths)); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err := configDirectory(paths, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	path := configPath(paths)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return nil, errors.New("config.toml must be a regular file writable only by its owner")
	}
	if err := userdir.VerifyFileOwner(info, path); err != nil {
		return nil, err
	}

	data, err := io.ReadAll(io.LimitReader(f, maxConfigSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxConfigSize {
		return nil, errors.New("config.toml exceeds 1 MiB")
	}
	return data, nil
}

// A nil before means create exclusively. An editor may have saved during a build.
func writeConfig(paths userPaths, before, after []byte) error {
	if len(after) > maxConfigSize {
		return errors.New("config.toml exceeds 1 MiB")
	}
	if err := configDirectory(paths, true); err != nil {
		return err
	}
	return writeCheckedFile(configPath(paths), before, after, func() ([]byte, error) { return readConfigFile(paths) })
}

func writeCheckedFile(path string, before, after []byte, read func() ([]byte, error)) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(after); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if before == nil {
		return os.Link(f.Name(), path)
	}
	actual, err := read()
	if err != nil {
		return err
	}
	if actual == nil || !bytes.Equal(actual, before) {
		return fmt.Errorf("%s changed while NixMug was running. Review it and try again", filepath.Base(path))
	}
	return os.Rename(f.Name(), path)
}

// A # in a quoted value (such as a flake reference) is part of the value.
func assignmentComment(s string) string {
	for i, c := range s {
		if c != '#' {
			continue
		}
		var entry map[string]any
		if _, err := toml.Decode(s[:i], &entry); err == nil && len(entry) == 1 {
			return s[len(strings.TrimRight(s[:i], " \t")):]
		}
	}
	return ""
}

// Change one assignment in the normal one-line form. Reparse and compare the
// entire document to refuse ambiguous syntax instead of reformatting user text.
func (cfg *userConfig) edit(section, name, line string) (*userConfig, error) {
	expected := make(map[string]map[string]any)
	if _, err := toml.Decode(string(cfg.raw), &expected); err != nil {
		return nil, err
	}
	_, replacing := expected[section][name]
	if replacing && line != "" && section != "packages" && section != "aliases" {
		return nil, fmt.Errorf("existing declaration for %s.%s", section, name)
	}
	if line == "" {
		delete(expected[section], name)
	} else {
		if expected[section] == nil {
			expected[section] = map[string]any{}
		}
		var entry map[string]any
		if _, err := toml.Decode(line, &entry); err != nil {
			return nil, err
		}
		expected[section][name] = entry[name]
	}
	newline := "\n"
	if bytes.Contains(cfg.raw, []byte("\r\n")) {
		newline = "\r\n"
	}
	lines := strings.Split(string(cfg.raw), newline)
	inTable, found := false, false
	for i, s := range lines {
		stmt := strings.TrimSpace(s)
		if strings.HasPrefix(stmt, "[") {
			header, _, _ := strings.Cut(stmt, "#")
			inTable = strings.TrimSpace(header) == "["+section+"]"
			if inTable && line != "" && !replacing {
				lines[i] += newline + line
				found = true
				break
			}
		} else if inTable && (line == "" || replacing) {
			key, _, ok := strings.Cut(stmt, "=")
			key = strings.TrimSpace(key)
			if ok && (key == (toml.Key{name}).String() || key == fmt.Sprintf("%q", name) || key == "'"+name+"'") {
				if line == "" {
					lines = append(lines[:i], lines[i+1:]...)
				} else {
					lines[i] = s[:len(s)-len(strings.TrimLeft(s, " \t"))] + line + assignmentComment(s)
				}
				found = true
				break
			}
		}
	}
	if !found && line != "" {
		lines = append(lines, "["+section+"]", line, "")
	}
	data := []byte(strings.Join(lines, newline))
	var actual map[string]map[string]any
	if _, err := toml.Decode(string(data), &actual); err != nil || !reflect.DeepEqual(actual, expected) {
		return nil, fmt.Errorf("cannot safely edit %s.%s. Use a single-line assignment under [%s] in config.toml", section, name, section)
	}
	return parseScopedConfig(data, cfg.env != nil)
}

func (cfg *userConfig) packageEdit(name string, state lockState) (*userConfig, error) {
	if cfg == nil {
		return nil, nil
	}
	spec, declared := cfg.packages[name]
	record, installed := state.Packages[name]
	if installed && declared {
		return cfg, cfg.checkRecord(name, record)
	}
	if !installed && !declared {
		return cfg, nil
	}
	line := ""
	if installed {
		spec = fromRecord(name, record)
		line = spec.line(cfg.channel)
	}
	section := "packages"
	if spec.Alias != "" {
		section = "aliases"
	}
	return cfg.edit(section, name, line)
}

// Write intent first so a failed state write never releases a referenced root.
// On failure revert only the exact text we wrote, never an intervening edit.
func savePackageChange(paths userPaths, state lockState, name string) error {
	cfg := paths.config
	next, err := cfg.packageEdit(name, state)
	if err != nil {
		return err
	}
	return saveConfigAndState(paths, state, next)
}

func saveConfigAndState(paths userPaths, state lockState, next *userConfig) error {
	if paths.project != nil {
		return paths.project.save(paths, state, next)
	}
	cfg := paths.config
	if next == cfg {
		if cfg != nil {
			actual, err := readConfigFile(paths)
			if err != nil {
				return err
			}
			if actual == nil || !bytes.Equal(cfg.raw, actual) {
				return errors.New("config.toml changed while NixMug was running. Review it and try again")
			}
		}
		return saveState(paths, state)
	}
	if err := writeConfig(paths, cfg.raw, next.raw); err != nil {
		return err
	}
	if err := saveState(paths, state); err != nil {
		return errors.Join(err, writeConfig(paths, next.raw, cfg.raw))
	}
	*cfg = *next
	return nil
}
