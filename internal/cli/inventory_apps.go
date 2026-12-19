package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"nixmug/internal/macapp"
	"nixmug/internal/userdir"
	"nixmug/internal/versions"
)

type inventoryPlist struct {
	ID      string `json:"CFBundleIdentifier"`
	Version string `json:"CFBundleShortVersionString"`
	Build   string `json:"CFBundleVersion"`
	Feed    string `json:"SUFeedURL"`
}

// Local discovery only. A plist can tell us what is on disk. It never
// establishes trust in that version or authorizes an update.
func readInventoryPlist(ctx context.Context, path string) (inventoryPlist, error) {
	var p inventoryPlist
	b, _, err := macapp.ReadRegularBundleFile(path, "Contents/Info.plist", 2<<20, true)
	if err != nil {
		return p, err
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "-")
	cmd.Stdin = bytes.NewReader(b)
	out, err := cmd.Output()
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(out, &p); err != nil || p.ID == "" || !safeInventoryText(p.ID) || !safeInventoryText(p.Version) || !safeInventoryText(p.Build) {
		return p, errors.New("app identity is unknown")
	}
	return p, nil
}

// Keep the search within the two Applications folders, and never descend
// into bundles, hidden folders or linked directories.
func inventoryAppPaths(root string, depth int, out map[string]bool) error {
	files, err := os.ReadDir(root)
	for _, f := range files {
		if strings.HasPrefix(f.Name(), ".") {
			continue
		}
		path := filepath.Join(root, f.Name())
		if strings.HasSuffix(f.Name(), ".app") {
			if f.IsDir() {
				out[path] = true
			}
			if f.Type()&os.ModeSymlink != 0 {
				real, err := filepath.EvalSymlinks(path)
				if path == "/Applications/Safari.app" && err == nil && strings.HasPrefix(real, "/System/") {
					out[real] = true
					continue
				}
				if err == nil && (userdir.Within(root, real) || strings.HasPrefix(real, "/nix/store/")) && strings.HasSuffix(real, ".app") {
					out[real] = true
				}
			}
			continue
		}
		if depth > 0 && f.IsDir() {
			if childErr := inventoryAppPaths(path, depth-1, out); childErr != nil && !errors.Is(childErr, os.ErrNotExist) && err == nil {
				err = childErr
			}
		}
	}
	return err
}

func collectInstalledApps(ctx context.Context, paths userPaths, items []inventoryItem) ([]inventoryItem, []string) {
	if runtime.GOOS != "darwin" {
		return items, nil
	}
	var warnings []string
	found := map[string]bool{}
	for _, root := range []string{"/Applications", filepath.Join(paths.Home, "Applications")} {
		if err := inventoryAppPaths(root, 2, found); err != nil && !errors.Is(err, os.ErrNotExist) {
			warnings = append(warnings, "Could not read part of "+root)
		}
	}

	managed, recordWarnings := macapp.InventoryRecords()
	warnings = append(warnings, recordWarnings...)
	for path := range managed {
		found[path] = true
	}
	items = mergeInstalledApps(ctx, items, found, managed, paths.Home, readInventoryPlist)
	return items, warnings
}

