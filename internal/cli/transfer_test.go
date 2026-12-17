package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/backup"
	"nixmug/internal/macos"
)

func TestPortableLockFreezesLocalSourcesAndDropsMachineState(t *testing.T) {
	const output = "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-tool-1"
	record := packageRecord{Source: "path:/Users/old/private#tool", Revision: storeID(output), Output: output, Root: "tool-" + storeID(output) + "-sync-7", Commands: []string{"tool"}}
	a := packageRecord{Revision: revOne, Output: output, Root: "alpha-" + revOne, Commands: []string{"alpha"}, Migration: &npmMigrationBackup{Path: "/Users/old/alpha"}, Previous: &packageVersionRecord{Root: "old"}}
	state := lockState{Version: lockVersion, Packages: map[string]packageRecord{"tool": record, "alpha": a}}
	portable, pinned, err := portableState(state)
	if err != nil || len(pinned) != 1 || portable.Packages["tool"].Source != output || portable.Packages["alpha"].Migration != nil || portable.Packages["alpha"].Previous != nil {
		t.Fatalf("non-portable state: %+v %v", portable, err)
	}
	config, err := transferConfig(portable, nil, false)
	if err != nil || bytes.Contains(config, []byte("/Users/")) || state.Packages["tool"].Source != record.Source || state.Packages["alpha"].Previous == nil {
		t.Fatalf("leaked path or changed live record: %s %v", config, err)
	}
}

func TestLockOnlyTransferChecksIntegrityAndRefusesOverwrite(t *testing.T) {
	h := newMugHarness(t)
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "new folder")
	if err := exportTransfer(paths, out, true, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		t.Fatal("wrote preview")
	}
	if !macos.HasExclusiveRename {
		if err := exportTransfer(paths, out, false, true); err == nil || !strings.Contains(err.Error(), "cgo enabled") {
			t.Fatalf("expected an unsupported export: %v", err)
		}
		for _, path := range []string{out, paths.LockPath} {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatalf("unsupported export wrote %s", path)
			}
		}
		return
	}
	if err := exportTransfer(paths, out, false, true); err != nil {
		t.Fatal(err)
	}
	if err := exportTransfer(paths, out, false, true); err == nil {
		t.Fatal("overwrote an export")
	}
	if err := restoreTransfer(paths, out, false, false, strings.Repeat("0", 64)); err == nil || !strings.Contains(err.Error(), "digest") {
		t.Fatal("trusted an unverified transfer")
	}
	if err := restoreTransfer(paths, out, true, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(h.stateFile); !os.IsNotExist(err) {
		t.Fatal("preview wrote lock")
	}
	if err := restoreTransfer(paths, out, false, false, ""); err != nil {
		t.Fatal(err)
	}
	if err := restoreTransfer(paths, out, true, false, ""); err == nil {
		t.Fatal("accepted existing state")
	}
	if err := os.WriteFile(filepath.Join(out, "config.toml"), []byte("[providers]"), 0600); err != nil {
		t.Fatal(err)
	}
	var tr transfer
	if err := tr.load(out, ""); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("modified config accepted: %v", err)
	}
}

func TestTransferSignatureLifetime(t *testing.T) {
	if !needsTransferSignature("", []string{"nixmug-transfer-123:signature"}) ||
		needsTransferSignature("", []string{"nixmug-transfer-123:signature", "cache.nixos.org-1:signature"}) ||
		needsTransferSignature("fixed:r:sha256:example", nil) {
		t.Fatal("incorrect signing decision on a second move")
	}
	if validTransferKey("nixmug-transfer-123:broken") || validTransferKey("other:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=") {
		t.Fatal("accepted malformed transfer key")
	}
}

func TestTransferChecksMediaAndRejectsRedirects(t *testing.T) {
	root, stage := t.TempDir(), t.TempDir()
	src, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("saved bytes")
	media := transferMedia{Archives: []transferArchive{{File: "example.pkg", Hash: digestBytes(data), Bytes: int64(len(data))}}}
	path := filepath.Join(src, "example.pkg")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := media.unpack(src, stage); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := media.unpack(src, ""); err == nil {
		t.Fatal("modified package verified")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(stage, "example.pkg"), path); err != nil {
		t.Fatal(err)
	}
	if err := media.unpack(src, ""); err == nil {
		t.Fatal("accepted archive link")
	}
	media = transferMedia{Copies: []backup.Generation{{Name: "app", Items: []backup.Item{{Path: "../escape", Kind: "file", Hash: fmt.Sprintf("%064x", 1)}}}}}
	if err := media.unpack(src, stage); err == nil {
		t.Fatal("accepted traversal")
	}
}

func TestTransferAppSelectionExcludesInstallersAndLooseFiles(t *testing.T) {
	archive := func(name string) transferArchive {
		return transferArchive{File: name, Hash: strings.Repeat("a", 64), Bytes: 1}
	}
	media := transferMedia{
		Archives: []transferArchive{archive("first.dmg"), archive("second.zip"), archive("third.pkg")},
		Copies: []backup.Generation{{Name: "local", Items: []backup.Item{
			{Kind: "bundle", Path: "Home/Applications/Local.app"}, {Kind: "link", Path: ".local/bin/helper"},
		}}},
	}
	apps, err := media.applications("/private/recovery")
	if err != nil || len(apps) != 3 || apps["first"].archive == nil || apps["second"].archive == nil ||
		apps["local"].source != "/private/recovery/local/Home/Applications/Local.app" {
		t.Fatalf("unexpected selection: %v %v", apps, err)
	}
	media.Copies[0].Name = "second"
	if _, err := media.applications("/private/recovery"); err == nil {
		t.Fatal("accepted an ambiguous selection")
	}
	media.Copies[0].Name = "local"
	media.Copies[0].Items[0].Path = "Applications/../Other/Local.app"
	if _, err := media.applications("/private/recovery"); err == nil {
		t.Fatal("accepted a redirected app")
	}
}
