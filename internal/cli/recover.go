package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/nix"
	"nixmug/internal/userdir"
)

// Only direct links written by applyPackageLinks are evidence of ownership.
// Do not follow arbitrary links into the store or guess from executable names.
var managedRoot = regexp.MustCompile(`^(.+)-([0-9a-f]{40}|[0-9a-z]{32})(-sync-[0-9]+)?(-bin)?$`)

type survivingLinks struct {
	root, revision string
	commands       []string
}

func unrecordedLinks(paths userPaths, state lockState) (map[string]survivingLinks, error) {
	groups := map[string]survivingLinks{}
	entries, err := os.ReadDir(paths.BinDir)
	if errors.Is(err, os.ErrNotExist) {
		return groups, nil
	}
	if err != nil {
		return nil, err
	}
	for _, ent := range entries {
		cmd := ent.Name()
		if ent.Type()&os.ModeSymlink == 0 || !validCommand(cmd) {
			continue
		}
		if _, ok := findCommandOwner(state, cmd); ok {
			continue
		}
		target, err := os.Readlink(filepath.Join(paths.BinDir, cmd))
		if err != nil {
			return nil, err
		}
		relative, ok := strings.CutPrefix(target, paths.StateDir+"/")
		if !ok {
			continue
		}
		root, program, ok := strings.Cut(relative, "/bin/")
		m := managedRoot.FindStringSubmatch(root)
		if !ok || !validCommand(program) || m == nil || !validPackageName(m[1]) {
			continue
		}
		name := m[1]
		group := groups[name]
		if _, exists := state.Packages[name]; exists || group.root != "" && group.root != root {
			return nil, fmt.Errorf("multiple or unexpected command links for %s. Review %s before syncing", name, cmd)
		}
		group.root, group.revision = root, m[2]
		group.commands = append(group.commands, cmd)
		groups[name] = group
	}
	return groups, nil
}

func checkUnrecordedLinks(paths userPaths, state lockState) error {
	groups, err := unrecordedLinks(paths, state)
	if err != nil {
		return err
	}
	if len(groups) > 0 {
		return fmt.Errorf("missing records for %s. Preview mug sync --recover before syncing", strings.Join(sortedKeys(groups), ", "))
	}
	return nil
}

func recoverCommand(args []string) int {
	var names []string
	apply := false
	for _, arg := range args {
		switch {
		case arg == "--apply" && !apply:
			apply = true
		case strings.HasPrefix(arg, "-") || !validPackageName(arg):
			return console.UsageError("mug sync --recover [NAME...] [--apply]")
		case !slices.Contains(names, arg):
			names = append(names, arg)
		}
	}
	paths, err := pathsForUser()
	if err == nil {
		err = recoverLinks(paths, names, apply)
	}
	if err != nil {
		console.Error("Could not recover records", err)
		return 1
	}
	return 0
}

func recoverLinks(paths userPaths, names []string, apply bool) error {
	if err := nix.CheckInstallRecord(); err != nil {
		return err
	}
	if apply {
		unlock, err := lockUser(paths)
		if err != nil {
			return err
		}
		defer unlock()
	}
	state, err := loadState(paths)
	if err != nil {
		return err
	}
	cfg, err := readConfig(paths)
	if err != nil {
		return err
	}
	groups, err := unrecordedLinks(paths, state)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		names = sortedKeys(groups)
	}
	if len(names) == 0 {
		fmt.Println("No missing records found.")
		return nil
	}
	if err := userdir.VerifyDirectory(paths.StateDir, true); err != nil {
		return err
	}
	if err := userdir.VerifyDirectory(paths.BinDir, false); err != nil {
		return err
	}
	for _, name := range names {
		g, ok := groups[name]
		if !ok {
			return fmt.Errorf("%s has no unrecorded links", name)
		}
		spec := cfg.requested(installRequest{Condition: packageVersionCondition{Name: name}})
		r, err := recoverRecord(paths, spec, g)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := cfg.checkRecord(name, r); err != nil {
			return err
		}
		state.Packages[name] = r
		fmt.Printf("  Recover  %s  %s  →  %s\n", name, r.listVersion(), commandSummary(name, r))
		console.Debugf("  %s  %s\n", fromRecord(name, r).line(defaultChannel), r.Output)
		delete(groups, name)
	}
	if err := validateState(state); err != nil {
		return err
	}
	fmt.Println("Only the current commands can be recovered. Missing history, undeclared version constraints and npm backups cannot be inferred.")
	if !apply {
		fmt.Println("Preview only. Repeat with --apply to save these records without changing any links.")
		return nil
	}
	latest, err := readConfigFile(paths)
	if err != nil || cfg == nil && latest != nil || cfg != nil && !bytes.Equal(cfg.raw, latest) {
		return errors.New("configuration changed during recovery")
	}
	for _, name := range names {
		if err := verifySurvivingLinks(paths, name, state.Packages[name]); err != nil {
			return err
		}
	}
	return saveState(paths, state)
}

