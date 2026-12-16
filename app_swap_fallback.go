//go:build !darwin || !cgo

package main

import "errors"

func swapAppBundles(string, string) error {
	return errors.New("safe app replacement requires macOS cgo and same-volume RENAME_SWAP support")
}
