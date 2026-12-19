package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nixmug/internal/backup"
	"nixmug/internal/userdir"
)

// old is the prefix-relative link or completion to retire. The executable
// itself always stays inside the original, independently verified bundle.
type brewAsset struct {
	old      string
	original string
	input    backup.Input
}

type completionPath struct{ prefix, home string }

var completionDirs = map[string]completionPath{
	"fish": {"share/fish/vendor_completions.d", ".config/fish/completions"},
	"bash": {"etc/bash_completion.d", ".local/share/bash-completion/completions"},
	"zsh":  {"share/zsh/site-functions", ".local/share/zsh/site-functions"},
}

func brewAssets(prefix string, plan brewCask) ([]brewAsset, error) {
	var artifacts []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(plan.artifacts), &artifacts); err != nil {
		return nil, err
	}
	var result []brewAsset
	var fonts, wrappers []string
	for _, artifact := range artifacts {
		for kind, raw := range artifact {
			var args []json.RawMessage
			switch kind {
			case "font", "binary", "command_wrapper", "bash_completion", "zsh_completion", "fish_completion", "generate_completions_from_executable":
			default:
				continue
			}
			var first string
			if json.Unmarshal(raw, &args) != nil || len(args) == 0 || json.Unmarshal(args[0], &first) != nil || !safeInventoryText(first) {
				return nil, fmt.Errorf("invalid %s", kind)
			}
			if kind == "font" {
				if len(args) != 1 || !plan.fonts || filepath.Base(first) != first || !slices.Contains([]string{".ttf", ".otf", ".ttc"}, strings.ToLower(filepath.Ext(first))) {
					return nil, errors.New("invalid font artifact")
				}
				fonts = append(fonts, first)
				continue
			}
			if plan.app == "" {
				return nil, errors.New("additional command without an app")
			}
			if kind == "generate_completions_from_executable" {
				if len(args) != 1 {
					return nil, errors.New("unsupported completion generator options")
				}
				var found bool
				for _, asset := range result {
					if filepath.Join(prefix, asset.old) == first {
						found = true
					}
				}
				if !found || filepath.Dir(first) != filepath.Join(prefix, "bin") {
					return nil, errors.New("unknown completion generator")
				}
				before := len(result)
				for _, shell := range []string{"bash", "fish", "zsh"} {
					name := filepath.Base(first)
					if shell == "fish" {
						name += ".fish"
					} else if shell == "zsh" {
						name = "_" + name
					}
					dirs := completionDirs[shell]
					old := filepath.Join(dirs.prefix, name)
					src := filepath.Join(prefix, old)
					data, err := readInventoryData(src, 2<<20)
					if os.IsNotExist(err) {
						continue
					}
					if err != nil || bytes.Contains(data, []byte(prefix)) {
						return nil, errors.New("unsupported generated completion")
					}
					in, err := backup.Inspect(src, filepath.Join(dirs.home, name), "file")
					if err != nil {
						return nil, err
					}
					result = append(result, brewAsset{old, "", in})
				}
				if len(result) == before {
					return nil, errors.New("no installed files found for the completion generator")
				}
				continue
			}
			var opts struct{ Target, Executable string }
			if len(args) > 2 || len(args) == 2 && json.Unmarshal(args[1], &opts) != nil {
				return nil, fmt.Errorf("unsupported %s options", kind)
			}
			target, name := first, filepath.Base(first)
			dirs := completionPath{"bin", ".local/bin"}
			if kind == "command_wrapper" {
				name, target = first, opts.Executable
				wrappers = append(wrappers, name)
			} else if kind != "binary" {
				dirs = completionDirs[strings.TrimSuffix(kind, "_completion")]
				if kind == "bash_completion" {
					name = strings.TrimSuffix(name, ".bash")
				}
			}
			if opts.Target != "" {
				name = opts.Target
			}
			if !validCommand(name) || name == "mug" || name == "nixmug" || name == "brew" || filepath.Clean(target) != target || !userdir.Within(filepath.Join(plan.app, "Contents"), target) {
				return nil, errors.New("invalid app command or completion target")
			}
			resolved, err := filepath.EvalSymlinks(target)
			if err != nil || !userdir.Within(plan.app, resolved) {
				return nil, fmt.Errorf("missing or redirected bundle file: %s", target)
			}
			st, err := os.Stat(target)
			if err != nil || !st.Mode().IsRegular() || dirs.prefix == "bin" && st.Mode().Perm()&0111 == 0 {
				return nil, fmt.Errorf("invalid bundle file: %s", target)
			}
			old := filepath.Join(dirs.prefix, name)
			expected := target
			if kind == "command_wrapper" {
				expected = filepath.Join(plan.root, plan.version, ".homebrew-command-wrappers", name)
				b, err := readInventoryData(expected, 4096)
				if err != nil || !slices.Contains([]string{"#!/bin/bash\nexec \"" + target + "\"  \"$@\"\n", "#!/bin/bash\nexec \"" + target + "\" \"$@\"\n"}, string(b)) {
					return nil, errors.New("unrecognized command wrapper")
				}
			}
			if link, err := os.Readlink(filepath.Join(prefix, old)); err != nil || link != expected {
				return nil, fmt.Errorf("unrecognized Homebrew link: %s", old)
			}
			in, err := backup.Inspect(target, filepath.Join(dirs.home, name), "link")
			if err != nil {
				return nil, err
			}
			result = append(result, brewAsset{old, expected, in})
		}
	}
	if len(wrappers) > 0 {
		entries, err := os.ReadDir(filepath.Join(plan.root, plan.version, ".homebrew-command-wrappers"))
		if err != nil || len(entries) != len(wrappers) {
			return nil, errors.New("unexpected command wrappers")
		}
	}
	if len(fonts) > 0 {
		err := filepath.WalkDir(filepath.Join(plan.root, plan.version), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type()&os.ModeSymlink == 0 {
				return nil
			}
			name := d.Name()
			rel := filepath.Join("Library/Fonts", name)
			file := filepath.Join(os.Getenv("HOME"), rel)
			link, e := os.Readlink(path)
			if e != nil || link != file || !slices.Contains(fonts, name) {
				return errors.New("unexpected font link")
			}
			in, e := backup.Inspect(file, rel, "file")
			if e != nil {
				return e
			}
			result = append(result, brewAsset{input: in})
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(result) != len(fonts) {
			return nil, errors.New("not all fonts are independently installed")
		}
	}
	seen := map[string]bool{}
	for _, a := range result {
		if seen[a.input.Path] {
			return nil, errors.New("duplicate Cask destination")
		}
		seen[a.input.Path] = true
		if a.old != "" {
			dir := filepath.Dir(filepath.Join(prefix, a.old))
			if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
				return nil, errors.New("redirected Homebrew directory")
			}
		}
	}
	return result, nil
}
