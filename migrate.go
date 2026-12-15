package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
)

type npmMigrationCandidate struct {
	path     string
	metadata candidateMetadata
}

func migrateCommand(args []string) int {
	command, fromPath, nixAttribute, apply, err := parseMigrationArgs(args)
	if err != nil {
		return usageError(err.Error())
	}
	paths, err := pathsForUser()
	if err != nil {
		printError("ユーザー状態の場所を確認できません", err)
		return 1
	}
	state, err := loadState(paths)
	if err != nil {
		printError("ユーザー状態を読み込めませんでした", err)
		return 1
	}
	code := previewMigration(paths, state, command, fromPath, nixAttribute)
	if code != 0 || !apply {
		return code
	}
	if fromPath == "" {
		fmt.Fprintln(os.Stderr, "実行には --from で移行する npm 候補を明示してください。変更はありません。")
		return 1
	}
	confirmation := bufio.NewReader(os.Stdin)
	if !confirmMigration(confirmation) {
		fmt.Println("移行を取り消しました。変更はありません。")
		return 0
	}
	return applyMigration(command, fromPath, nixAttribute, confirmation)
}

func parseMigrationArgs(args []string) (command, fromPath, nixAttribute string, apply bool, err error) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		return "", "", "", false, errors.New("migrate には有効なコマンド名が必要です")
	}
	command = args[0]
	if !validCommand(command) {
		return "", "", "", false, errors.New("migrate には有効なコマンド名が必要です")
	}
	seen := map[string]bool{}
	for i := 1; i < len(args); i++ {
		flag := args[i]
		if flag == "--apply" {
			if seen[flag] {
				return "", "", "", false, errors.New("--apply は1回だけ指定できます")
			}
			seen[flag] = true
			apply = true
			continue
		}
		if flag != "--from" && flag != "--to" {
			return "", "", "", false, fmt.Errorf("migrate のオプションが不正です: %s", flag)
		}
		if seen[flag] || i+1 >= len(args) {
			return "", "", "", false, fmt.Errorf("%s には値を1つ指定してください", flag)
		}
		seen[flag] = true
		i++
		value := args[i]
		switch flag {
		case "--from":
			if !filepath.IsAbs(value) || filepath.Clean(value) != value || filepath.Base(value) != command {
				return "", "", "", false, errors.New("--from にはコマンド名と一致する絶対パスを指定してください")
			}
			fromPath = value
		case "--to":
			if !validName(value) {
				return "", "", "", false, errors.New("--to には有効な Nix 属性名を指定してください")
			}
			nixAttribute = value
		}
	}
	if nixAttribute == "" {
		nixAttribute = command
	}
	return command, fromPath, nixAttribute, apply, nil
}

func confirmMigration(input *bufio.Reader) bool {
	fmt.Fprint(os.Stderr, "表示内容を確認しましたか。選択した npm コマンド入口を切り替えますか? [yes/no] ")
	return confirmMigrationPrompt(input)
}

func confirmOlderMigration(input *bufio.Reader, npmVersion, nixVersion string) bool {
	fmt.Fprintf(os.Stderr, "警告: 準備した Nix 版 %s は npm 版 %s より古い数値版です。古い版へ切り替えてよいですか? [yes/no] ", nixVersion, npmVersion)
	return confirmMigrationPrompt(input)
}

func confirmMigrationPrompt(input *bufio.Reader) bool {
	answer, err := input.ReadString('\n')
	return (err == nil || errors.Is(err, io.EOF)) && strings.EqualFold(strings.TrimSpace(answer), "yes")
}

