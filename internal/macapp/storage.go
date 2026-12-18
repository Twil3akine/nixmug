package macapp

import (
	"errors"
	"maps"
	"path/filepath"
	"reflect"
)

// SetRecovery moves a record between active, archive-only and unmanaged
// history. All pinned images and previous releases stay intact. The caller
// holds the user lock and commits the matching config change in save.
func SetRecovery(rec Record, archived bool, action string, save func() error) error {
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		return err
	}
	if save != nil {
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
	current := state.Apps
	if archived {
		current = state.Archived
	}
	if !reflect.DeepEqual(current[rec.Name], rec) || state.Apps[rec.Name].Name != "" && state.Archived[rec.Name].Name != "" {
		return errors.New("app record changed. Review the plan again")
	}
	if err := validateAppRecord(rec, roots, dest); err != nil {
		return err
	}
	next := state
	next.Apps = maps.Clone(state.Apps)
	next.Archived = make(map[string]Record)
	maps.Copy(next.Archived, state.Archived)
	delete(next.Apps, rec.Name)
	delete(next.Archived, rec.Name)
	switch action {
	case "include":
		next.Apps[rec.Name] = rec
	case "archive":
		next.Archived[rec.Name] = rec
	case "forget":
		next.History = append(state.History, rec)
	default:
		return errors.New("unknown recovery action")
	}
	if save == nil {
		return nil
	}
	if err := writeAppState(path, next); err != nil {
		return err
	}
	if err := save(); err != nil {
		return errors.Join(err, writeAppState(path, state))
	}
	return nil
}

// A later import of the same verified release can share the existing pin.
// Ending that import must not discard the copy kept by an earlier forget.
func historyKeepsRoot(roots string, rec Record) (bool, error) {
	state, err := readAppState(filepath.Join(filepath.Dir(roots), "apps.json"))
	if err != nil {
		return false, err
	}
	for _, old := range state.History {
		if old.Name == rec.Name {
			if r := old.archive(rec.DMGSHA256); r != nil && r.StorePath == rec.StorePath {
				return true, nil
			}
		}
	}
	return false, nil
}
