package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocateNixBinaryFindsUserProfileOutsidePATH(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	profileBin := filepath.Join(home, ".nix-profile", "bin")
	if err := os.MkdirAll(profileBin, 0o700); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(profileBin, "nix")
	if err := os.WriteFile(want, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	got, err := locateNixBinary()
	if err != nil || got != want {
		t.Fatalf("locateNixBinary() = %q, %v; want %q", got, err, want)
	}
}

func TestNixProcessEnvironmentEnablesFeaturesWithoutChangingParent(t *testing.T) {
	parent := []string{"PATH=/bin", "NIX_CONFIG=keep-derivations = true"}
	got := nixProcessEnvironment(parent)
	if len(parent) != 2 || parent[1] != "NIX_CONFIG=keep-derivations = true" {
		t.Fatalf("input environment was modified: %#v", parent)
	}
	var config string
	for _, entry := range got {
		if strings.HasPrefix(entry, "NIX_CONFIG=") {
			config = strings.TrimPrefix(entry, "NIX_CONFIG=")
		}
	}
	if !strings.Contains(config, "keep-derivations = true") || !strings.Contains(config, "extra-experimental-features = nix-command flakes") {
		t.Fatalf("NIX_CONFIG does not preserve and append process-only features: %q", config)
	}
}

func TestNixInstallConsentRequiresExplicitYesAndNewline(t *testing.T) {
	for _, input := range []string{"no\n", "", "yes"} {
		var output bytes.Buffer
		err := confirmNixInstall(strings.NewReader(input), &output)
		if err == nil {
			t.Errorf("confirmNixInstall(%q) unexpectedly accepted", input)
		}
		if !strings.Contains(output.String(), "/nix") || !strings.Contains(output.String(), "Administrator authentication") {
			t.Errorf("preview omitted system changes: %q", output.String())
		}
	}
	var output bytes.Buffer
	if err := confirmNixInstall(strings.NewReader("yes\n"), &output); err != nil {
		t.Fatalf("confirmNixInstall(yes) = %v", err)
	}
}
