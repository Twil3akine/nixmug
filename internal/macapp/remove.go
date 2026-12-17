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
	releases := []Record{rec}
	if rec.Previous != nil {
		releases = append(releases, *rec.Previous)
	}
	for _, r := range releases {
		if r.Name != rec.Name || r.BundleID != rec.BundleID || validateAppRecord(r, roots, dest) != nil {
			return errors.New("inconsistent app record or previous release")
		}
		if err := checkOwnedAppRoot(roots, r); err != nil {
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
	for _, r := range releases {
		if err := removeOwnedAppRootChecked(roots, r); err != nil {
			return fmt.Errorf("app moved to Trash, could not release archive root: %w", err)
		}
	}
	return nil
}
