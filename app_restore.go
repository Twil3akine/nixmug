package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

type appRestoreJournal struct {
	Version      int       `json:"version"`
	Name         string    `json:"name"`
	Phase        string    `json:"phase"`
	TargetPath   string    `json:"target_path"`
	StagingDir   string    `json:"staging_dir"`
	StagingPath  string    `json:"staging_path"`
	Before       appRecord `json:"before"`
	After        appRecord `json:"after"`
	BeforeCDHash string    `json:"before_cdhash"`
	BeforeDigest string    `json:"before_digest"`
	AfterCDHash  string    `json:"after_cdhash"`
	AfterDigest  string    `json:"after_digest"`
}

var appRestoreJournalWriter = writeAppRestoreJournal
var appRestoreJournalRemover = removeAppRestoreJournal
var appRestoreDirectoryRemover = os.RemoveAll
var appRestoreDMGVerifier = verifyDMGIdentity
var appRestorePin = ensureAppPinned

func confirmAppRestore() bool {
	fmt.Print("置換する場合は yes と入力してください: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return err == nil && strings.TrimSpace(line) == "yes"
}

func appRestoreJournalPath(dir, name string) string {
	return filepath.Join(dir, "restore-"+name+".json")
}

func refusePendingAppRestore(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "restore-") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, statErr := os.Lstat(path)
		if statErr != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
			return fmt.Errorf("復元journal %s を安全に確認できません。journalと両bundleを残し、手動復旧してください", entry.Name())
		}
		return fmt.Errorf("復元journal %s が残っています。journalと両bundleを残し、手動復旧してください", entry.Name())
	}
	return nil
}

