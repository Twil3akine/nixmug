package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

type inventoryReport struct {
	Online   bool            `json:"online"`
	Items    []inventoryItem `json:"items"`
	Warnings []string        `json:"warnings,omitempty"`
}

type inventoryOptions struct {
	update, offline, json, all, registries bool
	names                                  []string
}

func parseInventoryOptions(update bool, args []string) (inventoryOptions, error) {
	opts := inventoryOptions{update: update}
	seen := map[string]bool{}
	for _, a := range args {
		if a == "" || !safeInventoryText(a) {
			return opts, fmt.Errorf("対象名が不正です")
		}
		if seen[a] {
			continue
		}
		seen[a] = true
		switch {
		case a == "--json":
			opts.json = true
		case update && a == "--offline":
			opts.offline = true
		case update && a == "--registries":
			opts.registries = true
		case update && a == "--all":
			opts.all = true
		case strings.HasPrefix(a, "-"):
			return opts, fmt.Errorf("一覧と更新確認は読み取り専用です。指定できないオプションです: %s", a)
		default:
			opts.names = append(opts.names, a)
		}
	}
	if opts.all && len(opts.names) > 0 {
		return opts, fmt.Errorf("--all と対象名は同時に指定できません")
	}
	if opts.offline && opts.registries {
		return opts, fmt.Errorf("--offline と --registries は同時に指定できません")
	}
	return opts, nil
}

func inventoryCLI(update bool, args []string) int {
	opts, err := parseInventoryOptions(update, args)
	if err != nil {
		return usageError(err.Error())
	}
	paths, err := pathsForUser()
	if err != nil {
		printError("利用者のホームを確認できません", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	report, missing := inventory(ctx, paths, opts)
	if opts.json {
		if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
			return 1
		}
	} else {
		printInventory(os.Stdout, report, !opts.update || opts.all || len(opts.names) > 0 || opts.offline)
	}
	return exitCode(missing || len(report.Warnings) > 0)
}

func inventory(ctx context.Context, paths userPaths, opts inventoryOptions) (inventoryReport, bool) {
	report := inventoryReport{Online: opts.update && !opts.offline}
	managed, err := loadState(paths)
	if err != nil {
		report.Warnings = append(report.Warnings, "NixMug の CLI 管理記録を読めません")
		managed = lockState{}
	}
	items, warnings := collectNixInventory(ctx, paths, managed)
	report.Warnings = append(report.Warnings, warnings...)
	items, warnings = collectLocalTools(paths, items)
	report.Warnings = append(report.Warnings, warnings...)
	items, warnings = collectInstalledApps(ctx, paths, items)
	report.Warnings = append(report.Warnings, warnings...)

	// Detect two owners before filtering, so asking for a single package
	// still tells the user about a competing copy under another name.
	markInventoryConflicts(items)
	filtered, missing := selectInventory(items, opts.names)
	report.Items = filtered
	for _, name := range missing {
		report.Warnings = append(report.Warnings, "見つかりません: "+name)
	}
	if report.Online && len(report.Items) > 0 {
		report.Warnings = append(report.Warnings, checkInventory(ctx, report.Items, opts.registries)...)
	}
	for i := range report.Items {
		it := &report.Items[i]
		if it.Status == "" {
			it.Status = "unchecked"
			if report.Online {
				it.Status = "unknown"
			}
		}
		if it.Changed && it.app != nil {
			it.Next = "アプリを終了してから mug app adopt " + it.app.Name + " で照合"
		}
	}
	sort.SliceStable(report.Items, func(i, j int) bool {
		a, b := report.Items[i], report.Items[j]
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Path < b.Path
	})
	return report, len(missing) != 0
}

func safeInventoryText(s string) bool {
	return len(s) <= 512 && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
}

func selectInventory(items []inventoryItem, names []string) ([]inventoryItem, []string) {
	selected := make([]inventoryItem, 0, len(items))
	found := make(map[string]bool)
	for _, it := range items {
		keys := []string{it.Name, it.BundleID, it.cask}
		if it.Kind == "app" {
			keys = append(keys, filepath.Base(it.Path), strings.TrimSuffix(filepath.Base(it.Path), ".app"))
		}
		keys = append(keys, it.Aliases...)
		keys = append(keys, it.Commands...)
		matched := len(names) == 0
		for _, n := range names {
			for _, k := range keys {
				if k != "" && strings.EqualFold(n, k) {
					matched = true
					found[n] = true
					break
				}
			}
		}
		if matched {
			selected = append(selected, it)
		}
	}
	var missing []string
	for _, name := range names {
		if !found[name] {
			missing = append(missing, name)
		}
	}
	return selected, missing
}

func markInventoryConflicts(items []inventoryItem) {
	first := map[string]int{}
	conflicts := map[string]bool{}
	for i, it := range items {
		keys := []string{"package:" + it.Name}
		for _, cmd := range it.Commands {
			if validCommand(cmd) {
				keys = append(keys, "command:"+cmd)
			}
		}
		if it.Kind == "app" {
			keys = nil
			if it.BundleID != "" {
				keys = []string{"app:" + it.BundleID}
			}
		} else if it.Kind == "flake" {
			continue
		}
		for _, k := range keys {
			if j, ok := first[k]; ok {
				if i == j || it.Path != "" && it.Path == items[j].Path {
					continue
				}
				items[i].Duplicate = true
				items[j].Duplicate = true
				if cmd, ok := strings.CutPrefix(k, "command:"); ok {
					conflicts[cmd] = true
				}
			} else {
				first[k] = i
			}
		}
	}
	// A second file on disk is not necessarily the one selected by the
	// current shell. Do not execute either file to determine precedence.
	for i := range items {
		it := &items[i]
		for _, cmd := range it.Commands {
			if !conflicts[cmd] {
				continue
			}
			target, err := filepath.EvalSymlinks(it.Path)
			if err != nil {
				continue
			}
			for _, candidate := range pathCandidates(cmd) {
				if candidate.selected && (candidate.path == it.Path || withinDirectory(target, candidate.resolvedPath)) {
					it.Selected = append(it.Selected, cmd)
					break
				}
			}
		}
	}
}

var inventoryStatus = map[string]string{
	"available": "更新候補", "current": "配布版と一致", "ahead": "手元が新しい",
	"unknown": "未確認", "pinned": "固定", "unchecked": "未照会", "missing": "見つかりません",
	"changed": "未反映", "blocked": "この環境では対象外",
	"reference": "参考情報",
}

var inventorySources = map[string]string{
	"nixmug": "NixMug", "nixmug-app": "NixMug のアプリ", "mac-app": "Mac アプリ",
	"home-manager": "Home Manager", "nix-profile": "Nix プロファイル", "app-store": "App Store",
	"homebrew-cask": "Homebrew Cask", "homebrew-formula": "Homebrew Formula", "macos": "macOS",
	"local": "その他の CLI", "flake": "flake.lock", "cargo": "Cargo",
}

func terminalText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return '�'
		}
		return r
	}, s)
}

