//go:build !darwin || !cgo

package main

import "errors"

func quarantineApp(path, sourceURL string) error {
	return errors.New("quarantine app: supported only on macOS with cgo enabled")
}

func publishAppNoReplace(source, target string) error {
	return errors.New("atomic no-replace app publication requires macOS with cgo enabled")
}
