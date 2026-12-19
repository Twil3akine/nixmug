package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"nixmug/internal/backup"
	"nixmug/internal/macos"
	"nixmug/internal/userdir"
)

func checkDestinations(paths userPaths, assets []brewAsset) error {
	for _, a := range assets {
		if a.old == "" {
			continue
		}
		dest := filepath.Join(paths.Home, a.input.Path)
		if _, err := os.Lstat(dest); os.IsNotExist(err) {
			continue
		}
		if a.input.Match(dest) != nil {
			return fmt.Errorf("will not replace %s", dest)
		}
	}
	return nil
}

// Stage and restore the entire recovery set before touching any old link.
// App bundles and fonts stay where they are. Only supplementary files move.
func stageBrewAssets(paths userPaths, token, stage string, expected []brewAsset, local *backup.Input, next *userConfig) (*userConfig, error) {
	if len(expected) == 0 && local == nil {
		return next, nil
	}
	if next.archived[token] != "" {
		return nil, fmt.Errorf("a saved copy already exists. Review mug app recovery %s", token)
	}
	if local != nil {
		app, err := readInventoryPlist(context.Background(), local.Source)
		if err != nil {
			return nil, err
		}
		paths.config = next
		if err := checkSnapshot(paths, token, local.Source, app.ID); err != nil {
			return nil, err
		}
	}
	inputs := make([]backup.Input, 0, len(expected)+1)
	for _, a := range expected {
		inputs = append(inputs, a.input)
	}
	if local != nil {
		inputs = append(inputs, *local)
	}
	store := backupStore(paths)
	if prev := next.recovery[token]; prev != "" {
		g, err := store.Load(token, prev)
		if err != nil {
			return nil, err
		}
		slices.SortFunc(inputs, func(a, b backup.Input) int { return strings.Compare(a.Path, b.Path) })
		if !slices.EqualFunc(g.Items, inputs, func(a backup.Item, b backup.Input) bool { return a == b.Item }) {
			return nil, errors.New("another local recovery set is already configured")
		}
	}
	id, err := store.Save(token, inputs)
	if err != nil {
		return nil, err
	}
	g, err := store.Load(token, id)
	if err != nil {
		return nil, err
	}
	if err := store.Restore(g, stage); err != nil {
		return nil, err
	}
	line := fmt.Sprintf("%s = %q", toml.Key{token}.String(), id)
	return next.registerApp("recovery", token, line)
}

// Every rename fails closed on a collision, including rollback. A newer
// file at either end stays untouched and the private backup is retained.
func commitBrewTransfer(paths userPaths, prefix string, plan brewCask, next *userConfig, dir string, assets []brewAsset, local *backup.Input) (err error) {
	stage := filepath.Join(dir, "staged")
	next, err = stageBrewAssets(paths, plan.token, stage, assets, local, next)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	fresh, e := readBrewCask(prefix, plan.token)
	if e != nil || fresh != plan {
		return errors.New("Cask changed during backup")
	}
	now, e := brewAssets(prefix, plan)
	if e != nil || !slices.Equal(now, assets) {
		return errors.New("supplementary files changed during backup")
	}
	if err := checkDestinations(paths, assets); err != nil {
		return err
	}
	if local != nil {
		if err := local.Match(plan.app); err != nil {
			return err
		}
	}
	if err := checkCaskDependents(prefix, plan.token); err != nil {
		return err
	}
	raw, e := readConfigFile(paths)
	if e != nil || !bytes.Equal(raw, paths.config.raw) {
		return errors.New("config.toml changed before transfer")
	}
	if err := makeBrewJournal(paths, prefix, dir, plan, next, assets); err != nil {
		return err
	}
	// Never move a published local file back to a disposable staging
	// directory. An editor may have already changed its contents.
	defer func() {
		if err == nil {
			return
		}
		cfg, e := readConfig(paths)
		if e == nil {
			paths.config = cfg
			e = resumeBrewRollback(paths, prefix, dir, true)
		}
		if e != nil {
			err = errors.Join(err, fmt.Errorf("run mug migrate --brew --recover %s: %w", plan.token, e))
		}
	}()
	for _, a := range assets {
		if a.old == "" {
			continue
		}
		dest := filepath.Join(paths.Home, a.input.Path)
		if err := userdir.EnsureChain(paths.Home, filepath.Dir(dest), 0700); err != nil {
			return err
		}
		if err := userdir.VerifyDirectory(filepath.Dir(dest), false); err != nil {
			return err
		}
		if _, e := os.Lstat(dest); os.IsNotExist(e) {
			if err := macos.PublishNoReplace(filepath.Join(stage, a.input.Path), dest); err != nil {
				return err
			}
		}
		if err := a.input.Match(dest); err != nil {
			return err
		}
	}
	// A crash after this point always leaves a verified reference to recovery.
	if err := writeConfig(paths, paths.config.raw, next.raw); err != nil {
		return err
	}
	for _, a := range assets {
		if a.old == "" {
			continue
		}
		dest := filepath.Join(dir, "prefix", a.old)
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		if err := macos.PublishNoReplace(filepath.Join(prefix, a.old), dest); err != nil {
			return err
		}
		if a.original != "" {
			if target, err := os.Readlink(dest); err != nil || target != a.original {
				return errors.New("original link changed during transfer")
			}
		} else if err := a.input.Match(dest); err != nil {
			return err
		}
	}
	if err := macos.PublishNoReplace(plan.root, filepath.Join(dir, plan.token)); err != nil {
		return err
	}
	if err := checkCaskDependents(prefix, plan.token); err != nil {
		return err
	}
	for _, a := range assets {
		if err := a.input.Match(filepath.Join(paths.Home, a.input.Path)); err != nil {
			return err
		}
	}
	if err := os.Remove(filepath.Join(dir, "pending.json")); err != nil {
		return err
	}
	fmt.Println("  Transferred", plan.token, "and archived its Homebrew registration. Installed files stay in place.")
	return nil
}
