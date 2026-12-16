package cli

import (
	"os"
	"path/filepath"
	"testing"
)

const testNixStoreHash = "0123456789abcdfghijklmnpqrsvwxyz"

func executableCandidate(t *testing.T, path string) pathCandidate {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		t.Fatal(err)
	}
	return pathCandidate{path: path, resolvedPath: resolved, state: pathCandidateExecutable, sameAs: -1, selected: true, fileInfo: info}
}

func writeAttributionExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestInspectPathCandidateNixMugUsesOutputVersionNotRevision(t *testing.T) {
	home := t.TempDir()
	paths := userPaths{Home: home, StateDir: filepath.Join(home, ".local", "share", "nixmug"), BinDir: filepath.Join(home, ".local", "bin")}
	output := filepath.Join(t.TempDir(), "nix", "store", testNixStoreHash+"-ripgrep-14.1.0")
	target := filepath.Join(output, "bin", "rg")
	writeAttributionExecutable(t, target)
	if err := os.MkdirAll(paths.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(paths.StateDir, "ripgrep")
	if err := os.Symlink(output, root); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(paths.BinDir, 0o700); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(paths.BinDir, "rg")
	if err := os.Symlink(target, public); err != nil {
		t.Fatal(err)
	}
	state := lockState{Packages: map[string]packageRecord{
		"ripgrep": {Revision: "abcdef0123456789abcdef0123456789abcdef01", Root: "ripgrep", Output: output, Commands: []string{"rg"}},
	}}
	got := inspectPathCandidate(paths, state, executableCandidate(t, public))
	if got.Owner != ownerNixMug || got.Package != "ripgrep" || got.Version != "14.1.0" {
		t.Fatalf("metadata = %#v, want NixMug ripgrep 14.1.0", got)
	}
}

func TestNixMugForwardingLinkKeepsOwnerWithoutDuplicatingInventory(t *testing.T) {
	h := newMugHarness(t)
	installRipgrep(t, h, t.TempDir())
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	state, err := loadState(paths)
	if err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(h.home, ".npm-global", "bin")
	if err := os.MkdirAll(prefix, 0700); err != nil {
		t.Fatal(err)
	}
	forward := filepath.Join(prefix, "rg")
	if err := os.Symlink("../../.local/bin/rg", forward); err != nil {
		t.Fatal(err)
	}
	meta := inspectPathCandidate(paths, state, executableCandidate(t, forward))
	if meta.Owner != ownerNixMug || meta.Package != "ripgrep" {
		t.Errorf("missing owner for forwarding link: %+v", meta)
	}
	managed := inventoryItem{Name: "ripgrep", Source: "nixmug", Commands: []string{"rg"}}
	for _, item := range appendUserTools(paths, []inventoryItem{managed}) {
		if item.Path == forward {
			t.Errorf("forwarding link created a second installation: %+v", item)
		}
	}
}

func TestInspectPathCandidateNixMugUnknownVersionWhenOutputIsAmbiguous(t *testing.T) {
	home := t.TempDir()
	paths := userPaths{Home: home, StateDir: filepath.Join(home, "state"), BinDir: filepath.Join(home, "bin")}
	output := filepath.Join(t.TempDir(), "nix", "store", testNixStoreHash+"-ripgrep-custom")
	target := filepath.Join(output, "bin", "rg")
	writeAttributionExecutable(t, target)
	if err := os.MkdirAll(paths.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(paths.BinDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(output, filepath.Join(paths.StateDir, "ripgrep")); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(paths.BinDir, "rg")
	if err := os.Symlink(target, public); err != nil {
		t.Fatal(err)
	}
	state := lockState{Packages: map[string]packageRecord{"ripgrep": {Root: "ripgrep", Output: output, Commands: []string{"rg"}}}}
	got := inspectPathCandidate(paths, state, executableCandidate(t, public))
	if got.Owner != ownerNixMug || got.Package != "ripgrep" || got.Version != "" {
		t.Fatalf("metadata = %#v, want known owner/package and unknown version", got)
	}
}

func TestInspectPathCandidateIdentifiesHomebrewCellar(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "opt", "homebrew", "Cellar", "ripgrep", "14.1.0", "bin", "rg")
	writeAttributionExecutable(t, executable)
	got := inspectPathCandidate(userPaths{}, lockState{}, executableCandidate(t, executable))
	if got.Owner != ownerHomebrew || got.Package != "ripgrep" || got.Version != "14.1.0" {
		t.Fatalf("metadata = %#v, want Homebrew ripgrep 14.1.0", got)
	}
}

func TestInspectPathCandidateNPMResolvesScopedManifestAndPrefix(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "npm-prefix")
	binDir := filepath.Join(prefix, "bin")
	packageRoot := filepath.Join(prefix, "lib", "node_modules", "@acme", "codex")
	executable := filepath.Join(packageRoot, "dist", "cli.js")
	writeAttributionExecutable(t, executable)
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := []byte(`{"name":"@acme/codex","version":"2.3.4","bin":{"codex":"./dist/cli.js"}}`)
	if err := os.WriteFile(filepath.Join(packageRoot, "package.json"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	command := filepath.Join(binDir, "codex")
	if err := os.Symlink(executable, command); err != nil {
		t.Fatal(err)
	}
	got := inspectPathCandidate(userPaths{}, lockState{}, executableCandidate(t, command))
	if got.Owner != ownerNPM || got.Package != "@acme/codex" || got.Version != "2.3.4" {
		t.Fatalf("metadata = %#v, want npm @acme/codex 2.3.4", got)
	}
}

func TestInspectPathCandidateNPMValidatesManifestAndCommandMapping(t *testing.T) {
	tests := []struct {
		name, manifest, command, packageDir string
	}{
		{"mismatched name", `{"name":"other","version":"1.2.3","bin":{"tool":"cli.js"}}`, "tool", "tool"},
		{"invalid package name", `{"name":"BadName","version":"1.2.3","bin":{"BadName":"cli.js"}}`, "BadName", "BadName"},
		{"invalid version", `{"name":"tool","version":"latest","bin":{"tool":"cli.js"}}`, "tool", "tool"},
		{"missing command mapping", `{"name":"tool","version":"1.2.3","bin":{"other":"cli.js"}}`, "tool", "tool"},
		{"bin escapes package", `{"name":"tool","version":"1.2.3","bin":{"tool":"../../outside.js"}}`, "tool", "tool"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			prefix := t.TempDir()
			root := filepath.Join(prefix, "lib", "node_modules", test.packageDir)
			executable := filepath.Join(root, "cli.js")
			writeAttributionExecutable(t, executable)
			if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(test.manifest), 0o600); err != nil {
				t.Fatal(err)
			}
			command := filepath.Join(prefix, "bin", test.command)
			if err := os.Symlink(executable, command); err != nil {
				t.Fatal(err)
			}
			got := inspectPathCandidate(userPaths{}, lockState{}, executableCandidate(t, command))
			if test.name == "invalid version" {
				if got.Owner != ownerNPM || got.Package != "tool" || got.Version != "" {
					t.Fatalf("metadata = %#v, want known npm package with unknown version", got)
				}
			} else if got.Owner != ownerUnknown || got.Version != "" {
				t.Fatalf("metadata = %#v, want unknown", got)
			}
		})
	}
}

func TestInspectPathCandidateNPMUsesEachCandidatePrefixAndValidatesBin(t *testing.T) {
	makeCandidate := func(prefix, version, target string) pathCandidate {
		t.Helper()
		root := filepath.Join(prefix, "lib", "node_modules", "tool")
		executable := filepath.Join(root, filepath.FromSlash(target))
		writeAttributionExecutable(t, executable)
		if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"tool","version":"`+version+`","bin":{"tool":"`+target+`"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		command := filepath.Join(prefix, "bin", "tool")
		if err := os.Symlink(executable, command); err != nil {
			t.Fatal(err)
		}
		return executableCandidate(t, command)
	}
	first := makeCandidate(filepath.Join(t.TempDir(), "prefix-a"), "1.0.0", "cli.js")
	second := makeCandidate(filepath.Join(t.TempDir(), "prefix-b"), "2.0.0", "bin/tool.js")
	for _, test := range []struct {
		candidate pathCandidate
		version   string
	}{{first, "1.0.0"}, {second, "2.0.0"}} {
		got := inspectPathCandidate(userPaths{}, lockState{}, test.candidate)
		if got.Owner != ownerNPM || got.Package != "tool" || got.Version != test.version {
			t.Errorf("candidate %q metadata = %#v, want npm tool %s", test.candidate.path, got, test.version)
		}
	}
	wrong := second
	wrong.path = filepath.Join(filepath.Dir(second.path), "other")
	got := inspectPathCandidate(userPaths{}, lockState{}, wrong)
	if got.Owner != ownerUnknown || got.Version != "" {
		t.Fatalf("candidate with mismatched bin command = %#v, want unknown", got)
	}

	root := filepath.Join(t.TempDir(), "lib", "node_modules", "wrapped")
	wrappedExecutable := filepath.Join(root, "cli.js")
	writeAttributionExecutable(t, wrappedExecutable)
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"wrapped","version":"1.0.0","bin":{"wrapped":"cli.js"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(root))), "bin", "wrapped")
	if err := os.MkdirAll(filepath.Dir(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	got = inspectPathCandidate(userPaths{}, lockState{}, executableCandidate(t, wrapper))
	if got.Owner != ownerUnknown || got.Version != "" {
		t.Fatalf("unresolved npm wrapper metadata = %#v, want unknown", got)
	}
}

func TestInspectPathCandidateNixProfileRequiresProfileAndStoreEvidence(t *testing.T) {
	home := t.TempDir()
	storeRoot := filepath.Join(t.TempDir(), "nix", "store", testNixStoreHash+"-tool-1.2.3")
	storeBin := filepath.Join(storeRoot, "bin")
	executable := filepath.Join(storeBin, "tool")
	writeAttributionExecutable(t, executable)
	if err := os.MkdirAll(filepath.Join(home, ".nix-profile"), 0o700); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(home, ".nix-profile", "bin", "tool")
	if err := os.Remove(filepath.Join(home, ".nix-profile")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(storeRoot, filepath.Join(home, ".nix-profile")); err != nil {
		t.Fatal(err)
	}
	got := inspectPathCandidate(userPaths{Home: home}, lockState{}, executableCandidate(t, public))
	if got.Owner != ownerNixProfile {
		t.Fatalf("metadata = %#v, want Nix profile", got)
	}
	unknown := executableCandidate(t, executable)
	got = inspectPathCandidate(userPaths{}, lockState{}, unknown)
	if got.Owner != ownerUnknown || got.Version != "" {
		t.Fatalf("direct store path metadata = %#v, want unknown owner/version", got)
	}

	hmRoot := filepath.Join(t.TempDir(), "nix", "store", testNixStoreHash+"-home-manager-path-1.0.0")
	hmExecutable := filepath.Join(hmRoot, "bin", "tool")
	writeAttributionExecutable(t, hmExecutable)
	if err := os.MkdirAll(filepath.Join(home, ".local", "state", "nix", "profiles"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(hmRoot, filepath.Join(home, ".local", "state", "nix", "profiles", "home-manager-path")); err != nil {
		t.Fatal(err)
	}
	hmPath := filepath.Join(home, ".local", "state", "nix", "profiles", "home-manager-path", "bin", "tool")
	got = inspectPathCandidate(userPaths{Home: home}, lockState{}, executableCandidate(t, hmPath))
	if got.Owner != ownerHomeManager {
		t.Fatalf("Home Manager profile metadata = %#v, want Home Manager", got)
	}
}

func TestInspectPathCandidateReadsNixStorePackageAndVersion(t *testing.T) {
	home := t.TempDir()
	store := filepath.Join(t.TempDir(), "nix", "store")
	profileRoot := filepath.Join(store, testNixStoreHash+"-profile")
	pkgRoot := filepath.Join(store, testNixStoreHash+"-ripgrep-16.0.0")
	writeAttributionExecutable(t, filepath.Join(profileRoot, "bin", "unused"))
	rg := filepath.Join(pkgRoot, "bin", "rg")
	writeAttributionExecutable(t, rg)
	if err := os.Symlink(profileRoot, filepath.Join(home, ".nix-profile")); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(home, ".nix-profile", "bin", "rg")
	if err := os.Symlink(rg, public); err != nil {
		t.Fatal(err)
	}
	got := inspectPathCandidate(userPaths{Home: home}, lockState{}, executableCandidate(t, public))
	if got.Owner != ownerNixProfile || got.Package != "ripgrep" || got.Version != "16.0.0" {
		t.Fatalf("metadata = %#v, want Nix profile ripgrep 16.0.0", got)
	}
}

func TestNixDarwinSystemProfileRequiresStoreEvidence(t *testing.T) {
	oldRoot := darwinSystemProfile
	t.Cleanup(func() { darwinSystemProfile = oldRoot })
	root := t.TempDir()
	darwinSystemProfile = filepath.Join(root, "run", "current-system", "sw")
	store := filepath.Join(root, "nix", "store")
	profile := filepath.Join(store, testNixStoreHash+"-system-path")
	rg := filepath.Join(store, testNixStoreHash+"-ripgrep-16.0.0", "bin", "rg")
	writeAttributionExecutable(t, rg)
	for _, dir := range []string{filepath.Join(profile, "bin"), filepath.Dir(darwinSystemProfile)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(rg, filepath.Join(profile, "bin", "rg")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(profile, darwinSystemProfile); err != nil {
		t.Fatal(err)
	}
	cmd := filepath.Join(darwinSystemProfile, "bin", "rg")
	got := inspectPathCandidate(userPaths{}, lockState{}, executableCandidate(t, cmd))
	if got.Owner != "nix-darwin" || got.Package != "ripgrep" || got.Version != "16.0.0" {
		t.Errorf("unexpected system profile metadata: %+v", got)
	}
	if err := os.Remove(darwinSystemProfile); err != nil {
		t.Fatal(err)
	}
	writeAttributionExecutable(t, cmd)
	if got := inspectPathCandidate(userPaths{}, lockState{}, executableCandidate(t, cmd)); got.Owner != ownerUnknown {
		t.Fatalf("ordinary directory labeled as nix-darwin: %+v", got)
	}
}

func TestNixDarwinProfileThroughHomeManager(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "nix", "store")
	hm := filepath.Join(store, testNixStoreHash+"-home-manager-path", "bin", "codex")
	profile := filepath.Join(store, testNixStoreHash+"-user-environment")
	profiles := filepath.Join(root, "etc", "profiles", "per-user")
	pkg := filepath.Join(store, testNixStoreHash+"-codex-0.175.0", "bin", "codex")
	writeAttributionExecutable(t, pkg)
	for _, dir := range []string{filepath.Dir(hm), filepath.Join(profile, "bin"), profiles} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, target := range map[string]string{
		hm:                                     pkg,
		filepath.Join(profile, "bin", "codex"): hm,
		filepath.Join(profiles, "test"):        profile,
	} {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	candidate := executableCandidate(t, filepath.Join(profiles, "test", "bin", "codex"))
	got := inspectPathCandidate(userPaths{}, lockState{}, candidate)
	if got.Owner != ownerHomeManager || got.Package != "codex" || got.Version != "0.175.0" {
		t.Fatalf("Home Manager origin not recognized: %#v", got)
	}
}

func TestInspectPathCandidateDoesNotConfuseProfileOutputsOrAppBundles(t *testing.T) {
	home := t.TempDir()
	store := filepath.Join(t.TempDir(), "nix", "store")
	profileRoot := filepath.Join(store, testNixStoreHash+"-home-manager-path")
	writeAttributionExecutable(t, filepath.Join(profileRoot, "bin", "wrapped"))
	codex := filepath.Join(store, testNixStoreHash+"-codex-0.175.0", "bin", "codex")
	writeAttributionExecutable(t, codex)
	if err := os.MkdirAll(filepath.Join(home, ".local", "state", "nix", "profiles"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(profileRoot, filepath.Join(home, ".local", "state", "nix", "profiles", "home-manager-path")); err != nil {
		t.Fatal(err)
	}
	profileCommand := filepath.Join(home, ".local", "state", "nix", "profiles", "home-manager-path", "bin", "wrapped")
	got := inspectPathCandidate(userPaths{Home: home}, lockState{}, executableCandidate(t, profileCommand))
	if got.Owner != ownerHomeManager || got.Package != "" || got.Version != "" {
		t.Fatalf("profile output metadata = %#v, want Home Manager with unknown package/version", got)
	}
	hmCodex := filepath.Join(home, ".local", "state", "nix", "profiles", "home-manager-path", "bin", "codex")
	if err := os.Symlink(codex, hmCodex); err != nil {
		t.Fatal(err)
	}
	got = inspectPathCandidate(userPaths{Home: home}, lockState{}, executableCandidate(t, hmCodex))
	if got.Owner != ownerHomeManager || got.Package != "codex" || got.Version != "0.175.0" {
		t.Fatalf("Home Manager package metadata = %#v, want codex 0.175.0", got)
	}

	appCommand := filepath.Join(profileRoot, "Applications", "Codex.app", "Contents", "Resources", "rg")
	writeAttributionExecutable(t, appCommand)
	appPublic := filepath.Join(home, ".local", "state", "nix", "profiles", "home-manager-path", "bin", "rg")
	if err := os.Symlink(appCommand, appPublic); err != nil {
		t.Fatal(err)
	}
	got = inspectPathCandidate(userPaths{Home: home}, lockState{}, executableCandidate(t, appPublic))
	if got.Owner != ownerHomeManager || got.Package != "" || got.Version != "" {
		t.Fatalf("app bundle command metadata = %#v, want owner only", got)
	}
}

func TestNixStorePackageVersionRequiresCanonicalUniqueName(t *testing.T) {
	for _, test := range []struct {
		name string
		want bool
	}{
		{testNixStoreHash + "-foo-bar-1.2.3", true},
		{"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee-ripgrep-16.0.0", false},
		{testNixStoreHash + "-foo-1.2.3-4.5.6", false},
	} {
		root := filepath.Join(t.TempDir(), "nix", "store", test.name)
		executable := filepath.Join(root, "bin", "cmd")
		writeAttributionExecutable(t, executable)
		_, ok := nixStoreExecutable(executable)
		if ok != test.want {
			t.Errorf("nixStoreExecutable(%q) ok = %v, want %v", test.name, ok, test.want)
		}
	}
}
