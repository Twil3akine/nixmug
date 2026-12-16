package cli

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/nix"
	"nixmug/internal/userdir"
)

const homeUsage = "mug migrate --home-manager [--host HOST] (--all | NAME...) [--apply]"

// Text matching only proposes edits. Evaluate both configurations and
// require exactly the selected outputs to disappear from home.packages.
var (
	homeListStart = regexp.MustCompile(`(?m)^[ \t]*home\.packages\s*=\s*(?:\(\s*)?(?:with\s+pkgs\s*;\s*)?\[`)
	homeNextList  = regexp.MustCompile(`^\s*\)?\s*\+\+\s*(?:map\s+[A-Za-z_][\w'-]*\s+[A-Za-z_][\w'-]*\s*\+\+\s*)?(?:\(\s*)?(?:with\s+pkgs\s*;\s*)?\[`)
	homeAttr      = regexp.MustCompile(`^(?:pkgs\.)?([A-Za-z_][A-Za-z0-9_.'-]*)$`)
	homeCall      = regexp.MustCompile(`^\(\s*(?:pkgs\.)?callPackage\s+\./(?:packages/)?([A-Za-z_][A-Za-z0-9_'-]*)\.nix\s+\{\s*\}\s*\)$`)
)

type homeTerm struct {
	name       string
	start, end int
}

func homeTerms(data []byte) ([]homeTerm, error) {
	first := homeListStart.FindAllIndex(data, 2)
	if len(first) != 1 {
		return nil, errors.New("expected one simple home.packages list in home.nix")
	}
	pos := first[0][1]
	var terms []homeTerm
	for {
		end := bytes.IndexByte(data[pos:], ']')
		if end < 0 || bytes.ContainsAny(data[pos:pos+end], "[\"") {
			return nil, errors.New("unsupported home.packages expression")
		}
		end += pos
		for pos < end {
			stop := bytes.IndexByte(data[pos:end], '\n')
			if stop < 0 {
				stop = end
			} else {
				stop += pos + 1
			}
			line := string(data[pos:stop])
			body, _, comment := strings.Cut(line, "#")
			term := strings.TrimSpace(body)
			if term != "" {
				if strings.Contains(term, "/*") || strings.Contains(term, "*/") {
					return nil, errors.New("unsupported list expression or comment")
				}
				if call := homeCall.FindStringSubmatch(term); call != nil {
					start, last := pos, stop
					if comment {
						start += strings.Index(body, term)
						last = start + len(term)
					}
					terms = append(terms, homeTerm{call[1], start, last})
				} else if !strings.HasPrefix(term, "(") {
					offset := 0
					for _, word := range strings.Fields(body) {
						m := homeAttr.FindStringSubmatch(word)
						if m == nil {
							return nil, errors.New("unsupported home.packages expression")
						}
						offset += strings.Index(body[offset:], word)
						start, last := pos+offset, pos+offset+len(word)
						if word == term && !comment && strings.HasSuffix(line, "\n") {
							start, last = pos, stop
						}
						terms = append(terms, homeTerm{m[1], start, last})
						offset += len(word)
					}
				}
			}
			pos = stop
		}
		next := homeNextList.FindIndex(data[end+1:])
		if next == nil {
			break
		}
		pos = end + 1 + next[1]
	}
	return terms, nil
}

func trimHomeTerms(data []byte, terms []homeTerm, selected map[string]string) ([]byte, error) {
	var out bytes.Buffer
	seen := map[string]bool{}
	pos := 0
	for _, t := range terms {
		if selected[t.name] == "" {
			continue
		}
		if seen[t.name] {
			return nil, fmt.Errorf("ambiguous home.packages entry for %s", t.name)
		}
		seen[t.name] = true
		out.Write(data[pos:t.start])
		pos = t.end
	}
	out.Write(data[pos:])
	for key := range selected {
		if !seen[key] {
			return nil, fmt.Errorf("no direct home.packages entry for %s", key)
		}
	}
	return out.Bytes(), nil
}

