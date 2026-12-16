// Package macos isolates native macOS operations and their non-cgo fallbacks.
package macos

// RunningCode holds the identity of a running app when Found is true.
type RunningCode struct {
	Found          bool
	PID            int
	BundlePath     string
	ExecutablePath string
	Identifier     string
	CDHash         string
}
