package nix

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSetupStopsOnIncompleteRecordEvenWithNixOnPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, ".cache"))
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "nix"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	path, err := nixInstallCheckpointPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{
		`{"version":"1","sha256":"test","phase":"installer_started"}`,
		`{"version":"1","sha256":"test","phase":"verification_failed"}`,
		`{"version":`,
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Ensure(); err == nil || !strings.Contains(err.Error(), nixRecoveryURL) {
			t.Errorf("setup ignored checkpoint %q: %v", data, err)
		}
		if err := Require(); err == nil || !strings.Contains(err.Error(), nixRecoveryURL) {
			t.Errorf("mutation ignored checkpoint %q: %v", data, err)
		}
		if current, err := os.ReadFile(path); err != nil || string(current) != data {
			t.Fatalf("checkpoint changed: %q %v", current, err)
		}
	}
	if err := clearNixInstallCheckpoint(); err != nil {
		t.Fatal(err)
	}
	if err := Require(); err != nil {
		t.Fatal(err)
	}
}

func TestSetupCannotClaimAnActiveInstallerRecord(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, ".cache"))
	c := nixInstallCheckpoint{Version: nixInstallerVersion, SHA256: nixInstallerSHA256, Phase: "installer_started"}
	if err := writeNixInstallCheckpoint(c); err != nil {
		t.Fatal(err)
	}
	c.Phase = "download_pending"
	if err := writeNixInstallCheckpoint(c); !os.IsExist(err) {
		t.Fatalf("second installer replaced the first checkpoint: %v", err)
	}
	if got, err := readNixInstallCheckpoint(); err != nil || got == nil || got.Phase != "installer_started" {
		t.Fatalf("unexpected checkpoint: %+v %v", got, err)
	}
}

func TestDownloadAndVerifyInstallerChecksSHA256(t *testing.T) {
	contents := []byte("test installer payload")
	hash := sha256.Sum256(contents)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(contents)
	}))
	defer server.Close()
	client := server.Client()
	path := filepath.Join(t.TempDir(), "installer")
	if err := downloadAndVerifyInstaller(path, server.URL, hex.EncodeToString(hash[:]), client); err != nil {
		t.Fatalf("valid payload rejected: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != string(contents) {
		t.Fatalf("downloaded payload = %q, %v", data, err)
	}
	if err := downloadAndVerifyInstaller(filepath.Join(t.TempDir(), "bad"), server.URL, strings.Repeat("0", 64), client); err == nil {
		t.Fatal("payload with the wrong hash was accepted")
	}
	if err := downloadAndVerifyInstaller(filepath.Join(t.TempDir(), "plain"), "http://example.invalid/installer", hex.EncodeToString(hash[:]), client); err == nil {
		t.Fatal("non-HTTPS source was accepted")
	}
}

func TestInstallNixAfterConsentRefusalDoesNotStartInstaller(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("installer flow is limited to Apple Silicon macOS")
	}
	t.Setenv("HOME", t.TempDir())
	called := false
	oldDownload, oldRunner := officialInstallerDownload, nixInstallerRunner
	officialInstallerDownload = func(string) error { called = true; return nil }
	nixInstallerRunner = func(string) error { called = true; return nil }
	t.Cleanup(func() { officialInstallerDownload, nixInstallerRunner = oldDownload, oldRunner })
	if err := installNixAfterConsent(strings.NewReader("no\n"), &strings.Builder{}); err == nil {
		t.Fatal("refusal was accepted")
	}
	if called {
		t.Fatal("installer path ran after refusal")
	}
	if checkpoint, err := readNixInstallCheckpoint(); err != nil || checkpoint != nil {
		t.Fatalf("refusal wrote a checkpoint: %#v, %v", checkpoint, err)
	}
}

func TestInstallNixAfterConsentKeepsFailureCheckpointAndBlocksRetry(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("installer flow is limited to Apple Silicon macOS")
	}
	t.Setenv("HOME", t.TempDir())
	oldDownload, oldRunner := officialInstallerDownload, nixInstallerRunner
	defer func() { officialInstallerDownload, nixInstallerRunner = oldDownload, oldRunner }()
	called := 0
	officialInstallerDownload = func(path string) error { called++; return os.WriteFile(path, []byte("fake"), 0o700) }
	nixInstallerRunner = func(string) error { called++; return errors.New("interrupted") }
	if err := installNixAfterConsent(strings.NewReader("yes\n"), &strings.Builder{}); err == nil {
		t.Fatal("interrupted installer reported success")
	}
	checkpoint, err := readNixInstallCheckpoint()
	if err != nil || checkpoint == nil || checkpoint.Phase != "installer_started" {
		t.Fatalf("interruption checkpoint = %#v, %v", checkpoint, err)
	}
	previousCalls := called
	err = installNixAfterConsent(strings.NewReader("yes\n"), &strings.Builder{})
	if err == nil || called != previousCalls {
		t.Fatalf("retry was not blocked: err=%v calls=%d", err, called)
	}
}
