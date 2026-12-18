package macapp

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"nixmug/internal/userdir"
)

// InventoryRecords returns verified restore records keyed by the app path.
func InventoryRecords() (map[string]Record, []string) {
	return inventoryRecords(false)
}

// ArchivedRecords keeps saved installers out of sync, adoption and live checks.
func ArchivedRecords() (map[string]Record, []string) {
	return inventoryRecords(true)
}

func inventoryRecords(archived bool) (map[string]Record, []string) {
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		return nil, []string{"Cannot read NixMug app records"}
	}
	state, err := readAppState(filepath.Join(dir, "apps.json"))
	if err != nil {
		return nil, []string{"Cannot read NixMug app records"}
	}

	records := state.Apps
	if archived {
		records = state.Archived
	}
	managed := make(map[string]Record, len(records))
	var warnings []string
	for _, name := range sortedAppNames(records) {
		rec := records[name]
		if rec.Name != name || validateAppRecord(rec, roots, dest) != nil {
			warnings = append(warnings, "Could not verify app restore record: "+name)
			continue
		}
		if _, exists := managed[rec.InstalledPath]; exists {
			warnings = append(warnings, "Multiple app records point to the same install location")
			continue
		}
		managed[rec.InstalledPath] = rec
	}
	return managed, warnings
}

// Never create a lock while inspecting. A mutable installed copy is not a
// substitute for an unavailable pinned image, even when the app name matches.
func lockInventoryApps(dir string) (func(), error) {
	if err := userdir.VerifyDirectory(dir, true); err != nil {
		return nil, err
	}
	if err := refusePendingAppRestore(dir); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, errors.New("Cannot lock app records for reading")
	}
	return func() { f.Close() }, nil
}

// LockRecords takes a shared lock and reads a fresh snapshot for online checks.
// The caller must release the lock after the last use of a pinned image.
func LockRecords() (map[string]Record, func(), error) {
	dir, _, _, err := appStatePaths()
	if err != nil {
		return nil, nil, err
	}
	unlock, err := lockInventoryApps(dir)
	if err != nil {
		return nil, nil, err
	}
	state, err := readAppState(filepath.Join(dir, "apps.json"))
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return state.Apps, unlock, nil
}
