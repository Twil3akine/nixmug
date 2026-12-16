package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nixmug/internal/testfixture"
)

func TestStorePathHelpersIgnoreDocumentationOutputs(t *testing.T) {
	if got := isDocumentationStoreOutput("/nix/store/01234567890123456789012345678901-ripgrep-14.1.0-man"); !got {
		t.Fatal("man output was not recognized")
	}
	if got := isDocumentationStoreOutput("/nix/store/01234567890123456789012345678901-ripgrep-14.1.0-bin"); got {
		t.Fatal("bin output was treated as documentation")
	}
	name, version := storeNameVersion("/nix/store/01234567890123456789012345678901-codex-0.177.4")
	if name != "codex" || version != "0.177.4" {
		t.Fatalf("storeNameVersion = %q, %q", name, version)
	}
	name, version = storeNameVersion("/nix/store/01234567890123456789012345678901-jq-1.8.2-bin")
	if name != "jq" || version != "1.8.2" {
		t.Fatalf("bin storeNameVersion = %q, %q", name, version)
	}
	name, version = storeNameVersion("/nix/store/01234567890123456789012345678901-minecraft-launcher-2.1.3-1")
	if name != "minecraft-launcher" || version != "2.1.3-1" {
		t.Fatalf("version with build suffix = %q, %q", name, version)
	}
	name, version = storeNameVersion("/nix/store/01234567890123456789012345678901-nodejs-slim-24.22.3-npm")
	if name != "nodejs-slim" || version != "24.22.3" {
		t.Fatalf("npm output = %q, %q", name, version)
	}
}

func TestSplitCommandOutputsKeepTheSamePrimaryPath(t *testing.T) {
	node := "/nix/store/33333333333333333333333333333333-nodejs-slim-24.22.3"
	npm := "/nix/store/22222222222222222222222222222222-nodejs-slim-24.22.3-npm"
	corepack := "/nix/store/11111111111111111111111111111111-nodejs-slim-24.22.3-corepack"
	commands := map[string][]string{node: {"node"}, npm: {"npm", "npx"}, corepack: {"corepack"}}
	for _, order := range [][]string{{node, npm, corepack}, {npm, node, corepack}, {corepack, npm, node}} {
		it := inventoryItem{Path: "/nix/store/00000000000000000000000000000000-nodejs-slim-24.22.3"}
		for _, path := range order {
			it.addNixCommands(path, commands[path])
		}
		if it.Path != node || it.Kind != "cli" || strings.Join(it.Commands, " ") != "corepack node npm npx" {
			t.Fatalf("order %v: %#v", order, it)
		}
	}
}

func TestCollectNixInventoryReadsManifestAndDeduplicatesStorePaths(t *testing.T) {
	home := t.TempDir()
	useEmptyNixStore(t)
	profile := filepath.Join(home, ".nix-profile")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	store := "/nix/store/01234567890123456789012345678901-codex-0.177.4"
	storeBin := "/nix/store/11234567890123456789012345678901-codex-0.177.4-bin"
	manifest := nixProfileManifest{Version: 3, Elements: map[string]struct {
		Active      bool     `json:"active"`
		AttrPath    string   `json:"attrPath"`
		OriginalURL string   `json:"originalUrl"`
		StorePaths  []string `json:"storePaths"`
	}{
		"codex": {Active: true, AttrPath: "legacyPackages.aarch64-darwin.codex", OriginalURL: "github:NixOS/nixpkgs/master", StorePaths: []string{store, storeBin, store + "-man"}},
	}}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "manifest.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	paths := userPaths{Home: home}
	items, warnings := collectNixInventory(context.Background(), paths, lockState{Packages: map[string]packageRecord{}})
	var found []inventoryItem
	for _, item := range items {
		if item.Path == store {
			found = append(found, item)
		}
		if strings.HasSuffix(item.Path, "-man") {
			t.Fatalf("documentation output counted: %#v", item)
		}
	}
	if len(found) != 1 {
		t.Fatalf("store path count=%d, items=%#v, warnings=%v", len(found), items, warnings)
	}
	if found[0].Name != "codex" || found[0].Version != "0.177.4" || found[0].Source != "nix-profile" || found[0].nixAttr != "codex" || found[0].nixRef != "master" || found[0].Kind != "package" {
		t.Fatalf("profile item=%#v", found[0])
	}
}

func TestHomeManagerAggregatorIsNotAnInventoryPackage(t *testing.T) {
	if !isHomeManagerProfileOutput("/nix/store/01234567890123456789012345678901-home-manager-path") {
		t.Fatal("Home Manager aggregate path was not recognized")
	}
}