func checkHomeDelta(before, after []string, selected map[string]string) error {
	remaining := slices.Clone(before)
	for name, output := range selected {
		index := slices.Index(remaining, output)
		if index < 0 || slices.Contains(remaining[index+1:], output) {
			return fmt.Errorf("expected one identical Home Manager output for %s", name)
		}
		remaining = slices.Delete(remaining, index, index+1)
	}
	if !slices.Equal(remaining, after) {
		return errors.New("the edit would change other Home Manager packages")
	}
	return nil
}

// Stage only regular files in a private directory. The second pass detects
// changes to any input, including flake.lock, before publishing home.nix.
func stageHome(root, dest string) ([32]byte, error) {
	h := sha256.New()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			if dest != "" && rel != "." {
				return os.Mkdir(target, 0700)
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 && strings.HasPrefix(d.Name(), "result") {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<20 || info.Mode().Perm()&0022 != 0 || userdir.VerifyFileOwner(info, path) != nil {
			return fmt.Errorf("unsupported file in Nix configuration: %s", rel)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q %d %x\n", rel, info.Mode().Perm(), sha256.Sum256(content))
		if dest != "" {
			return os.WriteFile(target, content, 0600|info.Mode().Perm()&0100)
		}
		return nil
	})
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum, err
}

func homeOutputs(stage, host, user string) ([]string, error) {
	if !nixAttributePattern.MatchString(user) || host != "" && !nixAttributePattern.MatchString(host) {
		return nil, errors.New("invalid user or host")
	}
	attr := "homeConfigurations." + user + ".config.home.packages"
	if host != "" {
		attr = "darwinConfigurations." + host + ".config.home-manager.users." + user + ".home.packages"
	}
	cmd := nix.Command("eval", "--offline", "--no-write-lock-file", "--option", "allow-import-from-derivation", "false", "--option", "accept-flake-config", "false", "--json", "--apply", "ps: map (p: p.outPath) ps", "path:"+stage+"#"+attr)
	raw, err := cmd.Output()
	var outputs []string
	if err != nil || json.Unmarshal(raw, &outputs) != nil {
		return nil, fmt.Errorf("cannot evaluate %s offline. For nix-darwin use --host HOST", attr)
	}
	return outputs, nil
}

func verifyHomeCLI(paths userPaths, name string, rec packageRecord, programs map[string]string) error {
	if rec.Alias != "" || len(rec.Commands) == 0 || paths.config == nil || paths.config.packages[name].Condition.Name == "" {
		return errors.New("first import the complete CLI with mug import and declare it in config.toml")
	}
	if err := paths.config.checkRecord(name, rec); err != nil {
		return err
	}
	if needs, err := needsRepair(paths, name, rec); err != nil || needs {
		return errors.New("repair NixMug links before editing Home Manager")
	}
	if err := diagnosePath(paths, rec.Commands); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(rec.Output, "Applications")); !os.IsNotExist(err) {
		return errors.New("this output also manages apps")
	}
	for _, cmd := range rec.Commands {
		want, err := filepath.EvalSymlinks(filepath.Join(rec.Output, "bin", cmd))
		original := firstPathCandidate(paths, cmd)
		old, otherErr := filepath.EvalSymlinks(original)
		if err != nil || otherErr != nil || old != want {
			return fmt.Errorf("%s does not point to the same executable in the original profile", cmd)
		}
		if label := programs[want]; label != "" {
			return fmt.Errorf("%s still uses the original %s path", label, cmd)
		}
	}
	return nil
}

func migrateHome(args []string) int {
	host := ""
	if len(args) >= 2 && args[0] == "--host" {
		host, args = args[1], args[2:]
	}
	names, apply, err := selection(args)
	if err != nil {
		return console.UsageError(homeUsage)
	}
	paths, err := configuredPaths()
	if err == nil {
		err = editHome(paths, host, names, apply)
	}
	if err != nil {
		console.Error("Home Manager migration", err)
		return 1
	}
	return 0
}

