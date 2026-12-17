//go:build !darwin || !cgo

package macos

import "errors"

// Quarantine reports that native quarantine support is unavailable.
func Quarantine(path, sourceURL string) error {
	return errors.New("quarantine app: supported only on macOS with cgo enabled")
}

// HasExclusiveRename reports whether this build includes renamex_np.
const HasExclusiveRename = false

func TrashBundle(string) error {
	return errors.New("moving apps to Trash requires macOS with cgo enabled")
}

// PublishNoReplace reports that publishing without replacement is unavailable.
func PublishNoReplace(source, target string) error {
	return errors.New("atomic no-replace app publication requires macOS with cgo enabled")
}