func writeAppRestoreJournal(path string, journal appRestoreJournal) error {
	data, err := json.MarshalIndent(journal, "", "  ")
	if err != nil {
		return err
	}
	if journal.Phase == "prepared" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		if _, err := f.Write(append(data, '\n')); err != nil {
			f.Close()
			return err
		}
		if err := f.Sync(); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		dir, err := os.Open(filepath.Dir(path))
		if err != nil {
			return err
		}
		defer dir.Close()
		return dir.Sync()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".restore-journal-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func removeAppRestoreJournal(path string) error {
	if err := os.Remove(path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func restoreApp(name string, previous bool) int {
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "アプリ復元にはApple Silicon macOS+cgoが必要です")
		return 1
	}
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		printError("アプリ領域を確認できません", err)
		return 1
	}
	if err := refusePendingAppRestore(dir); err != nil {
		printError("未完了のアプリ復元があります", err)
		return 1
	}
	statePath := filepath.Join(dir, "apps.json")
	state, err := readAppState(statePath)
	if err != nil {
		printError("アプリ記録を確認できません", err)
		return 1
	}
	current, ok := state.Apps[name]
	if !ok {
		fmt.Fprintf(os.Stderr, "%s: 管理記録がありません\n", name)
		return 1
	}
	if err := validateAppRecord(current, roots, dest); err != nil {
		printError("管理記録を検証できません", err)
		return 1
	}
	selected := current
	if previous {
		if current.Previous == nil {
			fmt.Fprintf(os.Stderr, "%s: 復元可能な前回版がありません。アプリ状態は変更していません\n", name)
			return 1
		}
		selected = *current.Previous
		if selected.Previous != nil || validateAppRecord(selected, roots, dest) != nil || selected.Name != current.Name || selected.BundleName != current.BundleName || selected.BundleID != current.BundleID || selected.InstalledPath != current.InstalledPath {
			fmt.Fprintln(os.Stderr, "前回版の記録が安全な復元先ではありません。状態を変更していません")
			return 1
		}
	}
	if current.Placement == "external" {
		pinned, err := appRestorePin(dir, roots, selected)
		if err != nil {
			printError("外部.appの復元用DMGを検証できません", err)
			return 1
		}
		hash, digest, err := inspectPinnedApp(pinned)
		if err != nil || !strings.EqualFold(hash, selected.BundleCDHash) || digest != selected.BundleDigest {
			fmt.Fprintln(os.Stderr, "Nix固定DMGの.appが記録と一致しません。既存.appは変更しません")
			return 1
		}
		fmt.Printf("外部.appは変更しません。再検証済み復元DMG: %s\n", pinned.StorePath)
		fmt.Printf("手動で内容を確認する場合: hdiutil attach -readonly %s\n", pinned.StorePath)
		return 0
	}
	if _, err := os.Lstat(current.InstalledPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "%s: 配置先にアプリがありません。`mug app sync %s` で欠損版を復元してください\n", name, name)
		} else {
			printError("配置先を確認できません", err)
		}
		return 1
	}
	info, err := os.Lstat(current.InstalledPath)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		fmt.Fprintln(os.Stderr, "配置先が通常の管理.appではありません。置き換えません")
		return 1
	}
	if err := rejectEscapingSymlinks(current.InstalledPath); err != nil {
		printError("配置bundleのリンクを安全に確認できません", err)
		return 1
	}
	running, err := appRunningCode(current.BundleID)
	if err != nil || running.Found {
		if err != nil {
			printError("起動状態が不明なため復元を中止しました", err)
		} else {
			fmt.Fprintf(os.Stderr, "PID %d が起動中のため復元を中止しました\n", running.PID)
		}
		return 1
	}
	_, diskStatus := appDiskInspector(current.InstalledPath, current)
	if !strings.HasPrefix(diskStatus, "Nix記録と一致") {
		fmt.Fprintf(os.Stderr, "%s: 現在のアプリを記録と照合できません (%s)。既存アプリを置き換えません\n", name, diskStatus)
		if name == "nani" || name == "paco" {
			fmt.Fprintf(os.Stderr, "\t対処: 自己更新版を公式情報で検証して `mug app adopt %s` した後、`mug app restore %s --previous` を実行してください\n", name, name)
		}
		return 1
	}
	if !previous {
		fmt.Printf("%s: ディスク版は記録済み復元版 %s (%s build %s) と一致しています。変更はありません\n", name, current.Version, current.BundleVersion, current.BundleBuild)
		return 0
	}

	fmt.Printf("復元対象: %s\n現在の版: %s (%s build %s)\n復元先: %s (%s build %s)\nアプリデータや他のパスは変更しません。既存bundleだけを明示的に切り替えます。\n", name, current.Version, current.BundleVersion, current.BundleBuild, selected.Version, selected.BundleVersion, selected.BundleBuild)
	if source := appSourceSummary(current); source != "" {
		fmt.Printf("現在版の配布元: %s\n", source)
	}
	if source := appSourceSummary(selected); source != "" {
		fmt.Printf("復元先の配布元: %s\n", source)
	}
	if !appRestoreConfirm() {
		fmt.Fprintln(os.Stderr, "確認されなかったため変更していません")
		return 1
	}

	unlock, err := lockApps(dir)
	if err != nil {
		printError("アプリ操作を開始できません", err)
		return 1
	}
	defer unlock()
	if err := refusePendingAppRestore(dir); err != nil {
		printError("未完了のアプリ復元があります", err)
		return 1
	}
	lockedState, err := readAppState(statePath)
	if err != nil {
		printError("アプリ記録を再確認できません", err)
		return 1
	}
	lockedCurrent, ok := lockedState.Apps[name]
	if !ok || !reflect.DeepEqual(lockedCurrent, current) {
		fmt.Fprintln(os.Stderr, "確認後に管理記録が変わりました。再確認してから実行してください")
		return 1
	}
	if err := verifyStoppedAndMatching(current); err != nil {
		printError("確認後にアプリ状態が変わったため復元を中止しました", err)
		return 1
	}

	currentPinned, err := appRestorePin(dir, roots, current)
	if err != nil {
		printError("現在版のNix固定入力を確認できません", err)
		return 1
	}
	selectedPinned, err := appRestorePin(dir, roots, selected)
	if err != nil {
		printError("前回版のNix固定入力を確認できません", err)
		return 1
	}
	currentPinned.extraFields = current.extraFields
	selectedPinned.extraFields = selected.extraFields
	currentHash, currentDigest, err := inspectPinnedApp(currentPinned)
	if err != nil {
		printError("現在版のNix入力を再検証できません", err)
		return 1
	}
	selectedHash, selectedDigest, err := inspectPinnedApp(selectedPinned)
	if err != nil {
		printError("前回版のNix入力を再検証できません", err)
		return 1
	}
	diskHash, diskDigest, err := appBundleInspector(current.InstalledPath, currentPinned)
	if err != nil || !strings.EqualFold(diskHash, currentHash) || diskDigest != currentDigest {
		fmt.Fprintln(os.Stderr, "配置中のアプリが現在のNix入力と完全一致しません。自己更新版は `mug app adopt` 後に復元してください。既存アプリは維持しました")
		return 1
	}

	if err := ensureDirectoryChain(os.Getenv("HOME"), dest, 0700); err != nil {
		printError("アプリ配置先を確認できません", err)
		return 1
	}
	stagingDir, err := os.MkdirTemp(dest, ".nixmug-restore-"+name+"-")
	if err != nil {
		printError("復元用stageを準備できません", err)
		return 1
	}
	stagePath := filepath.Join(stagingDir, selectedPinned.BundleName)
	before := currentPinned
	before.InstalledPath, before.BundleCDHash, before.BundleDigest, before.Previous = current.InstalledPath, currentHash, currentDigest, nil
	after := selectedPinned
	after.InstalledPath, after.BundleCDHash, after.BundleDigest = current.InstalledPath, selectedHash, selectedDigest
	after.Previous = &before
	journalPath := appRestoreJournalPath(dir, name)
	journal := appRestoreJournal{Version: 1, Name: name, Phase: "prepared", TargetPath: current.InstalledPath, StagingDir: stagingDir, StagingPath: stagePath, Before: before, After: after, BeforeCDHash: currentHash, BeforeDigest: currentDigest, AfterCDHash: selectedHash, AfterDigest: selectedDigest}
	if err := appRestoreJournalWriter(journalPath, journal); err != nil {
		if cleanupErr := appRestoreDirectoryRemover(stagingDir); cleanupErr != nil {
			fmt.Fprintf(os.Stderr, "復元journalを保存できず、空のstageも片付けられませんでした: %v; %v\n", err, cleanupErr)
		} else if _, journalErr := os.Lstat(journalPath); journalErr == nil {
			fmt.Fprintf(os.Stderr, "復元journalを確実に保存できず、journalが残りました。アプリは変更していません。手動でjournalを確認してください: %v\n", err)
		} else {
			printError("復元journalを保存できません", err)
		}
		return 1
	}
	preSwapCleanup := func(cause error) int {
		if cleanupErr := appRestoreDirectoryRemover(stagingDir); cleanupErr != nil {
			fmt.Fprintf(os.Stderr, "%s: %v。stageとjournalを残しました。手動復旧してください: %v\n", name, cause, cleanupErr)
			return 1
		}
		if removeErr := appRestoreJournalRemover(journalPath); removeErr != nil {
			fmt.Fprintf(os.Stderr, "%s: %v。journalを削除できません。手動復旧してください: %v\n", name, cause, removeErr)
			return 1
		}
		fmt.Fprintf(os.Stderr, "%s: %v。既存アプリは変更していません\n", name, cause)
		return 1
	}
	if err := appRestoreMaterializer(selectedPinned, roots, dest, stagePath); err != nil {
		return preSwapCleanup(fmt.Errorf("前回版を検証・配置できません: %w", err))
	}
	stageHash, stageDigest, err := appBundleInspector(stagePath, selectedPinned)
	if err != nil || !strings.EqualFold(stageHash, selectedHash) || stageDigest != selectedDigest {
		return preSwapCleanup(errors.New("配置stageが検証済み前回版と一致しません"))
	}
	if err := verifyStoppedAndMatching(current); err != nil {
		return preSwapCleanup(fmt.Errorf("配置直前に現在版が変化しました: %w", err))
	}
	checkHash, checkDigest, err := appBundleInspector(current.InstalledPath, currentPinned)
	if err != nil || !strings.EqualFold(checkHash, currentHash) || checkDigest != currentDigest {
		return preSwapCleanup(errors.New("配置直前に現在版が変化しました"))
	}
	if err := appBundleSwap(stagePath, current.InstalledPath); err != nil {
		stillOldHash, stillOldDigest, oldErr := appBundleInspector(current.InstalledPath, currentPinned)
		stillStageHash, stillStageDigest, stageErr := appBundleInspector(stagePath, selectedPinned)
		if oldErr == nil && stageErr == nil && strings.EqualFold(stillOldHash, currentHash) && stillOldDigest == currentDigest && strings.EqualFold(stillStageHash, selectedHash) && stillStageDigest == selectedDigest {
			return preSwapCleanup(fmt.Errorf("同一volumeの安全なswapが失敗しました: %w", err))
		}
		fmt.Fprintf(os.Stderr, "%s: swap結果が不明です。両bundleとjournalを残しました。手動復旧してください: %v\n", name, err)
		return 1
	}
	if err := verifySwappedRestore(journal); err != nil {
		return rollbackRestore(journalPath, journal, err)
	}
	journal.Phase = "swapped"
	if err := appRestoreJournalWriter(journalPath, journal); err != nil {
		return rollbackRestore(journalPath, journal, fmt.Errorf("swap後journalを更新できません: %w", err))
	}
	if run, runErr := appRunningCode(current.BundleID); runErr != nil || run.Found {
		fmt.Fprintf(os.Stderr, "%s: swap直後に起動状態が変わりました。両bundleと復旧journalを残し、終了後に手動確認してください\n", name)
		return 1
	}
	if err := verifySwappedRestore(journal); err != nil {
		return rollbackRestore(journalPath, journal, fmt.Errorf("記録保存直前のbundle再照合に失敗しました: %w", err))
	}
	lockedState.Apps[name] = after
	if err := appRestoreStateWriter(statePath, lockedState); err != nil {
		return rollbackRestore(journalPath, journal, fmt.Errorf("アプリ記録を保存できません: %w", err))
	}
	if run, runErr := appRunningCode(current.BundleID); runErr != nil || run.Found {
		fmt.Fprintf(os.Stderr, "%s: 記録更新後に起動状態が変わりました。新しい記録と両bundle、復旧journalを残し、終了後に手動確認してください\n", name)
		return 1
	}
	journal.Phase = "committed"
	if err := appRestoreJournalWriter(journalPath, journal); err != nil {
		fmt.Fprintf(os.Stderr, "%s: 版の切替は記録しましたが、復旧journalを確定できません。両bundleとjournalを残し、手動確認してください: %v\n", name, err)
		return 1
	}
	if err := verifySwappedRestore(journal); err != nil {
		fmt.Fprintf(os.Stderr, "%s: 切替後にbundleが変化しました。stageと復旧journalを残し、手動確認してください: %v\n", name, err)
		return 1
	}
	if err := appRestoreDirectoryRemover(stagingDir); err != nil {
		fmt.Fprintf(os.Stderr, "%s: 版の切替は完了しましたが旧bundleのstageを片付けられません。journalとstageを残しました: %v\n", name, err)
		return 1
	}
	if err := appRestoreJournalRemover(journalPath); err != nil {
		fmt.Fprintf(os.Stderr, "%s: 版の切替は完了しましたがjournalを削除できません。手動確認してください: %v\n", name, err)
		return 1
	}
	fmt.Printf("%s: %s (%s build %s) に明示的に切り替えました。以前の版も復元記録に保持しています\n", name, after.Version, after.BundleVersion, after.BundleBuild)
	return 0
}