func mergeInstalledApps(ctx context.Context, items []inventoryItem, found map[string]bool, managed map[string]macapp.Record, home string, read func(context.Context, string) (inventoryPlist, error)) []inventoryItem {
	byPath := map[string]int{}
	hm := filepath.Join(home, "Applications/Home Manager Apps")
	darwin := "/Applications/Nix Apps"
	for i, it := range items {
		if it.Kind == "app" {
			byPath[it.Path] = i
			found[it.Path] = true
		}
		if it.Source != "home-manager" && it.Source != "nix-darwin" {
			continue
		}
		if !filepath.IsAbs(it.Path) {
			continue
		}
		root := hm
		if it.Source == "nix-darwin" {
			root = darwin
		}
		entries, _ := os.ReadDir(filepath.Join(it.Path, "Applications"))
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".app") {
				continue
			}
			path := filepath.Join(root, e.Name())
			if !found[path] {
				// Discovery records a linked .app by its resolved bundle. Only
				// merge when this profile link points to this package's bundle.
				target, err := filepath.EvalSymlinks(path)
				if err != nil || !found[target] {
					continue
				}
				origin, err := filepath.EvalSymlinks(filepath.Join(it.Path, "Applications", e.Name()))
				if err != nil || origin != target {
					continue
				}
				path = target
			}
			byPath[path] = i
			break
		}
	}
	paths := make([]string, 0, len(found))
	for path := range found {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		i, linked := byPath[path]
		if !linked {
			src := "mac-app"
			switch {
			case userdir.Within(hm, path):
				src = "home-manager"
			case userdir.Within(darwin, path) || strings.HasPrefix(path, "/nix/store/"):
				src = "nix-darwin"
			case path == "/Applications/Safari.app" || strings.HasPrefix(path, "/System/"):
				src = "macos"
			default:
				if fi, err := os.Lstat(filepath.Join(path, "Contents/_MASReceipt/receipt")); err == nil && fi.Mode().IsRegular() {
					src = "app-store"
				}
			}
			i = len(items)
			items = append(items, inventoryItem{Source: src, Name: strings.TrimSuffix(filepath.Base(path), ".app")})
		}
		it := &items[i]
		if linked && it.Recorded == "" {
			// A Nix derivation version can be a packaging revision (e.g. 2.1.3-1).
			// Compare the two bundles themselves, including their build numbers.
			if it.Path != "" && (it.Source == "home-manager" || it.Source == "nix-darwin") {
				if origin, err := read(ctx, filepath.Join(it.Path, "Applications", filepath.Base(path))); err == nil {
					it.Recorded, it.RecordedBuild = origin.Version, origin.Build
				}
			}
		}
		it.Kind = "app"
		it.Status = ""
		it.Path = path
		it.Version, it.Build = "", ""
		if rec, ok := managed[path]; ok {
			it.app = &rec
			it.BundleID = rec.BundleID
			if it.Name != rec.Name {
				it.Aliases = append(it.Aliases, it.Name)
			}
			if linked {
				it.Notes = append(it.Notes, "Current source: "+it.Source+", NixMug keeps the restore DMG")
			}
			it.Name, it.Source = rec.Name, "nixmug-app"
			it.Recorded, it.RecordedBuild = rec.BundleVersion, rec.BundleBuild
			if rec.SourceToken != "" {
				it.cask = rec.SourceToken
			}
		}
		fi, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			it.Status = "missing"
			it.Changed = true
			it.Next = "Check the original install location and management record"
			if it.app != nil && it.app.Placement != "external" {
				it.Next = "Restore the missing app with `mug app sync " + it.Name + "`"
			}
			continue
		}
		if err != nil || !fi.IsDir() {
			it.unverifiedApp("Cannot inspect the install location")
			continue
		}
		p, err := read(ctx, path)
		if err != nil || it.app != nil && it.app.BundleID != p.ID {
			it.unverifiedApp("Cannot verify app identity")
			continue
		}
		it.BundleID, it.Version, it.Build = p.ID, p.Version, p.Build
		_, err = os.Lstat(filepath.Join(path, "Contents/Resources/app-update.yml"))
		it.feedHint = p.Feed != "" || err == nil
		diff, comparable := versions.Compare(it.Version, it.Recorded)
		it.Changed = it.Recorded != "" && it.Recorded != "latest" && it.Version != "" &&
			(!comparable && it.Version != it.Recorded || diff != 0) ||
			it.RecordedBuild != "" && it.Build != "" && it.RecordedBuild != it.Build
		switch it.Source {
		case "app-store":
			it.Next = "Check the App Store"
		case "macos":
			it.Next = "Check macOS Software Update"
		case "home-manager", "nix-darwin":
			it.Next = "Check both the Nix configuration and the app bundle"
		case "nixmug-app":
			it.Next = "After the app finishes updating, run `mug app adopt " + it.Name + "`"
			if it.Changed {
				it.Next = "Verify and record the updated app with `mug app adopt " + it.Name + "`"
			}
		default:
			it.Next = "Check for an in-app update or visit the official source"
		}
	}
	return items
}

func (it *inventoryItem) unverifiedApp(reason string) {
	it.Status = "unknown"
	it.Notes = append(it.Notes, reason)
	if it.app != nil {
		it.Changed = true
		it.Next = "Check the app's identity and install location with `mug app list`"
	}
}
