//go:build !darwin || !cgo

package main

import "errors"

func quarantineApp(path, sourceURL string) error {
	return errors.New("quarantine app: supported only on macOS with cgo enabled")
}
