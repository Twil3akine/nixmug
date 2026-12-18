package cli

import (
	"errors"
	"fmt"
	"os"
	"reflect"

	"nixmug/internal/console"
	"nixmug/internal/nix"
)

// An edited request opts out of its old pin. Unchanged requests, including
// ranges, must reuse the team's exact output until an explicit upgrade.
func (p *project) pin(name string, spec packageSpec) *packageRecord {
	if p != nil && p.staged != nil {
		if rec, ok := p.locked.Packages[name]; ok && fromRecord(name, rec) == spec {
			return &rec
		}
	}
	return nil
}

func sameProjectRecord(local, shared packageRecord) bool {
	local.Root, local.Previous = shared.Root, nil
	return reflect.DeepEqual(local, shared)
}

// Do not silently replace another checkout's requests or version choices.
func checkProject(paths userPaths, state lockState) error {
	p := paths.project
	if p.lockData == nil || len(state.Packages) != len(p.locked.Packages) || len(state.Packages) != len(paths.config.packages) {
		return errors.New("the project needs a sync")
	}
	for name, r := range state.Packages {
		if !sameProjectRecord(r, p.locked.Packages[name]) || fromRecord(name, r) != paths.config.packages[name] {
			return fmt.Errorf("%s differs from the project files", name)
		}
		repair, err := needsRepair(paths, name, r)
		if err != nil {
			return err
		}
		if repair {
			return fmt.Errorf("missing project command for %s", name)
		}
	}
	return nil
}

func syncProject(paths userPaths, state lockState, preview bool) error {
	p := paths.project
	if p.configData == nil {
		return missingProject(paths, state)
	}
	staged := cloneState(state)
	p.staged = &staged
	defer func() { p.staged = nil }()
	fmt.Println("Project  " + p.dir)
	var requests []installRequest
	var changed []string
	for _, name := range sortedNames(state.Packages) {
		if _, ok := paths.config.packages[name]; !ok {
			if _, err := needsRepair(paths, name, state.Packages[name]); err != nil {
				return err
			}
			fmt.Printf("  Remove   %s from this project only\n", name)
			changed = append(changed, name)
			delete(staged.Packages, name)
		}
	}
	removed := len(changed)
	planned := cloneState(staged)
	for _, name := range sortedKeys(paths.config.packages) {
		spec := paths.config.packages[name]
		old, exists := state.Packages[name]
		pin := p.pin(name, spec)
		action := "Install"
		if exists {
			repair, err := needsRepair(paths, name, old)
			if err != nil {
				return err
			}
			before := fromRecord(name, old)
			if before != spec && !spec.canReplace(before) {
				return fmt.Errorf("cannot change the package behind %s. Use a different alias", name)
			}
			switch {
			case before != spec || pin != nil && !sameProjectRecord(old, *pin):
				action = "Change"
			case repair:
				action = "Repair"
			case pin == nil:
				fmt.Printf("  Lock     %s at %s\n", name, old.listVersion())
				continue
			default:
				continue
			}
		}
		source := ""
		if pin != nil {
			source = "  " + pin.listVersion()
			if console.Verbose {
				source += " (" + shortRevision(pin.Revision) + ")"
			}
			planned.Packages[name] = *pin
		} else if console.Verbose {
			source = "  resolve from " + spec.channel
		}
		fmt.Printf("  %-8s %s%s\n", action, spec.summary(paths.config.channel), source)
		requests = append(requests, spec.installRequest)
		changed = append(changed, name)
	}
	if err := validateState(planned); err != nil {
		return err
	}
	for _, req := range requests {
		if req.Alias != "" {
			if owner, ok := findCommandOwner(planned, req.Alias); ok && owner != req.Alias {
				return fmt.Errorf("alias %s would replace a command from %s", req.Alias, owner)
			}
		}
	}
	fmt.Printf("Project packages %d, changes %d, removals %d, environment variables %d.\n", len(paths.config.packages), len(requests), removed, len(paths.config.env))
	if preview {
		fmt.Println("Preview only. No changes made.")
		return nil
	}
	if len(requests) > 0 {
		if err := nix.Require(); err != nil {
			return err
		}
		if installRequests(paths, state, requests, true) != 0 {
			return errors.Join(errors.New("project sync incomplete. Existing links and the shared lock are unchanged"), releaseProjectRoots(paths, staged, state))
		}
	}
	if err := publishProject(paths, state, staged, changed); err != nil {
		return errors.Join(err, releaseProjectRoots(paths, staged, state))
	}
	return releaseProjectRoots(paths, state, staged)
}

func publishProject(paths userPaths, before, after lockState, changed []string) (err error) {
	if err := validateState(after); err != nil {
		return err
	}
	var undo []func() error
	defer func() {
		if err != nil {
			for i := len(undo) - 1; i >= 0; i-- {
				err = errors.Join(err, undo[i]())
			}
		}
	}()
	for _, name := range changed {
		if old, ok := before.Packages[name]; ok {
			restore, err := applyPackageLinks(paths, name, &old, packageRecord{}, false)
			if err != nil {
				return err
			}
			undo = append(undo, restore)
		}
	}
	for _, name := range changed {
		if next, ok := after.Packages[name]; ok {
			restore, err := applyPackageLinks(paths, name, nil, next, false)
			if err != nil {
				return err
			}
			undo = append(undo, restore)
		}
	}
	return paths.project.save(paths, after, paths.config)
}

func projectRoots(state lockState) map[string]string {
	roots := map[string]string{}
	for _, r := range state.Packages {
		roots[r.Root] = r.Output
		for v := r.Previous; v != nil; v = v.Previous {
			roots[v.Root] = v.Output
		}
	}
	return roots
}

func releaseProjectRoots(paths userPaths, retired, kept lockState) error {
	needed := projectRoots(kept)
	var result error
	for root, output := range projectRoots(retired) {
		if _, ok := needed[root]; ok {
			continue
		}
		err := forgetRoot(paths, root, output)
		if err != nil {
			result = errors.Join(result, fmt.Errorf("check unused project root %s: %w", root, err))
		}
	}
	return result
}

func missingProject(paths userPaths, state lockState) error {
	if len(state.Packages) > 0 {
		return errors.New("missing nixmug.toml. Restore the project's configuration before syncing")
	}
	return fmt.Errorf("no nixmug.toml yet. Start with %s add ripgrep", paths.mug())
}

func projectReady(paths userPaths, state lockState) bool {
	if paths.project.configData == nil {
		console.Error("Project is not ready", missingProject(paths, state))
		return false
	}
	if err := checkProject(paths, state); err != nil {
		console.Error("Project is not ready", err)
		fmt.Fprintf(os.Stderr, "Review %s sync --dry-run, then run %s sync.\n", paths.mug(), paths.mug())
		return false
	}
	return true
}
