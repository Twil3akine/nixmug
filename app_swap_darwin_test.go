//go:build darwin && cgo

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSwapAppBundlesExchangesAndReversesDummyBundles(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "Nani.app")
	stage := filepath.Join(root, ".nixmug-restore-test", "Nani.app")
	if err := os.MkdirAll(filepath.Dir(stage), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(path, "fixture.txt"), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(path, "fixture.txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	write(target, "installed")
	write(stage, "verified-stage")
	if err := swapAppBundles(stage, target); err != nil {
		t.Fatal(err)
	}
	if read(target) != "verified-stage" || read(stage) != "installed" {
		t.Fatal("RENAME_SWAP did not exchange the dummy bundles")
	}
	if err := swapAppBundles(stage, target); err != nil {
		t.Fatalf("reverse swap: %v", err)
	}
	if read(target) != "installed" || read(stage) != "verified-stage" {
		t.Fatal("reverse swap did not restore original bundles")
	}
	missing := filepath.Join(root, "missing.app")
	if err := swapAppBundles(missing, target); err == nil {
		t.Fatal("swap with a missing source unexpectedly succeeded")
	} else if errors.Is(err, os.ErrNotExist) == false {
		t.Fatalf("missing source error=%v", err)
	}
	if read(target) != "installed" || read(stage) != "verified-stage" {
		t.Fatal("rejected swap changed an existing bundle")
	}
}