func previewMigration(paths userPaths, state lockState, command, fromPath, nixAttribute string) int {
	if fromPath != "" {
		if canonical, err := canonicalBinPath(fromPath); err == nil {
			fromPath = canonical
		}
	}
	candidates := pathCandidates(command)
	npmCandidates := make([]npmMigrationCandidate, 0)
	for _, candidate := range candidates {
		normalized, err := normalizeCandidatePath(candidate)
		if err != nil {
			continue
		}
		metadata := inspectPathCandidate(paths, state, normalized)
		if metadata.Owner != ownerNPM {
			continue
		}
		absolute := normalized.path
		duplicate := false
		for _, previous := range npmCandidates {
			if previous.path == absolute {
				duplicate = true
				break
			}
		}
		if !duplicate {
			npmCandidates = append(npmCandidates, npmMigrationCandidate{path: absolute, metadata: metadata})
		}
	}

	fmt.Printf("%s の npm グローバルCLI移行プレビュー\n", command)
	fmt.Printf("Nix 属性: %s\n", nixAttribute)
	fmt.Printf("移行後の公開先: %s\n", filepath.Join(paths.BinDir, command))
	fmt.Println("このプレビューは対象CLIや npm を実行せず、ファイルと管理記録だけを読み取ります。")
	fmt.Println("npm package と設定は残し、選択したコマンド入口だけを切り替える予定です。")
	if len(npmCandidates) == 0 {
		fmt.Println("npm グローバル候補: ありません（現在の PATH 上で確認できる候補がありません）")
		fmt.Println("復旧: 変更はありません。PATH と mug doctor の候補を確認してください。")
		return 1
	}

	selected := -1
	if fromPath != "" {
		for i, candidate := range npmCandidates {
			if candidate.path == fromPath {
				selected = i
				break
			}
		}
		if selected < 0 {
			fmt.Printf("指定した --from は確認済みの npm 候補ではありません: %s\n", fromPath)
			fmt.Println("復旧: 変更はありません。表示された npm 候補の絶対パスを指定してください。")
			return 1
		}
	} else if len(npmCandidates) == 1 {
		selected = 0
	}

	for i, candidate := range npmCandidates {
		label := "移行後も残す候補"
		if i == selected {
			label = "選択候補"
		}
		prefix := filepath.Dir(filepath.Dir(candidate.path))
		fmt.Printf("npm候補 #%d (%s): %s\n", i+1, label, candidate.path)
		fmt.Printf("  prefix: %s / package: %s / version: %s\n", prefix, candidate.metadata.Package, candidate.metadata.Version)
	}
	if selected < 0 {
		fmt.Println("移行対象: 未選択です。1件を --from で指定してください。")
		fmt.Println("復旧: 変更はありません。選択を誤った場合は別の --from で再実行してください。")
		return 0
	}

	chosen := npmCandidates[selected]
	future, explanation := migrationPathWinner(paths, command, chosen.path)
	destination := filepath.Join(paths.BinDir, command)
	destinationBlocked := false
	if _, err := os.Lstat(destination); err == nil {
		destinationBlocked = true
		future = "移行不可（公開先に既存項目があります）"
		explanation = "NixMug の公開先を上書きしません"
	} else if !errors.Is(err, os.ErrNotExist) {
		destinationBlocked = true
		future = "不明"
		explanation = "NixMug の公開先を確認できません"
	}
	fmt.Printf("移行対象: %s\n", chosen.path)
	fmt.Printf("PATH上で選ばれる予定: %s\n", future)
	fmt.Printf("PATHの確認: %s\n", explanation)
	fmt.Println("注意: PATH の優先順、Nix のビルド結果、選択元リンクの状態は実行直前に再確認が必要です。")
	fmt.Println("復旧: 切替に失敗した場合は選択元のリンクを戻し、NixMug の公開リンクと一時 GC root を片付けます。")
	fmt.Println("状態保存後の中断: mug sync はNixMugの公開リンクを再構築し、mug remove は元のnpm binリンクを復元します。")
	if destinationBlocked {
		fmt.Println("実行できません: 公開先を確認または整理してからプレビューをやり直してください。")
	} else {
		fmt.Printf("実行: mug migrate %s --from %s --to %s --apply\n", shellQuote(command), shellQuote(chosen.path), shellQuote(nixAttribute))
	}
	return 0
}

