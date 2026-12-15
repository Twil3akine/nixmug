package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyLockUpgradesOnlyOnSuccessfulSaveAndKeepsMigration(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, ".local", "share", stateDirName)
	binDir := filepath.Join(root, ".local", binDirName)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	paths := userPaths{Home: root, StateDir: stateDir, LockFile: filepath.Join(stateDir, "nixmug.lock"), LockPath: filepath.Join(stateDir, "lock"), BinDir: binDir}
	record := packageRecord{
		Revision: revOne, Root: "codex-" + revOne, Output: filepath.Join(root, "store", "codex"), Commands: []string{"codex"},
		Migration: &npmMigrationBackup{
			Path: filepath.Join(root, "npm", "bin", "codex"), Target: "../lib/node_modules/@openai/codex/bin/codex",
			ResolvedTarget: filepath.Join(root, "npm", "lib", "node_modules", "@openai", "codex", "bin", "codex"),
			Package:        "@openai/codex", Version: "1.2.3",
		},
	}
	legacy, err := json.Marshal(lockState{Version: legacyLockVersion, Packages: map[string]packageRecord{"codex": record}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.LockFile, legacy, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := loadState(paths)
	if err != nil {
		t.Fatalf("load legacy lock: %v", err)
	}
	if loaded.Version != legacyLockVersion || loaded.Packages["codex"].Migration == nil {
		t.Fatalf("legacy lock did not remain readable: %#v", loaded)
	}
	before, err := os.ReadFile(paths.LockFile)
	if err != nil || string(before) != string(legacy) {
		t.Fatalf("read changed legacy lock: %v", err)
	}

	updated := cloneState(loaded)
	updated.Packages["codex"] = packageRecord{
		Revision: revTwo, Root: "codex-" + revTwo, Output: filepath.Join(root, "store", "codex-new"), Commands: []string{"codex"},
		Attribute: "nodejs_22", VersionSpec: "@22", ResolvedVersion: "22.24.0", MainProgram: "node",
		Migration: updated.Packages["codex"].Migration,
	}
	if err := saveState(paths, updated); err != nil {
		t.Fatalf("save migrated lock: %v", err)
	}
	saved, err := loadState(paths)
	if err != nil {
		t.Fatalf("load upgraded lock: %v", err)
	}
	got := saved.Packages["codex"]
	if saved.Version != lockVersion || got.Migration == nil || got.Migration.Path != record.Migration.Path || got.Attribute != "nodejs_22" || got.VersionSpec != "@22" || got.ResolvedVersion != "22.24.0" || got.MainProgram != "node" {
		t.Fatalf("saved lock lost metadata: version=%d record=%#v", saved.Version, got)
	}
}

func TestLockVersionsRejectUnsupportedOldAndFuture(t *testing.T) {
	for _, version := range []int{0, lockVersion + 1} {
		if supportedLockVersion(version) {
			t.Errorf("supportedLockVersion(%d) = true", version)
		}
	}
	if supportedLockVersion(legacyLockVersion) != true || supportedLockVersion(lockVersion) != true {
		t.Fatal("current and legacy locks must be accepted")
	}
	if !supportedLockVersion(previousLockVersion) {
		t.Fatal("immediately previous lock format must remain readable")
	}
}

func TestCurrentLockRejectsUnknownFieldsButPreviousLockRemainsReadable(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, ".local", "share", stateDirName)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	paths := userPaths{Home: root, StateDir: stateDir, LockFile: filepath.Join(stateDir, "nixmug.lock")}
	tests := []struct {
		name    string
		data    string
		wantErr bool
	}{
		{name: "previous root field", data: `{"version":2,"packages":{},"future_field":true}`},
		{name: "current root field", data: `{"version":3,"packages":{},"future_field":true}`, wantErr: true},
		{name: "current record field", data: `{"version":3,"packages":{"tool":{"revision":"` + revOne + `","root":"tool-` + revOne + `","output":"/nix/store/tool","commands":["tool"],"future_field":true}}}`, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data := []byte(test.data)
			if err := os.WriteFile(paths.LockFile, data, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := loadState(paths)
			if (err != nil) != test.wantErr {
				t.Errorf("load error = %v, wantErr=%t", err, test.wantErr)
			}
		})
	}
}
