//go:build !darwin || !cgo

package macos

import "errors"

// SwapBundles reports that atomic bundle exchange is unavailable.
func SwapBundles(string, string) error {
	return errors.New("safe app replacement requires macOS cgo and same-volume RENAME_SWAP support")
}
