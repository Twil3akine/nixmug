//go:build darwin && cgo

package macos

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestQuarantineAppRequiresArguments(t *testing.T) {
	if err := Quarantine("", "https://example.invalid/download"); err == nil {
		t.Fatal("expected missing path error")
	}
}

func TestQuarantineAppOnTemporaryFile(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS quarantine API")
	}
	path := filepath.Join(t.TempDir(), "sample.app")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "dummy"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Quarantine(path, "https://example.invalid/download"); err != nil {
		t.Fatal(err)
	}
	value, err := readQuarantine(path)
	if err != nil || value == "" {
		t.Fatalf("quarantine attribute missing: value=%q err=%v", value, err)
	}
}