func recoverRecord(paths userPaths, spec packageSpec, g survivingLinks) (packageRecord, error) {
	var r packageRecord
	name := installIdentity(spec.installRequest)
	output, err := os.Readlink(filepath.Join(paths.StateDir, g.root))
	if err != nil || !storePathPattern.MatchString(output) {
		return r, errors.New("missing or invalid Nix root. Restore a trusted backup")
	}
	if spec.source != "" {
		r, err = resolveCustomRecord(context.Background(), spec.source, true)
		if err != nil || r.Output != output || r.Revision != g.revision {
			return r, errors.New("custom source does not match this Nix output offline")
		}
	} else {
		if !nix.ValidRevision(g.revision) {
			return r, errors.New("restore the store or flake declaration in config.toml to verify a custom output")
		}
		for _, attr := range candidateAttributes(spec.Condition) {
			ref := "github:NixOS/nixpkgs/" + g.revision + "#" + legacyAarch64DarwinPackageSet + "." + attr
			meta, err := resolveCustomRecord(context.Background(), ref, true)
			if err != nil || meta.Output != output {
				continue
			}
			if spec.Condition.Kind != versionConditionNone {
				if !spec.Condition.matches(meta.ResolvedVersion) {
					continue
				}
				r.Attribute, r.VersionSpec, r.ResolvedVersion, r.MainProgram = attr, spec.Condition.Requested, meta.ResolvedVersion, meta.MainProgram
			}
			r.Output, r.Revision = output, g.revision
			break
		}
		if r.Output == "" {
			return r, errors.New("cannot verify the exact nixpkgs revision and output offline. Restore a trusted backup or check the declaration")
		}
		if spec.channel != defaultChannel {
			r.NixpkgsRef = spec.channel
		}
	}
	r.Root = g.root
	r.Commands, err = packageCommands(r.Output)
	if err != nil {
		return r, err
	}
	if spec.Alias != "" {
		if !hasAliasTarget(r) {
			return r, errors.New("cannot verify alias target")
		}
		r.PackageName, r.Alias, r.Commands = spec.Condition.Name, spec.Alias, []string{spec.Alias}
	}
	if !slices.Equal(r.Commands, g.commands) {
		return r, errors.New("the surviving links do not match the complete set of commands")
	}
	return r, verifySurvivingLinks(paths, name, r)
}

func verifySurvivingLinks(paths userPaths, name string, r packageRecord) error {
	links := []string{packageRootForRecord(paths, r)}
	for _, cmd := range r.Commands {
		links = append(links, filepath.Join(paths.BinDir, cmd))
	}
	for _, file := range links {
		info, err := os.Lstat(file)
		if err != nil || info.Mode()&os.ModeSymlink == 0 || userdir.VerifyFileOwner(info, file) != nil {
			return fmt.Errorf("missing or unowned link %s", file)
		}
	}
	if repair, err := needsRepair(paths, name, r); err != nil || repair {
		return fmt.Errorf("missing or changed command links for %s", name)
	}
	return nil
}