func verifyStoppedAndMatching(rec appRecord) error {
	running, err := appRunningCode(rec.BundleID)
	if err != nil {
		return err
	}
	if running.Found {
		return fmt.Errorf("アプリが起動中です (PID %d)", running.PID)
	}
	_, status := appDiskInspector(rec.InstalledPath, rec)
	if !strings.HasPrefix(status, "Nix記録と一致") {
		return fmt.Errorf("現物がNix復元記録と一致しません: %s", status)
	}
	return nil
}

func inspectPinnedApp(rec appRecord) (string, string, error) {
	if !filepath.IsAbs(rec.StorePath) || !strings.HasPrefix(filepath.Clean(rec.StorePath), "/nix/store/") {
		return "", "", errors.New("Nix store pathが不正です")
	}
	d := appDistribution{Name: rec.Name, BundleName: rec.BundleName, Version: rec.Version, DMGURL: rec.SourceURL, DMGSize: rec.DMGSize, DMGSHA256: rec.DMGSHA256, DMGSHA512: rec.DMGSHA512, BundleID: rec.BundleID, BundleVersion: rec.BundleVersion, BundleBuild: rec.BundleBuild, Architectures: append([]string(nil), rec.Architectures...), MinimumOS: rec.MinimumOS, SignatureTeamID: rec.TeamID, AdHocSignature: rec.AdHoc, SparklePublicKey: rec.SparklePublicKey, SparkleEd25519: rec.SparkleEd25519}
	if err := appRestoreDMGVerifier(rec.StorePath, d); err != nil {
		return "", "", fmt.Errorf("固定DMGが記録と一致しません: %w", err)
	}
	hash, digest, err := appCandidateInspector(rec.StorePath, rec)
	if err != nil {
		return "", "", err
	}
	if rec.BundleCDHash != "" && !strings.EqualFold(hash, rec.BundleCDHash) {
		return "", "", errors.New("Nix DMGのCDHashが記録と一致しません")
	}
	if rec.BundleDigest != "" && digest != rec.BundleDigest {
		return "", "", errors.New("Nix DMGのbundle内容が記録と一致しません")
	}
	return hash, digest, nil
}

