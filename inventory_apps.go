package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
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
	b, _, err := readRegularBundleFile(path, "Contents/Info.plist", 2<<20, true)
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
		return p, errors.New("アプリの識別情報が不明です")
	}
	return p, nil
}

// Keep the search within the two Applications folders, and never descend
// into bundles, hidden folders or linked directories.
func inventoryAppPaths(root string, depth int, out map[string]bool) error {
	files, err := os.ReadDir(root)
	if err != nil {
		return err
	}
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
				if err == nil && (withinDirectory(root, real) || strings.HasPrefix(real, "/nix/store/")) && strings.HasSuffix(real, ".app") {
					out[real] = true
				}
			}
			continue
		}
		if depth > 0 && f.IsDir() {
			if err := inventoryAppPaths(path, depth-1, out); err != nil {
				return err
			}
		}
	}
	return nil
}

func collectInstalledApps(ctx context.Context, paths userPaths, items []inventoryItem) ([]inventoryItem, []string) {
	if appOS != "darwin" {
		return items, nil
	}
	var warnings []string
	found := map[string]bool{}
	for _, root := range []string{"/Applications", filepath.Join(paths.Home, "Applications")} {
		if err := inventoryAppPaths(root, 2, found); err != nil && !errors.Is(err, os.ErrNotExist) {
			warnings = append(warnings, root+" の一部を読めません")
		}
	}
	dir, roots, dest, err := appStatePaths()
	managed := map[string]appRecord{}
	if err == nil {
		var state appState
		state, err = readAppState(filepath.Join(dir, "apps.json"))
		if err == nil {
			for _, name := range sortedAppNames(state.Apps) {
				rec := state.Apps[name]
				if rec.Name != name || validateAppRecord(rec, roots, dest) != nil {
					warnings = append(warnings, "アプリの復元記録を確認できません: "+name)
					continue
				}
				if _, exists := managed[rec.InstalledPath]; exists {
					warnings = append(warnings, "同じ配置先に複数のアプリ記録があります")
					continue
				}
				managed[rec.InstalledPath] = rec
				found[rec.InstalledPath] = true
			}
		}
	}
	if err != nil {
		warnings = append(warnings, "NixMug のアプリ記録を読めません")
	}
	items = mergeInstalledApps(ctx, items, found, managed, paths.Home, readInventoryPlist)
	return items, warnings
}

func mergeInstalledApps(ctx context.Context, items []inventoryItem, found map[string]bool, managed map[string]appRecord, home string, read func(context.Context, string) (inventoryPlist, error)) []inventoryItem {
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
			path := filepath.Join(root, e.Name())
			if !strings.HasSuffix(e.Name(), ".app") || !found[path] {
				continue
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
			case withinDirectory(hm, path):
				src = "home-manager"
			case withinDirectory(darwin, path) || strings.HasPrefix(path, "/nix/store/"):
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
			if it.Name != rec.Name {
				it.Aliases = append(it.Aliases, it.Name)
			}
			if linked {
				it.Notes = append(it.Notes, "現在の導入元は "+it.Source+"、復元用 DMG は NixMug が管理")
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
			it.Next = "元の配置先と管理記録を確認"
			continue
		}
		if err != nil || !fi.IsDir() {
			it.Status = "unknown"
			it.Notes = append(it.Notes, "配置先を確認できません")
			continue
		}
		p, err := read(ctx, path)
		if err != nil || it.app != nil && it.app.BundleID != p.ID {
			it.Status = "unknown"
			it.Notes = append(it.Notes, "アプリの識別情報を確認できません")
			continue
		}
		it.BundleID, it.Version, it.Build = p.ID, p.Version, p.Build
		_, err = os.Lstat(filepath.Join(path, "Contents/Resources/app-update.yml"))
		it.feedHint = p.Feed != "" || err == nil
		diff, comparable := compareInventoryVersions(it.Version, it.Recorded)
		it.Changed = it.Recorded != "" && it.Recorded != "latest" && it.Version != "" &&
			(!comparable && it.Version != it.Recorded || diff != 0) ||
			it.RecordedBuild != "" && it.Build != "" && it.RecordedBuild != it.Build
		switch it.Source {
		case "app-store":
			it.Next = "App Store で確認"
		case "macos":
			it.Next = "macOS のソフトウェアアップデートで確認"
		case "home-manager", "nix-darwin":
			it.Next = "Nix の設定とアプリ本体の両方を確認"
		case "nixmug-app":
			it.Next = "アプリ内で更新後、終了して mug app adopt " + it.Name
		default:
			it.Next = "アプリ内の更新または公式配布元を確認"
		}
	}
	return items
}

// Never create a lock while inspecting. A mutable installed copy is not a
// substitute for an unavailable pinned image, even when the app name matches.
func lockInventoryApps() (func(), error) {
	dir, _, _, err := appStatePaths()
	if err != nil {
		return nil, err
	}
	if err = verifyManagedDirectory(dir, true); err != nil {
		return nil, err
	}
	if err = refusePendingAppRestore(dir); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, errors.New("アプリ記録を読み取り専用でロックできません")
	}
	return func() { f.Close() }, nil
}
