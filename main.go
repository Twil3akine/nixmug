package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
)

const usage = `使い方:
  nixbrew install NAME...
  nixbrew upgrade [NAME... | --all]
  nixbrew list
  nixbrew remove NAME...
  nixbrew sync
  nixbrew run NAME [ARGS...]
  nixbrew help
`

func main() {
	os.Exit(runCLI(os.Args[1:]))
}

func runCLI(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		if len(args) > 1 {
			return usageError("help に引数は指定できません")
		}
		fmt.Print(usage)
		return 0
	}

	switch args[0] {
	case "install":
		return install(args[1:])
	case "upgrade":
		return upgrade(args[1:])
	case "list":
		if len(args) != 1 {
			return usageError("list に引数は指定できません")
		}
		return listPackages()
	case "remove":
		return removePackages(args[1:])
	case "sync":
		if len(args) != 1 {
			return usageError("sync に引数は指定できません")
		}
		return syncPackages()
	case "run":
		return runPackageCLI(args[1:])
	default:
		return usageError("コマンドが分かりません: " + args[0])
	}
}

func install(names []string) int {
	if len(names) == 0 {
		return usageError("install にはパッケージ名が必要です")
	}
	valid, failed := uniqueValidNames(names)
	if len(valid) == 0 {
		return 1
	}

	unlock, packages, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()

	needLatest := false
	for _, name := range valid {
		if _, exists := packages[name]; !exists {
			needLatest = true
		}
	}
	latest := ""
	var latestErr error
	if needLatest {
		latest, latestErr = latestRevision()
		if latestErr != nil {
			printError("最新の nixpkgs を取得できませんでした", latestErr)
			failed = true
		}
	}

	for _, name := range valid {
		rev, exists := packages[name]
		if !exists {
			if latestErr != nil {
				continue
			}
			rev = latest
		}
		if err := buildPackage(name, rev); err != nil {
			printError(name+" のビルドに失敗しました", err)
			failed = true
			continue
		}
		if exists {
			fmt.Printf("%s は既存の版 %s でビルドしました\n", name, shortRevision(rev))
			continue
		}
		updated := clonePackages(packages)
		updated[name] = rev
		if err := saveLock(updated); err != nil {
			printError("ロックファイルを保存できませんでした", err)
			failed = true
			continue
		}
		packages = updated
		fmt.Printf("%s を追加しました (%s)\n", name, shortRevision(rev))
	}
	return exitCode(failed)
}

func upgrade(names []string) int {
	all := len(names) == 0
	toValidate := names
	if len(names) > 0 {
		for _, name := range names {
			if name == "--all" {
				if len(names) != 1 {
					return usageError("--all とパッケージ名は同時に指定できません")
				}
				all = true
				toValidate = nil
			}
		}
	}

	valid, failed := uniqueValidNames(toValidate)
	if all {
		valid = nil
	}
	unlock, packages, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()

	targets := valid
	if all {
		targets = sortedNames(packages)
	}
	known := make([]string, 0, len(targets))
	for _, name := range targets {
		if _, exists := packages[name]; !exists {
			fmt.Fprintf(os.Stderr, "未登録のパッケージです: %s\n", name)
			failed = true
			continue
		}
		known = append(known, name)
	}
	if len(known) == 0 {
		if !failed && all {
			fmt.Println("更新するパッケージはありません")
		}
		return exitCode(failed)
	}

	latest, err := latestRevision()
	if err != nil {
		printError("最新の nixpkgs を取得できませんでした", err)
		return 1
	}
	for _, name := range known {
		oldRev := packages[name]
		if oldRev == latest {
			fmt.Printf("%s は最新です (%s)\n", name, shortRevision(oldRev))
			continue
		}
		if err := buildPackage(name, latest); err != nil {
			printError(name+" の更新に失敗しました", err)
			failed = true
			continue
		}
		updated := clonePackages(packages)
		updated[name] = latest
		if err := saveLock(updated); err != nil {
			printError("ロックファイルを保存できませんでした", err)
			failed = true
			continue
		}
		packages = updated
		fmt.Printf("%s を更新しました (%s)\n", name, shortRevision(latest))
		if err := forgetRoot(name, oldRev); err != nil {
			printError(name+" の古い GC root を削除できませんでした", err)
			failed = true
		}
	}
	return exitCode(failed)
}