func applyMigration(command, fromPath, nixAttribute string, confirmation *bufio.Reader) int {
	canonicalSource, err := canonicalBinPath(fromPath)
	if err != nil {
		printError("選択した npm bin ディレクトリを確認できません", err)
		return 1
	}
	fromPath = canonicalSource
	if err := requireNix(); err != nil {
		printError("Nix が必要です。変更は行っていません", err)
		return 1
	}
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()
	if _, exists := state.Packages[nixAttribute]; exists {
		fmt.Fprintf(os.Stderr, "%s はすでに NixMug で管理されています。変更はありません。\n", nixAttribute)
		return 1
	}
	if _, exists := findCommandOwner(state, command); exists {
		fmt.Fprintf(os.Stderr, "%s は別の NixMug パッケージが管理しています。変更はありません。\n", command)
		return 1
	}
	if winner, _ := migrationPathWinner(paths, command, fromPath); winner != filepath.Join(paths.BinDir, command) {
		fmt.Fprintf(os.Stderr, "移行後も別の PATH 候補が先に選ばれるため移行できません (%s)。PATH を確認してください。変更はありません。\n", winner)
		return 1
	}
	backup, _, err := verifyMigrationSource(paths, state, command, fromPath)
	if err != nil {
		printError("選択した npm 候補を安全に切り替えられません。変更はありません", err)
		return 1
	}
	if _, err := os.Lstat(filepath.Join(paths.BinDir, command)); err == nil {
		fmt.Fprintf(os.Stderr, "NixMug の公開先に既存のファイルまたはリンクがあります: %s。変更はありません。\n", filepath.Join(paths.BinDir, command))
		return 1
	} else if !errors.Is(err, os.ErrNotExist) {
		printError("NixMug の公開先を確認できません。変更はありません", err)
		return 1
	}
	stateExisted := true
	if _, err := os.Lstat(paths.LockFile); errors.Is(err, os.ErrNotExist) {
		stateExisted = false
	} else if err != nil {
		printError("ユーザー状態ファイルを確認できません。変更はありません", err)
		return 1
	}

	revision, err := latestRevision()
	if err != nil {
		printError("最新の nixpkgs を取得できませんでした。変更はありません", err)
		return 1
	}
	rootName, err := uniqueRootName(paths, nixAttribute, revision)
	if err != nil {
		printError("一時 GC root 名を準備できません。変更はありません", err)
		return 1
	}
	newRecord, err := buildPackageAt(paths, nixAttribute, revision, rootName, "")
	if err != nil {
		printError("Nix パッケージの準備に失敗しました。npm のコマンド入口は変更していません", err)
		return 1
	}
	if len(newRecord.Commands) != 1 || newRecord.Commands[0] != command {
		discardMigrationRoot(paths, nixAttribute, newRecord)
		fmt.Fprintf(os.Stderr, "Nix パッケージ %s が公開するコマンドは %s だけではありません。未対応のため移行を中止し、npm は変更していません。\n", nixAttribute, command)
		return 1
	}
	nixVersion := nixOutputVersion(nixAttribute, filepath.Join(newRecord.Output, "bin", command))
	fmt.Printf("移行前の版確認: npm版 %s → 準備した Nix 実版 %s\n", migrationVersionLabel(backup.Version), migrationVersionLabel(nixVersion))
	if older, comparable := migrationNixVersionIsOlder(backup.Version, nixVersion); comparable && older {
		if !confirmOlderMigration(confirmation, backup.Version, nixVersion) {
			discardMigrationRoot(paths, nixAttribute, newRecord)
			fmt.Println("古い Nix 版への切替を取り消しました。npm の入口と管理状態は変更していません。")
			return 0
		}
	}
	if err := checkMigrationConflicts(paths, nixAttribute, command, state, fromPath); err != nil {
		discardMigrationRoot(paths, nixAttribute, newRecord)
		printError("移行を中止しました。npm のコマンド入口は変更していません", err)
		return 1
	}
	backup, _, err = verifyMigrationSource(paths, state, command, fromPath)
	if err != nil {
		discardMigrationRoot(paths, nixAttribute, newRecord)
		printError("選択した npm 候補が準備中に変わりました。変更はありません", err)
		return 1
	}
	publicPath := filepath.Join(paths.BinDir, command)
	target := commandTarget(paths, nixAttribute, newRecord, command)
	newRecord.Migration = &backup
	updated := cloneState(state)
	updated.Packages[nixAttribute] = newRecord
	if err := saveState(paths, updated); err != nil {
		discardMigrationRoot(paths, nixAttribute, newRecord)
		printError("NixMug の状態を保存できませんでした。npm は変更していません", err)
		return 1
	}
	if err := os.Symlink(target, publicPath); err != nil {
		rollbackErr := rollbackMigration(paths, state, updated, stateExisted, newRecord, publicPath, target)
		if rollbackErr != nil {
			printError("NixMug の公開リンクを作成できず、自動復旧も完了しませんでした", errors.Join(err, rollbackErr))
		} else {
			printError("NixMug の公開リンクを作成できず、変更を戻しました", err)
		}
		return 1
	}

	if err := removeMigrationSource(backup, os.Geteuid()); err != nil {
		if verifyMigrationSourceIdentity(backup, os.Geteuid()) == nil {
			rollbackErr := rollbackMigration(paths, state, updated, stateExisted, newRecord, publicPath, target)
			if rollbackErr != nil {
				printError("選択した npm リンクを切り替えられず、自動復旧も完了しませんでした", errors.Join(err, rollbackErr))
			} else {
				printError("選択した npm リンクを切り替えられず、変更を戻しました", err)
			}
		} else {
			fmt.Fprintf(os.Stderr, "npm の元リンクを再確認できないためNixMugの公開リンクと復旧記録を残しました。npm bin パス %s と NixMug の公開先 %s を確認し、復旧後に mug remove %s を実行してください（切替時のエラー: %v）。\n", backup.Path, publicPath, shellQuote(nixAttribute), err)
		}
		return 1
	}
	selected, err := migrationSelectedNix(paths, nixAttribute, command, newRecord)
	if err != nil || !selected {
		restoreErr := restoreMigrationSource(backup, os.Geteuid())
		if restoreErr != nil {
			fmt.Fprintf(os.Stderr, "切替後の確認に失敗しましたが、npm 元リンクを復元できないためNixMugの公開リンクと復旧記録を残しました。npm bin パス %s と NixMug の公開先 %s を確認し、復旧後に mug remove %s を実行してください（復元エラー: %v）。\n", backup.Path, publicPath, shellQuote(nixAttribute), restoreErr)
			return 1
		}
		rollbackErr := rollbackMigration(paths, state, updated, stateExisted, newRecord, publicPath, target)
		if rollbackErr != nil {
			fmt.Fprintf(os.Stderr, "切替後の確認に失敗し、元リンクは復元しましたがNixMugの自動ロールバックが完了しませんでした。公開先 %s と復旧記録 %s を確認してください（ロールバック: %v）。\n", publicPath, paths.LockFile, rollbackErr)
			return 1
		}
		fmt.Fprintln(os.Stderr, "切替後に NixMug が PATH で選ばれないため、元に戻しました。")
		return 1
	}
	fmt.Printf("%s を NixMug に切り替えました (%s)。npm版 %s から Nix 実版 %s へ入口を切り替え、npm package と設定は残しています。\n", command, shortRevision(revision), migrationVersionLabel(backup.Version), migrationVersionLabel(nixVersion))
	fmt.Printf("復旧: mug remove %s は、元の npm bin リンクが空いていて所有を確認できる場合に復元します。\n", shellQuote(nixAttribute))
	return 0
}

