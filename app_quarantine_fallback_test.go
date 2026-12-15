//go:build !darwin || !cgo

package main

import "testing"

func TestQuarantineAppUnavailable(t *testing.T) {
	if err := quarantineApp("/tmp/not-touched", "https://example.invalid/download"); err == nil {
		t.Fatal("expected unsupported-platform error")
	}
}
