package macapp

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"

	"nixmug/internal/userdir"
)

// RemoveRecord checks the same bundle and archive roots in preview and apply.
// The caller holds the user lock during apply and commits its config and
// Trash operation in move. An unsuccessful move keeps both restore inputs.
func RemoveRecord(rec Record, move func() error) error {
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		return err
	}
	if move != nil {
		unlock, err := lockApps(dir)
		if err != nil {
			return err
		}
		defer unlock()
	}
	if err := refusePendingAppRestore(dir); err != nil {
		return err
	}
	path := filepath.Join(dir, "apps.json")
	state, err := readAppState(path)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(state.Apps[rec.Name], rec) {
		return errors.New("app record changed. Check mug app list -v")
	}
	if err := userdir.VerifyDirectory(roots, false); err != nil {
		return err
	}
	if err := validateAppRecord(rec, roots, dest); err != nil {
		return err
	}
	for r := &rec; r != nil; r = r.Previous {
		if err := checkOwnedAppRoot(roots, *r); err != nil {
			return err
		}
	}
	if err := inspectExternalApp(rec.InstalledPath, rec); err != nil {
		return fmt.Errorf("cannot verify the recorded app: %w", err)
	}
	if move == nil {
		return nil
	}
	delete(state.Apps, rec.Name)
	if err := writeAppState(path, state); err != nil {
		return err
	}
	if err := move(); err != nil {
		state.Apps[rec.Name] = rec
		return errors.Join(err, writeAppState(path, state))
	}
	if err := releaseAppRoots(roots, &rec, nil); err != nil {
		return fmt.Errorf("app moved to Trash, could not release all archive roots: %w", err)
	}
	return nil
}

// Cleanup follows a committed state change. Try each expired root even
// when another one changed ownership and has to stay in place.
func releaseAppRoots(roots string, old, retained *Record) error {
	var failures error
	for r := old; r != nil; r = r.Previous {
		if retained != nil && retained.archive(r.DMGSHA256) != nil {
			continue
		}
		if err := removeOwnedAppRootChecked(roots, *r); err != nil {
			failures = errors.Join(failures, fmt.Errorf("%s %s: %w", r.Name, r.BundleVersion, err))
		}
	}
	return failures
}
