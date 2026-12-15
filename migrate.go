package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type npmMigrationCandidate struct {
	path     string
	metadata candidateMetadata
}

func migrateCommand(args []string) int {
	command, fromPath, nixAttribute, err := parseMigrationPreviewArgs(args)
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
	return previewMigration(paths, state, command, fromPath, nixAttribute)
}

func parseMigrationPreviewArgs(args []string) (command, fromPath, nixAttribute string, err error) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		return "", "", "", errors.New("migrate には有効なコマンド名が必要です")
	}
	command = args[0]
	if !validCommand(command) {
		return "", "", "", errors.New("migrate には有効なコマンド名が必要です")
	}
	seen := map[string]bool{}
	for i := 1; i < len(args); i++ {
		flag := args[i]
		if flag != "--from" && flag != "--to" {
			return "", "", "", fmt.Errorf("migrate のオプションが不正です: %s", flag)
		}
		if seen[flag] || i+1 >= len(args) {
			return "", "", "", fmt.Errorf("%s には値を1つ指定してください", flag)
		}
		seen[flag] = true
		i++
		value := args[i]
		switch flag {
		case "--from":
			if !filepath.IsAbs(value) || filepath.Clean(value) != value || filepath.Base(value) != command {
				return "", "", "", errors.New("--from にはコマンド名と一致する絶対パスを指定してください")
			}
			fromPath = value
		case "--to":
			if !validName(value) {
				return "", "", "", errors.New("--to には有効な Nix 属性名を指定してください")
			}
			nixAttribute = value
		}
	}
	if nixAttribute == "" {
		nixAttribute = command
	}
	return command, fromPath, nixAttribute, nil
}

func previewMigration(paths userPaths, state lockState, command, fromPath, nixAttribute string) int {
	candidates := pathCandidates(command)
	npmCandidates := make([]npmMigrationCandidate, 0)
	for _, candidate := range candidates {
		metadata := inspectPathCandidate(paths, state, candidate)
		if metadata.Owner != ownerNPM {
			continue
		}
		absolute, err := filepath.Abs(candidate.path)
		if err != nil {
			continue
		}
		npmCandidates = append(npmCandidates, npmMigrationCandidate{path: filepath.Clean(absolute), metadata: metadata})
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
	fmt.Printf("移行対象: %s\n", chosen.path)
	fmt.Printf("PATH上で選ばれる予定: %s\n", future)
	fmt.Printf("PATHの確認: %s\n", explanation)
	fmt.Println("注意: PATH の優先順、Nix のビルド結果、選択元リンクの状態は実行直前に再確認が必要です。")
	fmt.Println("復旧: 切替に失敗した場合は選択元のリンクを戻し、NixMug の公開リンクと一時 GC root を片付けます。")
	fmt.Printf("実行確認: mug migrate %s --from %s --to %s --apply（#7 で実行機能を追加予定）\n", shellQuote(command), shellQuote(chosen.path), shellQuote(nixAttribute))
	return 0
}

func migrationPathWinner(paths userPaths, command, selectedSource string) (string, string) {
	proposed := filepath.Join(paths.BinDir, command)
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		path, err := filepath.Abs(filepath.Join(dir, command))
		if err != nil {
			return "不明", "PATH 候補の絶対パスを確認できません"
		}
		path = filepath.Clean(path)
		if path == selectedSource {
			continue
		}
		if filepath.Clean(filepath.Dir(path)) == filepath.Clean(paths.BinDir) {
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