func printInventory(out io.Writer, report inventoryReport, showAll bool) {
	updates, changed, duplicates, unknown, references, blocked := 0, 0, 0, 0, 0, 0
	for _, it := range report.Items {
		switch it.Status {
		case "available":
			updates++
		case "blocked":
			blocked++
		case "reference":
			references++
		}
		if it.Changed {
			changed++
		}
		if it.Duplicate {
			duplicates++
		}
		if it.Status == "unknown" || it.Status == "missing" {
			unknown++
		}
	}
	fmt.Fprintf(out, "確認した項目 %d 件  記録との差 %d 件  重複候補 %d 件", len(report.Items), changed, duplicates)
	if report.Online {
		fmt.Fprintf(out, "\n更新候補 %d 件  対象外 %d 件  参考情報 %d 件  未確認 %d 件", updates, blocked, references, unknown)
	}
	fmt.Fprintln(out)
	last := ""
	for _, it := range report.Items {
		if !showAll && !it.Changed && !it.Duplicate && it.Status != "available" && it.Status != "changed" && it.Status != "missing" && it.Status != "blocked" {
			continue
		}
		if last != it.Source {
			label := inventorySources[it.Source]
			if label == "" {
				label = it.Source
			}
			fmt.Fprintf(out, "\n[%s]\n", terminalText(label))
			last = it.Source
		}
		v, recorded := it.Version, it.Recorded
		if it.Kind == "flake" {
			v, recorded = shortRevision(v), shortRevision(recorded)
		}
		if v == "" {
			v = "版不明"
		}
		if it.Build != "" && it.LatestBuild != "" && it.LatestBuild != it.Build {
			v += " (" + it.Build + ")"
		}
		line := it.Name + "  " + v
		if it.Latest != "" && it.Status != "current" {
			if it.Status == "available" {
				line += " → " + it.Latest
			} else {
				line += "  配布版 " + it.Latest
			}
			if it.LatestBuild != "" && it.LatestBuild != it.Build {
				line += " (" + it.LatestBuild + ")"
			}
		}
		if it.Status != "unchecked" {
			line += "  " + inventoryStatus[it.Status]
		}
		if it.Via != "" {
			line += " [" + it.Via + "]"
		}
		if it.Duplicate {
			line += "  重複候補"
		}
		if len(it.Selected) > 0 {
			line += "  PATH で優先 " + strings.Join(it.Selected, ", ")
		}
		if it.Changed {
			if it.Kind != "flake" {
				line += "  記録との差あり"
			}
			if recorded != "" {
				line += "（記録 " + recorded
				if it.RecordedBuild != "" {
					line += " / " + it.RecordedBuild
				}
				line += "）"
			}
		}
		fmt.Fprintln(out, " ", terminalText(line))
		for _, note := range it.Notes {
			fmt.Fprintln(out, "   ", terminalText(note))
		}
		if showAll && it.ImportSource != "" {
			fmt.Fprintln(out, "    復元用 DMG の照合候補", terminalText(it.ImportSource), "（未検証）")
		}
		if it.Next != "" && (it.Changed || it.Status == "missing" || showAll && (it.Duplicate || it.Status == "available" || it.Status == "unknown" || it.Status == "reference")) {
			fmt.Fprintln(out, "   ", terminalText(it.Next))
		}
	}
	for _, w := range report.Warnings {
		fmt.Fprintln(out, "注意:", terminalText(w))
	}
	if duplicates > 0 {
		fmt.Fprintln(out, "\n同名コマンドの起動先は mug doctor コマンド名 で確認できます。")
	}
	if report.Online && !showAll && unknown+references > 0 {
		fmt.Fprintln(out, "参考情報と未確認の項目を含む全件は mug update --all で確認できます。")
	}
	fmt.Fprintln(out, "確認のみです。ソフトや管理記録は変更していません。")
}
