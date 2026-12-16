//go:build !darwin || !cgo

package macos

import "errors"

// RunningAppCode reports that native code inspection is unavailable.
func RunningAppCode(string) (RunningCode, error) {
	return RunningCode{}, errors.New("running app code lookup requires macOS with cgo")
}
