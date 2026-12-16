package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type diskAppIdentity struct{ ID, Version, Build, MinimumOS, Executable string }

func runningMatchesRecord(run runningCode, rec appRecord) bool {
	return run.Found && filepath.Clean(run.BundlePath) == filepath.Clean(rec.InstalledPath) && run.Identifier == rec.BundleID && rec.BundleCDHash != "" && strings.EqualFold(run.CDHash, rec.BundleCDHash) && pathWithin(filepath.Join(rec.InstalledPath, "Contents", "MacOS"), run.ExecutablePath)
}

func inspectDiskApp(path string, rec appRecord) (diskAppIdentity, string) {
	var out diskAppIdentity
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return out, "不明（管理配置先が通常の.appディレクトリではありません）"
	}
	if err := rejectEscapingSymlinks(path); err != nil {
		return out, "不明（bundle内のリンクを安全に確認できません）"
	}
	infoPath := filepath.Join(path, "Contents", "Info.plist")
	text, err := runAppTool("plutil", "-convert", "json", "-o", "-", infoPath)
	if err != nil {
		return out, "不明（Info.plistを読めません）"
	}
	var p map[string]any
	if json.Unmarshal([]byte(text), &p) != nil {
		return out, "不明（Info.plistが不正です）"
	}
	str := func(k string) string { s, _ := p[k].(string); return s }
	out = diskAppIdentity{ID: str("CFBundleIdentifier"), Version: str("CFBundleShortVersionString"), Build: str("CFBundleVersion"), MinimumOS: str("LSMinimumSystemVersion"), Executable: str("CFBundleExecutable")}
	if out.ID != rec.BundleID || out.Version == "" || out.Build == "" || out.Executable == "" {
		return out, fmt.Sprintf("不明（bundle IDまたは版/buildを照合できません; disk=%s %s build %s）", out.ID, out.Version, out.Build)
	}
	probe := rec
	probe.BundleVersion, probe.BundleBuild, probe.MinimumOS = out.Version, out.Build, out.MinimumOS
	probe.BundleCDHash = ""
	if err := verifyAppBundle(path, probe); err != nil {
		return out, fmt.Sprintf("未検証（disk=%s build %s; 署名または内容の照合失敗: %v）", out.Version, out.Build, err)
	}
	hash, err := bundleCDHash(path)
	if err != nil {
		return out, "不明/未検証（ディスクCDHashを取得できません）"
	}
	if rec.BundleCDHash == "" {
		return out, fmt.Sprintf("未検証（Nix記録にCDHashなし; disk=%s build %s）", out.Version, out.Build)
	}
	if !strings.EqualFold(hash, rec.BundleCDHash) {
		return out, fmt.Sprintf("未検証の差分あり（disk=%s build %s; Nix復元=%s build %s）", out.Version, out.Build, rec.BundleVersion, rec.BundleBuild)
	}
	if rec.BundleDigest != "" {
		digest, err := appBundleDigest(path)
		if err != nil || digest != rec.BundleDigest {
			return out, fmt.Sprintf("未検証のbundle内容差分（disk=%s build %s）", out.Version, out.Build)
		}
	}
	return out, fmt.Sprintf("Nix記録と一致（%s build %s）", out.Version, out.Build)
}

func bundleCDHash(path string) (string, error) {
	out, err := runAppTool("codesign", "-dv", "--verbose=4", path)
	if err != nil {
		return "", err
	}
	var value string
	for _, line := range strings.Split(out, "\n") {
		key, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && key == "CDHash" {
			if value != "" {
				return "", errors.New("duplicate CDHash")
			}
			value = strings.ToLower(v)
		}
	}
	if len(value) != 40 {
		return "", errors.New("missing or invalid CDHash")
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "", errors.New("invalid CDHash")
	}
	return value, nil
}

// auditManagedApps reads only paths and bundle IDs in NixMug's own records.
func auditManagedApps() {
	if appOS != "darwin" || appArch != "arm64" {
		return
	}
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		return
	}
	if err := refusePendingAppRestore(dir); err != nil {
		fmt.Printf("アプリ復元journal: 未完了のため手動復旧が必要です (%v)\n", err)
	}
	state, err := readAppState(filepath.Join(dir, "apps.json"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "管理アプリ状態: 不明（%v）\n", err)
		return
	}
	for _, name := range sortedAppNames(state.Apps) {
		rec := state.Apps[name]
		if err := validateAppRecord(rec, roots, dest); err != nil {
			fmt.Printf("%s: 状態不明（Nix記録を検証できません）\n", name)
			continue
		}
		disk := "不在"
		if _, err := os.Lstat(rec.InstalledPath); err == nil {
			_, disk = inspectDiskApp(rec.InstalledPath, rec)
		} else if !os.IsNotExist(err) {
			disk = "不明（配置先を確認できません）"
		}
		run, runErr := appRunningCode(rec.BundleID)
		live := "停止中"
		switch {
		case runErr != nil:
			live = "不明（起動中コードを検証できません）"
		case run.Found && filepath.Clean(run.BundlePath) != filepath.Clean(rec.InstalledPath):
			live = fmt.Sprintf("別物（PID %d、管理配置先とは別パス）", run.PID)
		case run.Found && !pathWithin(filepath.Join(rec.InstalledPath, "Contents", "MacOS"), run.ExecutablePath):
			live = fmt.Sprintf("不明（PID %d; 実行ファイルが管理.appのMacOS内ではありません）", run.PID)
		case run.Found && run.Identifier != rec.BundleID:
			live = "不明（実行コードのbundle ID不一致）"
		case run.Found && rec.BundleCDHash == "":
			live = fmt.Sprintf("不明（PID %d; 旧Nix記録にCDHashなし）", run.PID)
		case run.Found && !strings.EqualFold(run.CDHash, rec.BundleCDHash):
			live = fmt.Sprintf("不明/未検証の実行版差分（PID %d; Nix復元=%s build %s）", run.PID, rec.BundleVersion, rec.BundleBuild)
		case run.Found:
			live = fmt.Sprintf("Nix記録と一致（PID %d、%s build %s）", run.PID, rec.BundleVersion, rec.BundleBuild)
		}
		placement := "NixMug配置"
		if rec.Placement == "external" {
			placement = "外部.app(read-only): " + rec.InstalledPath
		}
		fmt.Printf("%s: 管理場所=%s; 起動中=%s; ディスク=%s; Nix復元=%s build %s\n", name, placement, live, disk, rec.BundleVersion, rec.BundleBuild)
		if source := appSourceSummary(rec); source != "" {
			fmt.Printf("\t配布元記録: %s\n", source)
		}
		diskDrift := strings.Contains(disk, "未検証の差分あり")
		liveConflict := strings.Contains(live, "未検証") || strings.Contains(live, "不明") || strings.Contains(live, "別物")
		if liveConflict {
			fmt.Println("\t対処: 起動中コードの場所や識別情報が一致しません。状態を再確認し、同じbundle IDのアプリを終了してから `mug sync` を再実行してください。別パスのプロセスにはadoptを使えません。")
		} else if diskDrift && (name == "nani" || name == "paco") {
			fmt.Printf("\t対処: 既存アプリとNix記録を維持します。ディスク版が公式配布物と一致する場合だけ `mug app adopt %s` で検証・採用できます。\n", name)
		} else if diskDrift {
			fmt.Println("\t対処: 既存アプリとNix記録を維持します。ディスク版の不明点を確認してから操作してください。")
		}
	}
}

func sortedAppNames(apps map[string]appRecord) []string {
	names := make([]string, 0, len(apps))
	for name := range apps {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func pathWithin(root, path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