func listPackages() int {
	packages, err := loadLock()
	if err != nil {
		printError("ロックファイルを読み込めませんでした", err)
		return 1
	}
	names := sortedNames(packages)
	if len(names) == 0 {
		fmt.Println("インストール済みのパッケージはありません")
		return 0
	}
	for _, name := range names {
		fmt.Printf("%s\t%s\n", name, shortRevision(packages[name]))
	}
	return 0
}

func removePackages(names []string) int {
	if len(names) == 0 {
		return usageError("remove にはパッケージ名が必要です")
	}
	valid, failed := uniqueValidNames(names)
	if len(valid) == 0 {
		return 1
	}
	unlock, packages, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()

	for _, name := range valid {
		rev, exists := packages[name]
		if !exists {
			fmt.Fprintf(os.Stderr, "未登録のパッケージです: %s\n", name)
			failed = true
			continue
		}
		updated := clonePackages(packages)
		delete(updated, name)
		if err := saveLock(updated); err != nil {
			printError("ロックファイルを保存できませんでした", err)
			failed = true
			continue
		}
		packages = updated
		if err := forgetRoot(name, rev); err != nil {
			printError(name+" の GC root を削除できませんでした", err)
			failed = true
			continue
		}
		fmt.Printf("%s を削除しました\n", name)
	}
	return exitCode(failed)
}

func syncPackages() int {
	unlock, packages, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()

	failed := false
	for _, name := range sortedNames(packages) {
		if err := buildPackage(name, packages[name]); err != nil {
			printError(name+" のビルドに失敗しました", err)
			failed = true
			continue
		}
		fmt.Printf("%s を再ビルドしました (%s)\n", name, shortRevision(packages[name]))
	}
	if len(packages) == 0 {
		fmt.Println("再ビルドするパッケージはありません")
	}
	return exitCode(failed)
}

func runPackageCLI(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		return usageError("run にはパッケージ名が必要です")
	}
	name := args[0]
	if !validName(name) {
		fmt.Fprintf(os.Stderr, "パッケージ名が不正です: %s\n", name)
		return 1
	}
	packages, err := loadLock()
	if err != nil {
		printError("ロックファイルを読み込めませんでした", err)
		return 1
	}
	rev, exists := packages[name]
	if !exists {
		fmt.Fprintf(os.Stderr, "未登録のパッケージです: %s\n", name)
		return 1
	}
	if err := runPackage(name, rev, args[1:]); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			if exitErr.ExitCode() < 0 {
				return 1
			}
			return exitErr.ExitCode()
		}
		printError(name+" を実行できませんでした", err)
		return 1
	}
	return 0
}

func beginMutation() (func(), map[string]string, int) {
	unlock, err := lockWorkspace()
	if err != nil {
		printError("作業フォルダーをロックできませんでした", err)
		return nil, nil, 1
	}
	packages, err := loadLock()
	if err != nil {
		unlock()
		printError("ロックファイルを読み込めませんでした", err)
		return nil, nil, 1
	}
	return unlock, packages, 0
}

func uniqueValidNames(names []string) ([]string, bool) {
	seen := make(map[string]bool)
	valid := make([]string, 0, len(names))
	failed := false
	for _, name := range names {
		if !validName(name) {
			fmt.Fprintf(os.Stderr, "パッケージ名が不正です: %s\n", name)
			failed = true
			continue
		}
		if !seen[name] {
			seen[name] = true
			valid = append(valid, name)
		}
	}
	return valid, failed
}

func sortedNames(packages map[string]string) []string {
	names := make([]string, 0, len(packages))
	for name := range packages {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func clonePackages(packages map[string]string) map[string]string {
	copy := make(map[string]string, len(packages)+1)
	for name, rev := range packages {
		copy[name] = rev
	}
	return copy
}

func shortRevision(rev string) string {
	if len(rev) > 7 {
		return rev[:7]
	}
	return rev
}

func printError(message string, err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", message, err)
	} else {
		fmt.Fprintln(os.Stderr, message)
	}
}

func usageError(message string) int {
	fmt.Fprintf(os.Stderr, "%s\n\n%s", message, usage)
	return 2
}

func exitCode(failed bool) int {
	if failed {
		return 1
	}
	return 0
}