func migrationVersionLabel(version string) string {
	if version == "" {
		return "不明"
	}
	return version
}

// Only compare stable numeric x.y.z versions; prereleases and unusual versions
// remain unknown so the migration never labels them as a downgrade by guessing.
func migrationNixVersionIsOlder(npmVersion, nixVersion string) (older, comparable bool) {
	npm, npmOK := numericMigrationVersion(npmVersion)
	nix, nixOK := numericMigrationVersion(nixVersion)
	if !npmOK || !nixOK {
		return false, false
	}
	for i := range npm {
		if nix[i] != npm[i] {
			return nix[i] < npm[i], true
		}
	}
	return false, true
}

func numericMigrationVersion(version string) ([3]uint64, bool) {
	var parsed [3]uint64
	if knownVersion(version) == "" {
		return parsed, false
	}
	parts := strings.Split(version, ".")
	if len(parts) != len(parsed) {
		return parsed, false
	}
	for i, part := range parts {
		value, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return [3]uint64{}, false
		}
		parsed[i] = value
	}
	return parsed, true
}

func checkMigrationConflicts(paths userPaths, nixAttribute, command string, state lockState, sourcePath string) error {
	if command == "mug" || command == "nixmug" {
		return fmt.Errorf("%s は予約されたコマンド名です", command)
	}
	if _, exists := state.Packages[nixAttribute]; exists {
		return fmt.Errorf("Nix 属性 %s はすでに管理されています", nixAttribute)
	}
	if owner, exists := findCommandOwner(state, command); exists {
		return fmt.Errorf("%s はパッケージ %s が管理しています", command, owner)
	}
	future, _ := migrationPathWinner(paths, command, sourcePath)
	if future != filepath.Join(paths.BinDir, command) {
		return fmt.Errorf("移行後も別の PATH 候補が先に選ばれます (%s)", future)
	}
	if _, err := os.Lstat(filepath.Join(paths.BinDir, command)); err == nil {
		return fmt.Errorf("NixMug の公開先に既存項目があります: %s", filepath.Join(paths.BinDir, command))
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func verifyMigrationSource(paths userPaths, state lockState, command, sourcePath string) (npmMigrationBackup, candidateMetadata, error) {
	if !filepath.IsAbs(sourcePath) || filepath.Clean(sourcePath) != sourcePath || filepath.Base(sourcePath) != command {
		return npmMigrationBackup{}, candidateMetadata{}, errors.New("選択元パスが不正です")
	}
	var selected *pathCandidate
	for _, candidate := range pathCandidates(command) {
		absolute, err := canonicalBinPath(candidate.path)
		if err == nil && filepath.Clean(absolute) == sourcePath {
			copy, normalizeErr := normalizeCandidatePath(candidate)
			if normalizeErr != nil {
				continue
			}
			selected = &copy
			break
		}
	}
	if selected == nil {
		return npmMigrationBackup{}, candidateMetadata{}, errors.New("選択元が現在の PATH 候補ではありません")
	}
	metadata := inspectPathCandidate(paths, state, *selected)
	if metadata.Owner != ownerNPM || metadata.Package == "" || metadata.Version == "" {
		return npmMigrationBackup{}, candidateMetadata{}, errors.New("npm の所有元・パッケージ・版を確認できません")
	}
	linkInfo, err := os.Lstat(sourcePath)
	if err != nil || linkInfo.Mode()&os.ModeSymlink == 0 {
		return npmMigrationBackup{}, candidateMetadata{}, errors.New("選択元は通常の symlink ではありません")
	}
	if err := verifyManagedFileOwner(linkInfo, sourcePath); err != nil {
		return npmMigrationBackup{}, candidateMetadata{}, err
	}
	if err := verifyNPMInstallOwner(sourcePath, metadata.Package, os.Geteuid()); err != nil {
		return npmMigrationBackup{}, candidateMetadata{}, err
	}
	linkTarget, err := os.Readlink(sourcePath)
	if err != nil {
		return npmMigrationBackup{}, candidateMetadata{}, err
	}
	resolvedTarget, err := filepath.EvalSymlinks(sourcePath)
	if err != nil || filepath.Clean(resolvedTarget) != filepath.Clean(selected.resolvedPath) {
		return npmMigrationBackup{}, candidateMetadata{}, errors.New("npm bin symlink の実体が診断結果と一致しません")
	}
	return npmMigrationBackup{Path: sourcePath, Target: linkTarget, ResolvedTarget: filepath.Clean(resolvedTarget), Package: metadata.Package, Version: metadata.Version}, metadata, nil
}

func removeMigrationSource(backup npmMigrationBackup, uid int) error {
	if err := verifyMigrationSourceIdentity(backup, uid); err != nil {
		return err
	}
	return os.Remove(backup.Path)
}

func verifyMigrationSourceIdentity(backup npmMigrationBackup, uid int) error {
	info, err := os.Lstat(backup.Path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return errors.New("npm bin パスが symlink ではないため変更しません")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != uid {
		return errors.New("npm bin symlink の所有者が現在のユーザーではありません")
	}
	if err := verifyNPMInstallOwner(backup.Path, backup.Package, uid); err != nil {
		return err
	}
	target, err := os.Readlink(backup.Path)
	if err != nil || target != backup.Target {
		return errors.New("npm bin symlink が診断時から変わったため変更しません")
	}
	resolved, err := filepath.EvalSymlinks(backup.Path)
	if err != nil || filepath.Clean(resolved) != backup.ResolvedTarget {
		return errors.New("npm bin symlink の実体が診断時から変わったため変更しません")
	}
	return verifyNPMBackupPackage(backup)
}

func restoreMigrationSource(backup npmMigrationBackup, uid int) error {
	if _, err := os.Lstat(backup.Path); err == nil {
		return errors.New("npm bin の元パスが埋まっているため上書きしません")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := verifyNPMBackupPackage(backup); err != nil {
		return err
	}
	if err := os.Symlink(backup.Target, backup.Path); err != nil {
		return err
	}
	if err := verifyMigrationSourceIdentity(backup, uid); err != nil {
		if removeErr := removeOwnedLink(backup.Path, backup.Target); removeErr != nil {
			return errors.Join(err, removeErr)
		}
		return err
	}
	return nil
}

func ensureMigrationSourceRestored(backup npmMigrationBackup, uid int) (bool, error) {
	if _, err := os.Lstat(backup.Path); err == nil {
		if err := verifyMigrationSourceIdentity(backup, uid); err != nil {
			return false, err
		}
		if err := verifyNPMBackupPackage(backup); err != nil {
			return false, err
		}
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := restoreMigrationSource(backup, uid); err != nil {
		return false, err
	}
	return true, nil
}

func verifyNPMBackupPackage(backup npmMigrationBackup) error {
	if err := verifyNPMInstallOwner(backup.Path, backup.Package, os.Geteuid()); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(backup.ResolvedTarget)
	if err != nil || filepath.Clean(resolved) != backup.ResolvedTarget {
		return errors.New("元の npm package bin が残っていないため復元できません")
	}
	candidate := pathCandidate{path: backup.Path, resolvedPath: backup.ResolvedTarget, state: pathCandidateExecutable, sameAs: -1}
	metadata, ok := npmMetadata(filepath.Base(backup.Path), candidate)
	if !ok || metadata.Owner != ownerNPM || metadata.Package != backup.Package || metadata.Version != backup.Version {
		return errors.New("元の npm package identity を確認できないため復元しません")
	}
	return nil
}

func verifyNPMInstallOwner(binPath, packageName string, uid int) error {
	binDir := filepath.Dir(binPath)
	binInfo, err := os.Lstat(binDir)
	if err != nil || !binInfo.IsDir() || binInfo.Mode()&os.ModeSymlink != 0 {
		return errors.New("npm global bin ディレクトリを確認できません")
	}
	stat, ok := binInfo.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != uid {
		return errors.New("npm global bin ディレクトリの所有者が現在のユーザーではありません")
	}
	prefix := filepath.Dir(binDir)
	for _, modules := range []string{filepath.Join(prefix, "lib", "node_modules"), filepath.Join(prefix, "node_modules")} {
		resolvedModules, err := filepath.EvalSymlinks(modules)
		if err != nil {
			continue
		}
		packageRoot := filepath.Join(resolvedModules, filepath.FromSlash(packageName))
		info, err := os.Lstat(packageRoot)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		packageStat, ok := info.Sys().(*syscall.Stat_t)
		if ok && int(packageStat.Uid) == uid {
			return nil
		}
	}
	return errors.New("npm global package の所有者が現在のユーザーではないか確認できません")
}

func removeOwnedLink(path, target string) error {
	current, err := os.Readlink(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || current != target {
		return errors.New("リンクの所有状態が変わったため削除しません")
	}
	return os.Remove(path)
}

func discardMigrationRoot(paths userPaths, name string, record packageRecord) {
	if err := forgetRoot(paths, record.Root, record.Output); err != nil {
		reportRootCleanupFailure(paths, name, record, err)
	}
}

func rollbackMigration(paths userPaths, oldState, committedState lockState, stateExisted bool, record packageRecord, publicPath, publicTarget string) error {
	currentState, err := loadState(paths)
	if err != nil {
		return fmt.Errorf("現在の状態を確認できません: %w", err)
	}
	if !reflect.DeepEqual(currentState, committedState) {
		return errors.New("状態が移行時から変わったため上書きしません")
	}
	if err := removeOwnedLink(publicPath, publicTarget); err != nil {
		return fmt.Errorf("NixMug の公開リンクを戻せません: %w", err)
	}
	if stateExisted {
		if err := saveState(paths, oldState); err != nil {
			return fmt.Errorf("状態を戻せません: %w", err)
		}
	} else {
		info, err := os.Lstat(paths.LockFile)
		if err != nil {
			return fmt.Errorf("状態ファイルを確認できません: %w", err)
		} else if err := verifyManagedFileOwner(info, paths.LockFile); err != nil {
			return err
		} else if err := os.Remove(paths.LockFile); err != nil {
			return fmt.Errorf("新しく作成した状態ファイルを戻せません: %w", err)
		}
	}
	if err := forgetRoot(paths, record.Root, record.Output); err != nil {
		return fmt.Errorf("GC root を片付けられません: %w", err)
	}
	return nil
}

func migrationSelectedNix(paths userPaths, name, command string, record packageRecord) (bool, error) {
	for _, candidate := range pathCandidates(command) {
		if candidate.selected {
			normalized, err := normalizeCandidatePath(candidate)
			if err != nil {
				return false, err
			}
			metadata := inspectPathCandidate(paths, lockState{Version: lockVersion, Packages: map[string]packageRecord{name: record}}, candidate)
			proposed, err := canonicalBinPath(filepath.Join(paths.BinDir, command))
			return err == nil && normalized.path == proposed && metadata.Owner == ownerNixMug && metadata.Package == name, err
		}
	}
	return false, errors.New("PATH 上に実行候補がありません")
}

func migrationPathWinner(paths userPaths, command, selectedSource string) (string, string) {
	proposed := filepath.Join(paths.BinDir, command)
	proposedCanonical, err := canonicalBinPath(proposed)
	if err != nil {
		return "不明", "NixMug の公開先ディレクトリを確認できません"
	}
	selectedCanonical, err := canonicalBinPath(selectedSource)
	if err != nil {
		return "不明", "選択した npm bin ディレクトリを確認できません"
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		path, err := canonicalBinPath(filepath.Join(dir, command))
		if err != nil {
			return "不明", "PATH 候補の絶対パスを確認できません"
		}
		path = filepath.Clean(path)
		if path == selectedCanonical {
			continue
		}
		if filepath.Clean(filepath.Dir(path)) == filepath.Clean(filepath.Dir(proposedCanonical)) {
			return proposed, "NixMug の公開先がこの位置に入ります"
		}
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "不明", "PATH 上の候補を確認できません: " + path
		}
		if info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return path, "選択元を外した後も先行する実行候補があります"
		}
	}
	return "該当なし", "~/.local/bin が現在の PATH にありません"
}

func canonicalBinPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(absolute)
	suffix := make([]string, 0)
	for {
		resolved, resolveErr := filepath.EvalSymlinks(dir)
		if resolveErr == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return filepath.Join(resolved, filepath.Base(absolute)), nil
		}
		if !errors.Is(resolveErr, os.ErrNotExist) {
			return "", resolveErr
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", resolveErr
		}
		suffix = append(suffix, filepath.Base(dir))
		dir = parent
	}
}

func normalizeCandidatePath(candidate pathCandidate) (pathCandidate, error) {
	canonical, err := canonicalBinPath(candidate.path)
	if err != nil {
		return pathCandidate{}, err
	}
	candidate.path = filepath.Clean(canonical)
	return candidate, nil
}
