package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"nixmug/internal/nix"
	"nixmug/internal/versions"
)

var (
	nixInventoryTimeout     = 20 * time.Second
	nixCheckTimeout         = 45 * time.Second
	nixInventoryCap         = 160
	storePathPattern        = regexp.MustCompile(`^/nix/store/[0-9a-z]{32}-[a-zA-Z0-9+._?=-]+$`)
	storeVersionTail        = regexp.MustCompile(`^(.*)-([0-9][0-9A-Za-z.+_~-]*)$`)
	storeSemverTail         = regexp.MustCompile(`^(.*?)-((?:[0-9]+\.)+[0-9]+(?:-[0-9A-Za-z][0-9A-Za-z.+_~]*)*)$`)
	versionedOutput         = regexp.MustCompile(`-(man|info|doc|dev|debug|devdoc|locale|terminfo)$`)
	gitRefPattern           = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,100}$`)
	activeDarwinVersionPath = "/run/current-system/darwin-version.json"
)

type nixProfileManifest struct {
	Version  int `json:"version"`
	Elements map[string]struct {
		Active      bool     `json:"active"`
		AttrPath    string   `json:"attrPath"`
		OriginalURL string   `json:"originalUrl"`
		StorePaths  []string `json:"storePaths"`
	} `json:"elements"`
}

type darwinVersionFile struct {
	DarwinRevision  string `json:"darwinRevision"`
	NixpkgsRevision string `json:"nixpkgsRevision"`
}

type flakeLockFile struct {
	Root  string `json:"root"`
	Nodes map[string]struct {
		Inputs map[string]json.RawMessage `json:"inputs"`
		Locked struct {
			Owner string `json:"owner"`
			Repo  string `json:"repo"`
			Rev   string `json:"rev"`
			Type  string `json:"type"`
		} `json:"locked"`
	} `json:"nodes"`
}

func collectNixInventory(ctx context.Context, paths userPaths, managed lockState) ([]inventoryItem, []string) {
	var items []inventoryItem
	var warnings []string
	byPath := make(map[string]int)
	byPackage := make(map[string]int)
	if ctx == nil {
		ctx = context.Background()
	}
	add := func(path, source, attr, ref string, commands []string) {
		if !storePathPattern.MatchString(path) || isDocumentationStoreOutput(path) || isHomeManagerProfileOutput(path) {
			return
		}
		name, version := storeNameVersion(path)
		if attr == "" && source != "nix-profile" {
			attr = inventoryPackageAttribute(name, version)
		}
		if !validNixAttribute(attr) || version == "" {
			attr = ""
		}
		// Multiple outputs (-bin, -npm, ...) from a single installation
		// should not appear as duplicate packages.
		key := source + "\x00" + name + "\x00" + version
		i, seen := byPath[path]
		if !seen && version != "" {
			i, seen = byPackage[key]
		}
		if !seen {
			i = len(items)
			items = append(items, inventoryItem{Name: name, Source: source, Kind: "package",
				Version: version, Path: path, nixAttr: attr, nixRef: ref})
		}
		it := &items[i]
		if it.Source != source {
			note := "Also referenced by: " + source
			if !slices.Contains(it.Notes, note) {
				it.Notes = append(it.Notes, note)
			}
		}
		byPath[path], byPackage[key] = i, i
		if len(commands) > 0 {
			it.addNixCommands(path, commands)
		}
	}
	profileSpecs := []struct {
		path, source string
	}{
		{filepath.Join(paths.Home, ".nix-profile"), "nix-profile"},
		{filepath.Join("/etc/profiles/per-user", currentUser()), "home-manager"},
		{darwinSystemProfile, "nix-darwin"},
	}
	for _, profile := range profileSpecs {
		if ctx.Err() != nil {
			warnings = append(warnings, "Nix inventory check timed out or was interrupted. Some results could not be checked")
			break
		}
		resolved, err := filepath.EvalSymlinks(profile.path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) && profile.path != filepath.Join("/etc/profiles/per-user", currentUser()) {
				warnings = append(warnings, "Could not inspect some Nix profiles")
			}
			continue
		}
		manifestPath := filepath.Join(profile.path, "manifest.json")
		if profile.path == filepath.Join(paths.Home, ".nix-profile") {
			readNixProfileManifest(manifestPath, profile.source, add, &warnings)
		}
		commandsByStore := profileCommands(filepath.Join(profile.path, "bin"), managed)
		for store, commands := range commandsByStore {
			add(store, profile.source, "", "nixpkgs-unstable", commands)
		}
		refs, err := nixStoreReferences(ctx, resolved)
		if err != nil {
			warnings = append(warnings, "Could not read store references for some Nix profiles")
			continue
		}
		if profile.source == "home-manager" {
			for _, refPath := range refs {
				if strings.Contains(filepath.Base(refPath), "home-manager-path") {
					hmRefs, hmErr := nixStoreReferences(ctx, refPath)
					if hmErr != nil {
						warnings = append(warnings, "Could not read Home Manager package references")
						continue
					}
					refs = append(refs, hmRefs...)
				}
			}
		}
		for _, refPath := range refs {
			if isDocumentationStoreOutput(refPath) || isHomeManagerProfileOutput(refPath) {
				continue
			}
			add(refPath, profile.source, "", "nixpkgs-unstable", commandsByStore[refPath])
		}
	}

	// A managed alias only exposes its declared command, even if another
	// alias shares the very same Nix output directory.
	for _, name := range sortedNames(managed.Packages) {
		record := managed.Packages[name]
		it := managedNixItem(name, record)
		if paths.BinDir != "" {
			root, rootErr := os.Readlink(packageRootForRecord(paths, record))
			for _, command := range it.Commands {
				public := filepath.Join(paths.BinDir, command)
				got, err := os.Readlink(public)
				info, statErr := os.Stat(public)
				if err != nil || rootErr != nil || root != record.Output || got != commandTarget(paths, name, record, command) ||
					statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
					it.Status, it.Changed, it.nixAttr = "unknown", true, ""
					it.Next = "The command target differs from its record. Check with `mug doctor " + command + "`"
					break
				}
			}
		}
		if index, exists := byPath[record.Output]; exists && record.Alias == "" && items[index].Source != "nixmug" {
			// A still-active generation can point to the exact same store object.
			if len(items[index].Commands) > 0 {
				it.Notes = append(it.Notes, "Also referenced by: "+items[index].Source)
			}
			items[index] = it
			continue
		}
		items = append(items, it)
	}
	collectFlakePins(paths, &items, &warnings)
	sort.Slice(items, func(i, j int) bool {
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].Path < items[j].Path
	})
	return items, uniqueSorted(warnings)
}

func managedNixItem(name string, record packageRecord) inventoryItem {
	it := inventoryItem{
		Name: name, Source: "nixmug", Kind: "cli", Version: record.displayVersion(), Recorded: record.ResolvedVersion,
		Path: record.Output, Commands: uniqueSorted(record.Commands), nixAttr: packageAttribute(name, record),
		nixRef: packageNixpkgsRef(record), Next: "mug upgrade " + name,
	}
	if record.Source != "" {
		it.nixAttr, it.nixRef = "", ""
		if storePathPattern.MatchString(record.Source) {
			it.Status, it.Next, it.Via = "pinned", "", "store"
		} else {
			it.customSource, it.Via = record.Source, "flake"
		}
	}
	if record.PackageName != "" && record.PackageName != name {
		it.Aliases = append(it.Aliases, record.PackageName)
	}
	if condition, err := packageRecordCondition(name, record); err == nil {
		switch condition.Kind {
		case versionConditionExact:
			it.Status, it.Next = "pinned", ""
		case versionConditionMajor:
			it.major = condition.Major
		}
	}
	return it
}

func checkNixInventory(ctx context.Context, items []inventoryItem) []string {
	if ctx == nil {
		ctx = context.Background()
	}
	branches := map[string]map[string]bool{}
	for i := range items {
		it := &items[i]
		if it.customSource != "" && it.Status == "" {
			next, err := customRecord(ctx, it.customSource)
			if err != nil {
				it.Status = "unknown"
			} else if next.Output == it.Path {
				it.Status = "current"
			} else {
				it.offer(next.displayVersion(), "", "flake")
				if it.Status == "current" {
					it.Status = "available"
					it.Notes = append(it.Notes, "A new build of the same version is available")
				}
			}
			continue
		}
		if it.BundleID != "" || it.Kind == "flake" || it.Status == "pinned" || it.nixAttr == "" {
			continue
		}
		ref := it.nixRef
		if !validPublicNixpkgsRef(ref) || !validNixAttribute(it.nixAttr) {
			it.Status = "unknown"
			continue
		}
		if branches[ref] == nil {
			branches[ref] = map[string]bool{}
		}
		branches[ref][it.nixAttr] = true
	}
	branchNames := make([]string, 0, len(branches))
	for ref := range branches {
		branchNames = append(branchNames, ref)
	}
	sort.Strings(branchNames)
	versions := make(map[string]map[string]string)
	var warnings []string
	for _, ref := range branchNames {
		if ctx.Err() != nil {
			warnings = append(warnings, "Nix update check timed out or was interrupted. Some items remain unchecked")
			break
		}
		attrs := sortedMapKeys(branches[ref])
		versions[ref] = map[string]string{}
		for len(attrs) > 0 {
			n := min(len(attrs), nixInventoryCap)
			result, err := evalPublicNixpkgsVersions(ctx, ref, attrs[:n])
			if err != nil {
				message := "Could not check published versions for some Nix packages in " + ref
				if errors.Is(err, context.DeadlineExceeded) {
					message += " (timed out)"
				}
				warnings = append(warnings, message)
				break
			}
			for name, version := range result {
				versions[ref][name] = version
			}
			attrs = attrs[n:]
		}
	}
	for i := range items {
		it := &items[i]
		if it.BundleID != "" || it.Kind == "flake" || it.Status == "pinned" || it.nixAttr == "" {
			continue
		}
		ref, major := it.nixRef, it.major
		version := versions[ref][it.nixAttr]
		if version == "" {
			it.Status = "unknown"
			continue
		}
		if major != "" && strings.SplitN(strings.TrimPrefix(version, "v"), ".", 2)[0] != major {
			it.Status = "pinned"
			continue
		}
		it.offer(version, "", ref)
		if it.Source == "home-manager" || it.Source == "nix-darwin" {
			it.Via += " (reference only)"
		}
	}
	return uniqueSorted(warnings)
}

func readNixProfileManifest(path, source string, add func(string, string, string, string, []string), warnings *[]string) {
	var manifest nixProfileManifest
	if err := inventoryJSONLimit(path, &manifest, 4<<20); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			*warnings = append(*warnings, "Could not read Nix profile install records")
		}
		return
	}
	for _, element := range manifest.Elements {
		if !element.Active {
			continue
		}
		attr := strings.TrimPrefix(element.AttrPath, "legacyPackages.aarch64-darwin.")
		ref := nixpkgsRefFromURL(element.OriginalURL)
		for _, store := range element.StorePaths {
			add(store, source, attr, ref, nil)
		}
	}
}

func (it *inventoryItem) addNixCommands(path string, commands []string) {
	// Map iteration is unordered. Compare names without the store hash so the
	// main executable output wins over e.g. -npm and -corepack, regardless of order.
	_, candidate, _ := strings.Cut(filepath.Base(path), "-")
	_, current, _ := strings.Cut(filepath.Base(it.Path), "-")
	if len(it.Commands) == 0 || candidate < current || (candidate == current && path < it.Path) {
		it.Path = path
	}
	it.Commands = mergeStrings(it.Commands, commands)
	it.Kind = "cli"
}

func profileCommands(dir string, managed lockState) map[string][]string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	result := map[string][]string{}
	for _, entry := range entries {
		if !validCommand(entry.Name()) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			continue
		}
		root := storePathFromExecutable(resolved)
		if root != "" {
			root = profileCommandOutput(managed, entry.Name(), resolved, root)
			result[root] = append(result[root], entry.Name())
		}
	}
	for root := range result {
		result[root] = uniqueSorted(result[root])
	}
	return result
}

// A package can link into a different output, e.g. nodejs-slim.
// Keep the wrapper's identity only for the exact same executable.
func profileCommandOutput(managed lockState, command, resolved, root string) string {
	owner, ok := findCommandOwner(managed, command)
	record := managed.Packages[owner]
	if !ok || record.Alias != "" || record.Output == root {
		return root
	}
	target, err := filepath.EvalSymlinks(filepath.Join(record.Output, "bin", command))
	if err == nil && target == resolved {
		return record.Output
	}
	return root
}

func storePathFromExecutable(path string) string {
	if !strings.HasPrefix(path, "/nix/store/") {
		return ""
	}
	base, _, _ := strings.Cut(strings.TrimPrefix(filepath.Clean(path), "/nix/store/"), "/")
	root := filepath.Join("/nix/store", base)
	if !storePathPattern.MatchString(root) {
		return ""
	}
	return root
}

// displayVersion prefers the resolved version and falls back to the recorded
// Nix output name for older installations. Never run the installed command.
func (record packageRecord) displayVersion() string {
	if record.ResolvedVersion != "" {
		return record.ResolvedVersion
	}
	_, version := storeNameVersion(record.Output)
	if version == record.Revision {
		return ""
	}
	return version
}

func trimNixOutputSuffix(name string) string {
	for _, suffix := range []string{"-bin", "-out", "-npm", "-corepack"} {
		if strings.HasSuffix(name, suffix) {
			return strings.TrimSuffix(name, suffix)
		}
	}
	return name
}

func storeNameVersion(path string) (string, string) {
	base := filepath.Base(path)
	if storePathPattern.MatchString(path) {
		base = base[33:]
	}
	base = trimNixOutputSuffix(base)
	if match := storeSemverTail.FindStringSubmatch(base); match != nil && match[1] != "" {
		return match[1], match[2]
	}
	match := storeVersionTail.FindStringSubmatch(base)
	if match == nil || match[1] == "" {
		return base, ""
	}
	return match[1], match[2]
}

func isDocumentationStoreOutput(path string) bool {
	return versionedOutput.MatchString(filepath.Base(path))
}

func isHomeManagerProfileOutput(path string) bool {
	return strings.HasSuffix(filepath.Base(path), "-home-manager-path")
}

func nixStoreReferences(ctx context.Context, path string) ([]string, error) {
	nixStore, err := nix.LocateStore()
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, nixInventoryTimeout)
	defer cancel()
	cmd := exec.CommandContext(callCtx, nixStore, "--query", "--references", path)
	cmd.Env = nix.ProcessEnvironment(os.Environ())
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	if err := cmd.Run(); err != nil {
		if callCtx.Err() != nil {
			return nil, callCtx.Err()
		}
		return nil, err
	}
	var refs []string
	for _, line := range strings.Split(out.String(), "\n") {
		line = strings.TrimSpace(line)
		if storePathPattern.MatchString(line) {
			refs = append(refs, line)
		}
	}
	return uniqueSorted(refs), nil
}

func currentUser() string {
	user := os.Getenv("USER")
	if user == "" || strings.ContainsAny(user, `/\`) || user == "." || user == ".." {
		return ""
	}
	return user
}

// A store name alone is not proof of an attribute. Keep language
// runtimes on their currently installed series for reference checks.
func inventoryPackageAttribute(name, version string) string {
	parts := strings.Split(version, ".")
	if len(parts) >= 2 && versions.IsNumeric(parts[0]) && versions.IsNumeric(parts[1]) {
		switch name {
		case "python3", "pypy3." + parts[1]:
			return strings.Split(name, ".")[0] + parts[1]
		case "nodejs", "nodejs-slim":
			return name + "_" + parts[0]
		case "ruby":
			return "ruby_" + parts[0] + "_" + parts[1]
		}
	}
	if name == "7zz" {
		return "_7zz"
	}
	return name
}
func nixpkgsRefFromURL(raw string) string {
	if strings.HasPrefix(raw, "github:NixOS/nixpkgs/") {
		ref := strings.TrimPrefix(raw, "github:NixOS/nixpkgs/")
		ref = strings.SplitN(ref, "?", 2)[0]
		if gitRefPattern.MatchString(ref) && !strings.Contains(ref, "/") {
			return ref
		}
	}
	return ""
}

func validPublicNixpkgsRef(ref string) bool {
	return ref == "master" || ref == "nixpkgs-unstable" || ref == "nixos-unstable"
}

func evalPublicNixpkgsVersions(ctx context.Context, ref string, attrs []string) (map[string]string, error) {
	if !validPublicNixpkgsRef(ref) || len(attrs) == 0 {
		return nil, errors.New("unsupported public nixpkgs query")
	}
	nixBinary, err := nix.Locate()
	if err != nil {
		return nil, err
	}
	fields := make([]string, 0, len(attrs))
	for _, attr := range attrs {
		if !validNixAttribute(attr) {
			continue
		}
		// The result key is flat, but each segment selects its own Nix attribute.
		quoted, _ := json.Marshal(attr)
		path := strings.ReplaceAll(string(quoted), ".", `"."`)
		fields = append(fields, fmt.Sprintf("%s = (builtins.tryEval (pkgs.%s.version or null)).value;", quoted, path))
	}
	if len(fields) == 0 {
		return map[string]string{}, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, nixCheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(callCtx, nixBinary, "eval", "--refresh", "--json", "--apply", "pkgs: { "+strings.Join(fields, " ")+" }", "--option", "allow-import-from-derivation", "false", "--no-write-lock-file", "github:NixOS/nixpkgs/"+ref+"#"+legacyAarch64DarwinPackageSet)
	cmd.Env = nix.ProcessEnvironment(os.Environ())
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	if err := cmd.Run(); err != nil {
		if callCtx.Err() != nil {
			return nil, callCtx.Err()
		}
		return nil, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &raw); err != nil {
		return nil, err
	}
	result := make(map[string]string, len(raw))
	for attr, value := range raw {
		var version string
		if json.Unmarshal(value, &version) == nil && version != "" && len(version) <= 128 {
			result[attr] = version
		}
	}
	return result, nil
}

func collectFlakePins(paths userPaths, items *[]inventoryItem, warnings *[]string) {
	lockPath := filepath.Join(paths.Home, ".config", "nix", "flake.lock")
	var lock flakeLockFile
	if err := inventoryJSONLimit(lockPath, &lock, 4<<20); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			*warnings = append(*warnings, "Could not read flake.lock")
		}
		return
	}
	root, ok := lock.Nodes[lock.Root]
	if !ok {
		*warnings = append(*warnings, "The root node is missing from the root flake.lock")
		return
	}
	var running darwinVersionFile
	activePath, runningErr := filepath.EvalSymlinks(activeDarwinVersionPath)
	if runningErr == nil {
		runningErr = inventoryJSON(activePath, &running)
	}
	if runningErr != nil && !errors.Is(runningErr, os.ErrNotExist) {
		*warnings = append(*warnings, "Could not read the active nix-darwin revision")
	}
	for _, input := range []string{"nixpkgs", "nix-darwin"} {
		nodeRaw, exists := root.Inputs[input]
		if !exists {
			continue
		}
		var nodeName string
		if json.Unmarshal(nodeRaw, &nodeName) != nil {
			// A follows path is a list of input edges, never a node ID.
			*warnings = append(*warnings, "Cannot resolve flake.lock input: "+input)
			continue
		}
		node, exists := lock.Nodes[nodeName]
		if !exists || node.Locked.Rev == "" {
			*warnings = append(*warnings, "Cannot resolve the root flake input revision")
			continue
		}
		expectedOwner, expectedRepo := "NixOS", "nixpkgs"
		if input == "nix-darwin" {
			expectedOwner, expectedRepo = "nix-darwin", "nix-darwin"
		}
		official := node.Locked.Type == "github" && node.Locked.Owner == expectedOwner && node.Locked.Repo == expectedRepo
		active := running.NixpkgsRevision
		if input == "nix-darwin" {
			active = running.DarwinRevision
		}
		it := inventoryItem{Name: input, Source: "flake", Kind: "flake", Version: active, Recorded: node.Locked.Rev, Path: lockPath, Status: "pinned"}
		if !official || !nix.ValidRevision(active) || !nix.ValidRevision(it.Recorded) {
			it.Status = "unknown"
			it.Next = "Cannot verify that the active system matches flake.lock"
		} else if active != node.Locked.Rev {
			it.Status = "changed"
			it.Changed = true
			it.Next = "The flake.lock change is not yet reflected in the active system"
		}
		*items = append(*items, it)
	}
}

func mergeStrings(a, b []string) []string {
	return uniqueSorted(append(append([]string(nil), a...), b...))
}

func uniqueSorted(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	sort.Strings(result)
	return result
}

func sortedMapKeys(values map[string]bool) []string {
	result := make([]string, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}