func editHome(paths userPaths, host string, names []string, apply bool) error {
	root := filepath.Join(paths.Home, ".config/nix")
	if real, err := filepath.EvalSymlinks(root); err != nil || real != root || userdir.VerifyDirectory(root, false) != nil {
		return errors.New("expected a user-owned ~/.config/nix directory")
	}
	stage, err := os.MkdirTemp("", "nixmug-home-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	digest, err := stageHome(root, stage)
	if err != nil {
		return err
	}
	path := filepath.Join(root, "home.nix")
	staged := filepath.Join(stage, "home.nix")
	data, err := os.ReadFile(staged)
	if err != nil {
		return err
	}
	terms, err := homeTerms(data)
	if err != nil {
		return err
	}
	state, err := loadState(paths)
	if err != nil {
		return err
	}
	all := len(names) == 0
	if all {
		for _, t := range terms {
			if _, ok := state.Packages[t.name]; ok {
				names = append(names, t.name)
			}
		}
	}
	selected := map[string]string{}
	programs, err := servicePrograms(paths)
	if err != nil {
		return err
	}
	for _, name := range names {
		rec := state.Packages[name]
		if err := verifyHomeCLI(paths, name, rec, programs); err != nil {
			if !all {
				return fmt.Errorf("%s: %w", name, err)
			}
			fmt.Printf("  Keep %s: %s\n", name, err)
			continue
		}
		selected[name] = rec.Output
	}
	if len(selected) == 0 {
		fmt.Println("No matching direct CLI entries to remove.")
		return nil
	}
	updated, err := trimHomeTerms(data, terms, selected)
	if err != nil {
		return err
	}
	user := filepath.Base(paths.Home)
	before, err := homeOutputs(stage, host, user)
	if err != nil {
		return err
	}
	if err := os.WriteFile(staged, updated, 0600); err != nil {
		return err
	}
	after, err := homeOutputs(stage, host, user)
	if err != nil {
		return err
	}
	if err := checkHomeDelta(before, after, selected); err != nil {
		return err
	}
	fmt.Println("  Edit", path)
	for _, term := range terms {
		if selected[term.name] != "" {
			fmt.Printf("  - %s\n", strings.TrimSpace(string(data[term.start:term.end])))
		}
	}
	fmt.Printf("Verified %d removals and %d unchanged package outputs. Activation is separate.\n", len(selected), len(after))
	if !apply {
		fmt.Println("Preview only. Add --apply to confirm the edit.")
		return nil
	}
	fmt.Fprint(os.Stderr, "Save a configuration backup and remove these entries from home.nix? [yes/no] ")
	if !confirmMigrationPrompt(bufio.NewReader(os.Stdin)) {
		fmt.Println("Canceled.")
		return nil
	}
	unlock, err := lockUser(paths)
	if err != nil {
		return err
	}
	defer unlock()
	current, err := configuredPaths()
	if err != nil {
		return err
	}
	locked, err := loadState(current)
	if err != nil {
		return err
	}
	programs, err = servicePrograms(current)
	if err != nil {
		return err
	}
	for name, output := range selected {
		rec := locked.Packages[name]
		if rec.Output != output || verifyHomeCLI(current, name, rec, programs) != nil {
			return fmt.Errorf("installation changed for %s", name)
		}
	}
	id, err := saveConfigBackup(paths)
	if err != nil {
		return err
	}
	if now, err := stageHome(root, ""); err != nil || now != digest {
		return errors.New("configuration changed during verification")
	}
	file, err := os.CreateTemp(root, ".home-*.nix")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	info, err := os.Lstat(path)
	if err != nil {
		file.Close()
		return err
	}
	_, err = file.Write(updated)
	if err = errors.Join(err, file.Chmod(info.Mode().Perm()), file.Sync(), file.Close()); err != nil {
		return err
	}
	if latest, err := os.ReadFile(path); err != nil || !bytes.Equal(latest, data) {
		return errors.New("home.nix changed before write")
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	fmt.Printf("Saved home.nix. Configuration backup %.12s. Review the system build before activation.\n", id)
	return nil
}
