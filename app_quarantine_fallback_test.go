//go:build !darwin || !cgo

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestQuarantineAppUnavailable(t *testing.T) {
	if err := quarantineApp("/tmp/not-touched", "https://example.invalid/download"); err == nil {
		t.Fatal("expected unsupported-platform error")
	}
}

func TestPublishAppNoReplaceUnavailableWithoutCGO(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source.app")
	target := filepath.Join(root, "target.app")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "marker"), []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "marker"), []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishAppNoReplace(source, target); err == nil {
		t.Fatal("expected safe unsupported error")
	}
	for path, want := range map[string]string{source: "source", target: "existing"} {
		got, err := os.ReadFile(filepath.Join(path, "marker"))
		if err != nil || string(got) != want {
			t.Fatalf("fallback changed %s: got %q, err=%v", path, got, err)
		}
	}
}