func TestCollectFlakePinsReportsActiveAndRecordedRevisions(t *testing.T) {
	home := t.TempDir()
	configDir := filepath.Join(home, ".config", "nix")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	lockedNixpkgs := "0123456789abcdef0123456789abcdef01234567"
	activeNixpkgs := "1123456789abcdef0123456789abcdef01234567"
	lockedDarwin := "2123456789abcdef0123456789abcdef01234567"
	activeDarwin := "3123456789abcdef0123456789abcdef01234567"
	lock := `{"root":"root","nodes":{"root":{"inputs":{"nixpkgs":"nixpkgs","nix-darwin":"nix-darwin"}},"nixpkgs":{"locked":{"type":"github","owner":"NixOS","repo":"nixpkgs","rev":"` + lockedNixpkgs + `"}},"nix-darwin":{"locked":{"type":"github","owner":"nix-darwin","repo":"nix-darwin","rev":"` + lockedDarwin + `"}}}}`
	if err := os.WriteFile(filepath.Join(configDir, "flake.lock"), []byte(lock), 0o600); err != nil {
		t.Fatal(err)
	}
	activeFile := filepath.Join(home, "darwin-version.json")
	if err := os.WriteFile(activeFile, []byte(`{"nixpkgsRevision":"`+activeNixpkgs+`","darwinRevision":"`+activeDarwin+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	previous := activeDarwinVersionPath
	activeDarwinVersionPath = activeFile
	t.Cleanup(func() { activeDarwinVersionPath = previous })
	var items []inventoryItem
	var warnings []string
	collectFlakePins(userPaths{Home: home}, &items, &warnings)
	if len(warnings) != 0 || len(items) != 2 {
		t.Fatalf("items=%#v warnings=%v", items, warnings)
	}
	for _, item := range items {
		if !item.Changed || item.Status != "changed" || item.Recorded == item.Version || item.Next == "" || !strings.Contains(item.Next, "not yet reflected") {
			t.Fatalf("flake drift was not represented as active vs locked: %#v", item)
		}
	}
}

func TestCollectNixInventoryIncludesManagedRecordsAndExactPins(t *testing.T) {
	home := t.TempDir()
	useEmptyNixStore(t)
	revision := "0123456789abcdef0123456789abcdef01234567"
	path := "/nix/store/01234567890123456789012345678901-nodejs-22.12.0"
	managed := lockState{Packages: map[string]packageRecord{
		"nodejs": {Revision: revision, Root: "nodejs-" + revision, Output: path, Commands: []string{"node"}, Attribute: "nodejs_22", VersionSpec: "@22.1.0", ResolvedVersion: "22.1.0"},
	}}
	items, _ := collectNixInventory(context.Background(), userPaths{Home: home}, managed)
	for _, item := range items {
		if item.Source == "nixmug" {
			if item.Name != "nodejs" || item.Status != "pinned" || item.Recorded != "22.1.0" || item.nixAttr != "nodejs_22" {
				t.Fatalf("managed exact pin=%#v", item)
			}
			return
		}
	}
	t.Fatalf("managed package missing: %#v", items)
}

func useEmptyNixStore(t *testing.T) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	testfixture.WriteExecutable(t, filepath.Join(bin, "nix-store"), "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", bin)
}

func TestCheckNixInventoryBatchesByPublicBranchAndHonorsPins(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(root, "calls")
	testfixture.WriteExecutable(t, filepath.Join(bin, "nix"), `#!/bin/sh
printf '%s\n' "$*" >> '`+log+`'
case "$*" in
  *github:NixOS/nixpkgs/master*) printf '%s\n' '{"codex":"0.178.0"}' ;;
  *github:NixOS/nixpkgs/nixpkgs-unstable*) printf '%s\n' '{"ripgrep":"16.1.0","nodejs_22":"23.0.0"}' ;;
  *) exit 3 ;;
esac
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", root)
	items := []inventoryItem{
		{Name: "codex", Kind: "cli", Source: "nix-profile", Version: "0.177.4", Status: "unknown", nixAttr: "codex", nixRef: "master"},
		{Name: "ripgrep", Kind: "cli", Source: "home-manager", Version: "16.0.0", Status: "unknown", nixAttr: "ripgrep", nixRef: "nixpkgs-unstable"},
		{Name: "nodejs", Kind: "cli", Source: "nixmug", Version: "22.12.0", Status: "unknown", nixAttr: "nodejs_22", nixRef: "nixpkgs-unstable", major: "22"},
		{Name: "fixed", Kind: "cli", Source: "nixmug", Version: "1.0.0", Status: "pinned", nixAttr: "fixed", nixRef: "nixpkgs-unstable"},
		{Name: "app", Kind: "app", Source: "nixmug", Version: "1.0.0", Status: "unknown", BundleID: "org.example.app", nixAttr: "app", nixRef: "nixpkgs-unstable"},
	}
	warnings := checkNixInventory(context.Background(), items)
	if len(warnings) != 0 {
		t.Fatalf("warnings=%v", warnings)
	}
	if items[0].Status != "available" || items[0].Latest != "0.178.0" || items[1].Status != "available" || items[1].Latest != "16.1.0" {
		t.Fatalf("updated items=%#v", items[:2])
	}
	if items[2].Status != "pinned" || items[2].Latest != "" || items[3].Status != "pinned" || items[4].Latest != "" {
		t.Fatalf("pin/app filtering failed: %#v", items[2:])
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if calls := strings.Count(string(data), "eval --refresh --json --apply"); calls != 2 {
		t.Fatalf("eval calls=%d: %s", calls, data)
	}
}

func TestInventoryRespectsPublishedNamesSharingAStoreOutput(t *testing.T) {
	home := t.TempDir()
	store := "/nix/store/01234567890123456789012345678901-nodejs-22.1.0"
	managed := lockState{Packages: map[string]packageRecord{
		"node22":  {Output: store, Attribute: "nodejs_22", PackageName: "nodejs", Alias: "node22", Commands: []string{"node22"}, VersionSpec: "@22", ResolvedVersion: "22.1.0"},
		"oldnode": {Output: store, Attribute: "nodejs_22", PackageName: "nodejs", Alias: "oldnode", Commands: []string{"oldnode"}, VersionSpec: "@22.1.0", ResolvedVersion: "22.1.0"},
		"demo":    {Output: "/nix/store/11234567890123456789012345678901-demo-1.0.0", NixpkgsRef: "master", Commands: []string{"demo"}},
	}}
	items, _ := collectNixInventory(context.Background(), userPaths{Home: home}, managed)
	seen := 0
	for _, it := range items {
		if it.Source != "nixmug" {
			continue
		}
		seen++
		if len(it.Commands) != 1 || it.Commands[0] != it.Name || it.Name == "demo" && it.nixRef != "master" ||
			it.Name == "oldnode" && it.Status != "pinned" || it.Name == "node22" && it.major != "22" {
			t.Fatalf("name or pin mismatch: %+v", it)
		}
	}
	if seen != 3 {
		t.Fatalf("alias count: %d", seen)
	}
}

func TestCheckNixInventoryExpiredContextLeavesResultsUnknown(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	items := []inventoryItem{{Name: "ripgrep", Kind: "cli", Source: "nix-profile", Version: "16.0", Status: "unknown", nixAttr: "ripgrep", nixRef: "nixpkgs-unstable"}}
	warnings := checkNixInventory(ctx, items)
	if items[0].Status != "unknown" || len(warnings) == 0 {
		t.Fatalf("expired context status=%q warnings=%v", items[0].Status, warnings)
	}
}

func TestCheckNixInventoryCommandTimeoutIsPartialAndNonfatal(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	testfixture.WriteExecutable(t, filepath.Join(bin, "nix"), "#!/bin/sh\nexec /bin/sleep 2\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", root)
	previous := nixCheckTimeout
	nixCheckTimeout = 100 * time.Millisecond
	t.Cleanup(func() { nixCheckTimeout = previous })
	items := []inventoryItem{{Name: "ripgrep", Kind: "cli", Source: "nix-profile", Version: "16.0.0", Status: "unknown", nixAttr: "ripgrep", nixRef: "nixpkgs-unstable"}}
	warnings := checkNixInventory(context.Background(), items)
	if items[0].Status != "unknown" || len(warnings) == 0 || !strings.Contains(strings.Join(warnings, " "), "timed out") {
		t.Fatalf("timeout status=%q warnings=%v", items[0].Status, warnings)
	}
}

func TestProfileCommandRecognizesExactWrappedTarget(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	target := filepath.Join(dir, "other-output")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("cli"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(bin, "example")); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	state := lockState{Packages: map[string]packageRecord{"wrapper": {Output: dir, Commands: []string{"example"}}}}
	if got := profileCommandOutput(state, "example", resolved, "other"); got != dir {
		t.Fatalf("unexpected owner for the same file: %s", got)
	}
	if got := profileCommandOutput(state, "example", resolved+"-old", "other"); got != "other" {
		t.Fatal("merged a different executable")
	}
}