func verifySwappedRestore(j appRestoreJournal) error {
	h, d, err := appBundleInspector(j.TargetPath, j.After)
	if err != nil || !strings.EqualFold(h, j.AfterCDHash) || d != j.AfterDigest {
		return errors.New("公開先が検証済みの復元版と一致しません")
	}
	h, d, err = appBundleInspector(j.StagingPath, j.Before)
	if err != nil || !strings.EqualFold(h, j.BeforeCDHash) || d != j.BeforeDigest {
		return errors.New("stage側のbundleが現在版と一致しません")
	}
	return nil
}

func rollbackRestore(journalPath string, journal appRestoreJournal, cause error) int {
	// Never swap blindly: a self-updater or outside actor may have changed either path.
	if running, err := appRunningCode(journal.Before.BundleID); err != nil || running.Found {
		fmt.Fprintf(os.Stderr, "%s: %v。起動状態が不明または実行中のため逆交換しません。両bundleと復旧journalを残し、手動復旧してください\n", journal.Name, cause)
		return 1
	}
	if err := verifySwappedRestore(journal); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v。逆交換前検証に失敗しました。両bundleとjournalを残し、手動復旧してください: %v\n", journal.Name, cause, err)
		return 1
	}
	if err := appBundleSwap(journal.StagingPath, journal.TargetPath); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v。逆交換に失敗しました。両bundleと復旧journalを残し、手動復旧してください: %v\n", journal.Name, cause, err)
		return 1
	}
	oldHash, oldDigest, oldErr := appBundleInspector(journal.TargetPath, journal.Before)
	newHash, newDigest, newErr := appBundleInspector(journal.StagingPath, journal.After)
	if oldErr != nil || newErr != nil || !strings.EqualFold(oldHash, journal.BeforeCDHash) || oldDigest != journal.BeforeDigest || !strings.EqualFold(newHash, journal.AfterCDHash) || newDigest != journal.AfterDigest {
		fmt.Fprintf(os.Stderr, "%s: 逆交換後の照合に失敗しました。両bundleと復旧journalを残し、手動復旧してください\n", journal.Name)
		return 1
	}
	if err := appRestoreDirectoryRemover(journal.StagingDir); err != nil {
		fmt.Fprintf(os.Stderr, "%s: 元の版へ戻しましたがstageを片付けられません。journalとstageを残しました: %v\n", journal.Name, err)
		return 1
	}
	if err := appRestoreJournalRemover(journalPath); err != nil {
		fmt.Fprintf(os.Stderr, "%s: 元の版へ戻しましたがjournalを削除できません。手動確認してください: %v\n", journal.Name, err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "%s: %v。逆交換で元の版に戻しました。既存アプリ記録を維持しています\n", journal.Name, cause)
	return 1
}
