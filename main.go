package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const usage = `使い方:
  nixmug setup
  nixmug install NAME... [--as COMMAND]
  nixmug upgrade [NAME... | --all]
  nixmug rollback NAME
  nixmug list
  nixmug list --all [--json] [NAME...]
  nixmug update [--all | NAME...] [--offline | --registries] [--json]
  nixmug doctor COMMAND
  nixmug migrate COMMAND [--from ABSOLUTE_BIN_PATH] [--to NIX_ATTRIBUTE] [--apply]
  nixmug remove NAME...
  nixmug sync
  nixmug app list|install SOURCE|import PATH [--from SOURCE]|adopt NAME|sync [NAME]|restore NAME [--previous]
  nixmug run NAME [ARGS...]
  nixmug help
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
	case "setup":
		if len(args) != 1 {
			return usageError("setup に引数は指定できません")
		}
		return setupNix()
	case "install":
		return install(args[1:])
	case "upgrade":
		return upgrade(args[1:])
	case "rollback":
		if len(args) != 2 || !validName(args[1]) {
			return usageError("rollback には有効な管理名を1つ指定してください")
		}
		return rollbackPackage(args[1])
	case "list":
		if len(args) > 1 && args[1] == "--all" {
			return inventoryCLI(false, args[2:])
		}
		if len(args) != 1 {
			return usageError("list に引数は指定できません")
		}
		return listPackages()
	case "update":
		return inventoryCLI(true, args[1:])
	case "doctor":
		if len(args) != 2 || !validCommand(args[1]) {
			return usageError("doctor には有効なコマンド名を1つ指定してください")
		}
		return doctorCommand(args[1])
	case "migrate":
		return migrateCommand(args[1:])
	case "remove":
		return removePackages(args[1:])
	case "sync":
		if len(args) != 1 {
			return usageError("sync に引数は指定できません")
		}
		return syncPackages()
	case "app":
		return runAppCommand(args[1:])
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
	requests, parseFailures := parseInstallRequests(names)
	failed := len(parseFailures) != 0
	for _, parseErr := range parseFailures {
		fmt.Fprintf(os.Stderr, "%v\n", parseErr)
	}
	retryNames := make([]string, 0)
	if len(requests) == 0 {
		return 1
	}
	if err := ensureNixForInstall(); err != nil {
		printError("Nix を利用できないため install を続行しませんでした", err)
		return 1
	}
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()

	needLatest := false
	for _, request := range requests {
		if _, exists := state.Packages[installIdentity(request)]; !exists {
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

	for _, request := range requests {
		condition := request.Condition
		name := installIdentity(request)
		old, exists := state.Packages[name]
		if exists {
			if old.VersionSpec != condition.Requested || old.Alias != request.Alias || (request.Alias != "" && old.PackageName != condition.Name) {
				printError(name+" は異なる条件で管理済みのため導入しませんでした", errors.New("既存の記録と指定条件が異なります。現在の対象を削除してから再実行してください"))
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
			if err := verifyPackageRoot(paths, name, old); err != nil {
				printError(name+" の GC root を確認できません", err)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
		}
		if !exists && latestErr != nil {
			retryNames = append(retryNames, name)
			continue
		}
		newRecord := old
		if exists {
			rootPath := packageRootForRecord(paths, old)
			if _, err := os.Lstat(rootPath); errors.Is(err, os.ErrNotExist) {
				newRecord, err = buildPackageForState(paths, name, old)
				if err != nil {
					printError(name+" のビルドに失敗しました", err)
					failed = true
					retryNames = append(retryNames, name)
					continue
				}
			} else if err != nil {
				printError(name+" の GC root を確認できません", err)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
		} else {
			var buildErr error
			if condition.Kind == versionConditionNone {
				newRecord, buildErr = buildPackage(paths, name, latest)
			} else {
				var resolved resolvedPackageVersion
				binary, binaryErr := locateNixBinary()
				if binaryErr != nil {
					buildErr = binaryErr
				} else {
					resolved, buildErr = resolvePackageVersion(context.Background(), binary, latest, condition)
				}
				if buildErr == nil {
					newRecord, buildErr = buildResolvedPackage(paths, name, resolved)
					if buildErr == nil && request.Alias != "" {
						if resolved.MainProgram == "" || resolved.MainProgram == "mug" || resolved.MainProgram == "nixmug" || !contains(newRecord.Commands, resolved.MainProgram) {
							buildErr = errors.New("パッケージの主コマンドを確認できないため別名を登録しません")
							_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
						} else {
							newRecord.PackageName = condition.Name
							newRecord.Alias = request.Alias
							newRecord.Commands = []string{request.Alias}
						}
					}
				}
			}
			if buildErr != nil {
				printError(name+" の導入に失敗しました", buildErr)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
		}
		if exists && old.Migration != nil {
			newRecord.Migration = old.Migration
		}
		commands := newRecord.Commands
		if !exists {
			if err := checkPackageConflicts(paths, name, commands, state); err != nil {
				printError(name+" は登録しませんでした", err)
				printMigrationHints(paths, state, name, commands)
				failed = true
				retryNames = append(retryNames, name)
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
				continue
			}
		}
		if err := diagnosePath(paths, commands); err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", err)
		}
		rollback, err := applyPackageLinks(paths, name, optionalRecord(old, exists), newRecord, false)
		if err != nil {
			printError(name+" のコマンドを公開できません", err)
			failed = true
			retryNames = append(retryNames, name)
			if !exists {
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			}
			continue
		}
		updated := cloneState(state)
		updated.Packages[name] = newRecord
		if err := saveState(paths, updated); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				printError("コマンド公開のロールバックにも失敗しました", rollbackErr)
			}
			printError("ユーザー状態を保存できませんでした", err)
			failed = true
			retryNames = append(retryNames, name)
			if !exists {
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			}
			continue
		}
		state = updated
		rev := newRecord.Revision
		if exists {
			fmt.Printf("%s は導入済みです (%s)\n", name, shortRevision(rev))
		} else {
			fmt.Printf("%s を追加しました (%s)\n", name, shortRevision(rev))
		}
	}
	reportRetry("install", retryNames)
	return exitCode(failed)
}

func installIdentity(request installRequest) string {
	if request.Alias != "" {
		return request.Alias
	}
	return request.Condition.Name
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
	retryNames := make([]string, 0)
	if all {
		valid = nil
	}
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()
	targets := valid
	if all {
		targets = sortedNames(state.Packages)
	}
	known := make([]string, 0, len(targets))
	updateTargets := make([]string, 0, len(targets))
	for _, name := range targets {
		record, exists := state.Packages[name]
		if !exists {
			fmt.Fprintf(os.Stderr, "未登録のパッケージです: %s\n", name)
			failed = true
			continue
		}
		known = append(known, name)
		condition, err := packageRecordCondition(name, record)
		if err != nil {
			printError(name+" のバージョン指定を読み取れません", err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		if condition.Kind == versionConditionExact {
			fmt.Printf("%s は固定バージョン %s のため更新をスキップしました\n", name, record.ResolvedVersion)
			continue
		}
		updateTargets = append(updateTargets, name)
	}
	if len(updateTargets) == 0 {
		if !failed && all {
			fmt.Println("更新するパッケージはありません")
		}
		return exitCode(failed)
	}
	if err := requireNix(); err != nil {
		printError("Nix が必要です。Nix を導入してから再実行してください。変更は行っていません", err)
		return 1
	}
	latestByRef := make(map[string]string)
	latestErrors := make(map[string]error)
	for _, name := range updateTargets {
		ref := packageNixpkgsRef(state.Packages[name])
		if _, checked := latestByRef[ref]; checked {
			continue
		}
		if _, checked := latestErrors[ref]; checked {
			continue
		}
		latest, latestErr := latestRevisionForRef(ref)
		if latestErr != nil {
			latestErrors[ref] = latestErr
		} else {
			latestByRef[ref] = latest
		}
	}
	for _, name := range updateTargets {
		old := state.Packages[name]
		ref := packageNixpkgsRef(old)
		latest, latestOK := latestByRef[ref]
		if !latestOK {
			printError(name+" の nixpkgs branch を確認できません", latestErrors[ref])
			printManagedPackagePathStatus(paths, state, name)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		if err := verifyPackageRoot(paths, name, old); err != nil {
			printError(name+" の GC root を確認できません", err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		if err := diagnosePath(paths, old.Commands); err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", err)
		}
		if old.Revision == latest {
			if err := ensurePackageLinks(paths, name, old); err != nil {
				printError(name+" のコマンドを確認できません", err)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
			fmt.Printf("%s は最新です (%s)\n", name, shortRevision(old.Revision))
			continue
		}
		condition, err := packageRecordCondition(name, old)
		if err != nil {
			printError(name+" のバージョン指定を読み取れません", err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		var newRecord packageRecord
		if condition.Kind == versionConditionNone {
			rootName, rootErr := uniqueRootName(paths, name, latest)
			if rootErr != nil {
				err = rootErr
			} else {
				newRecord, err = buildPackageAt(paths, name, latest, rootName, "")
			}
		} else {
			var resolved resolvedPackageVersion
			binary, binaryErr := locateNixBinary()
			if binaryErr != nil {
				err = binaryErr
			} else {
				resolved, err = resolvePackageVersion(context.Background(), binary, latest, condition)
			}
			if err == nil && condition.Kind == versionConditionMajor && old.ResolvedVersion != "" {
				var compared int
				compared, err = compareSemver(resolved.Version, old.ResolvedVersion)
				if err == nil && compared < 0 {
					err = fmt.Errorf("更新候補 %s は現在の版 %s より古いため更新しません", resolved.Version, old.ResolvedVersion)
				}
			}
			if err == nil {
				newRecord, err = buildResolvedPackage(paths, name, resolved)
			}
		}
		if err != nil {
			printError(name+" の更新に失敗しました", err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		newRecord.NixpkgsRef = old.NixpkgsRef
		newRecord.Migration = old.Migration
		newRecord.PackageName = old.PackageName
		newRecord.Alias = old.Alias
		if old.Alias != "" {
			if !contains(newRecord.Commands, old.MainProgram) {
				printError(name+" の主コマンドを確認できません", errors.New("別名の公開を中止しました"))
				failed = true
				retryNames = append(retryNames, name)
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
				continue
			}
			newRecord.Commands = append([]string(nil), old.Commands...)
		}
		if condition.Kind == versionConditionNone {
			newRecord.Attribute = old.Attribute
			newRecord.VersionSpec = old.VersionSpec
			newRecord.ResolvedVersion = old.ResolvedVersion
			newRecord.MainProgram = old.MainProgram
		}
		oldVersion, oldKnown, oldVersionErr := evalPackageVersion(context.Background(), "nix", old.Revision, packageAttribute(name, old))
		newVersion, newKnown, newVersionErr := evalPackageVersion(context.Background(), "nix", newRecord.Revision, packageAttribute(name, newRecord))
		if oldVersionErr == nil && newVersionErr == nil && oldKnown && newKnown {
			if compared, compareErr := compareSemver(newVersion, oldVersion); compareErr == nil && compared < 0 {
				printError(name+" の更新を中止しました", fmt.Errorf("更新候補 %s は現在の版 %s より古いため更新しません。明示的な rollback のみ版を戻せます", newVersion, oldVersion))
				failed = true
				retryNames = append(retryNames, name)
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
				continue
			}
		}
		sameVersion := samePackageVersion(old, newRecord)
		if oldVersionErr == nil && newVersionErr == nil && oldKnown && newKnown {
			sameVersion = oldVersion == newVersion
		}
		newRecord.Previous = old.Previous
		if !sameVersion {
			newRecord.Previous = versionRecordFrom(old)
		}
		commands := newRecord.Commands
		var conflictErr error
		if old.Migration != nil {
			conflictErr = checkMigratedPackageUpgrade(paths, name, old, commands, state)
		} else {
			conflictErr = checkPackageConflicts(paths, name, commands, state)
		}
		if conflictErr != nil {
			printError(name+" の更新を中止しました", conflictErr)
			failed = true
			retryNames = append(retryNames, name)
			_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			continue
		}
		rollback, err := applyPackageLinks(paths, name, &old, newRecord, false)
		if err != nil {
			printError(name+" の更新を中止しました", err)
			failed = true
			retryNames = append(retryNames, name)
			_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			continue
		}
		updated := cloneState(state)
		updated.Packages[name] = newRecord
		if err := saveState(paths, updated); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				printError("コマンド公開のロールバックにも失敗しました", rollbackErr)
			}
			printError("ユーザー状態を保存できませんでした", err)
			failed = true
			_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			continue
		}
		state = updated
		if old.Output == newRecord.Output {
			fmt.Printf("%s の実行ファイルに変更はありません。nixpkgs の参照先を更新しました (%s)\n", name, shortRevision(latest))
		} else {
			fmt.Printf("%s を更新しました (%s)\n", name, shortRevision(latest))
		}
		if sameVersion {
			if err := forgetRoot(paths, old.Root, old.Output); err != nil {
				reportRootCleanupFailure(paths, name, old, err)
				failed = true
			}
		} else if old.Previous != nil {
			obsolete := packageRecordFromVersion(old, *old.Previous)
			if err := forgetRoot(paths, obsolete.Root, obsolete.Output); err != nil {
				reportRootCleanupFailure(paths, name, obsolete, err)
				failed = true
			}
		}
	}
	reportRetry("upgrade", retryNames)
	for _, name := range known {
		printManagedPackagePathStatus(paths, state, name)
	}
	return exitCode(failed)
}

func versionRecordFrom(record packageRecord) *packageVersionRecord {
	return &packageVersionRecord{Revision: record.Revision, NixpkgsRef: record.NixpkgsRef, Root: record.Root, Output: record.Output,
		Commands: append([]string(nil), record.Commands...), Attribute: record.Attribute,
		VersionSpec: record.VersionSpec, ResolvedVersion: record.ResolvedVersion, MainProgram: record.MainProgram}
}

func packageRecordFromVersion(current packageRecord, version packageVersionRecord) packageRecord {
	current.Revision, current.NixpkgsRef, current.Root, current.Output = version.Revision, version.NixpkgsRef, version.Root, version.Output
	current.Commands = append([]string(nil), version.Commands...)
	current.Attribute, current.VersionSpec = version.Attribute, version.VersionSpec
	current.ResolvedVersion, current.MainProgram = version.ResolvedVersion, version.MainProgram
	return current
}

func samePackageVersion(a, b packageRecord) bool {
	if a.ResolvedVersion != "" && b.ResolvedVersion != "" {
		return a.ResolvedVersion == b.ResolvedVersion && a.Attribute == b.Attribute
	}
	return a.Output == b.Output
}

func rollbackPackage(name string) int {
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()
	current, exists := state.Packages[name]
	if !exists {
		fmt.Fprintf(os.Stderr, "未登録のパッケージです: %s\n", name)
		return 1
	}
	if current.Previous == nil {
		printError(name+" に復元できる以前の版がありません", errors.New("成功した異なる版への更新履歴がありません"))
		return 1
	}
	if err := verifyPackageRoot(paths, name, current); err != nil {
		printError(name+" の現在版GC rootを確認できません", err)
		return 1
	}
	previous := packageRecordFromVersion(current, *current.Previous)
	rootPath := packageRootForRecord(paths, previous)
	createdRoot := false
	if _, err := os.Lstat(rootPath); errors.Is(err, os.ErrNotExist) {
		if err := requireNix(); err != nil {
			printError("記録済みの以前の版を再構築するにはNixが必要です", err)
			return 1
		}
		rootName, rootErr := uniqueRootName(paths, name, previous.Revision)
		if rootErr != nil {
			printError(name+" の復元用GC rootを作成できません", rootErr)
			return 1
		}
		built, buildErr := buildPackageAtAttribute(paths, name, packageAttribute(name, previous), previous.Revision, rootName, previous.Output)
		if buildErr != nil {
			if cleanupErr := forgetRoot(paths, rootName, previous.Output); cleanupErr != nil {
				reportRootCleanupFailure(paths, name, packageRecord{Root: rootName, Output: previous.Output}, cleanupErr)
			}
			printError(name+" の以前の版を再構築できません", buildErr)
			return 1
		}
		createdRoot = true
		built.NixpkgsRef = previous.NixpkgsRef
		built.Attribute, built.VersionSpec = previous.Attribute, previous.VersionSpec
		built.ResolvedVersion, built.MainProgram = previous.ResolvedVersion, previous.MainProgram
		if previous.Alias != "" && !contains(built.Commands, previous.MainProgram) {
			_ = forgetRoot(paths, built.Root, built.Output)
			printError(name+" の以前の版を復元できません", errors.New("別名の主コマンドがビルド結果にありません"))
			return 1
		}
		if previous.Alias != "" {
			built.Commands = append([]string(nil), previous.Commands...)
		}
		previous = packageRecordFromVersion(previous, *versionRecordFrom(built))
		previous.Root = rootName
	} else if err != nil {
		printError(name+" の以前の版GC rootを確認できません", err)
		return 1
	} else if err := verifyPackageRoot(paths, name, previous); err != nil {
		printError(name+" の以前の版GC rootを確認できません", err)
		return 1
	}
	commands, err := packageCommands(packageRootForRecord(paths, previous))
	if err != nil {
		if createdRoot {
			_ = forgetRoot(paths, previous.Root, previous.Output)
		}
		printError(name+" の以前の版を確認できません", err)
		return 1
	}
	for _, command := range previous.Commands {
		actual := command
		if previous.Alias != "" && command == previous.Alias {
			actual = previous.MainProgram
		}
		if !contains(commands, actual) {
			if createdRoot {
				_ = forgetRoot(paths, previous.Root, previous.Output)
			}
			printError(name+" の以前の版を確認できません", fmt.Errorf("コマンドがビルド結果にありません: %s", actual))
			return 1
		}
	}
	previous.Previous = versionRecordFrom(current)
	rollback, err := applyPackageLinks(paths, name, &current, previous, false)
	if err != nil {
		printError(name+" の復元を中止しました", err)
		return 1
	}
	updated := cloneState(state)
	updated.Packages[name] = previous
	if err := saveState(paths, updated); err != nil {
		if rollbackErr := rollback(); rollbackErr != nil {
			printError("コマンド公開のロールバックにも失敗しました", rollbackErr)
		}
		printError("ユーザー状態を保存できませんでした", err)
		if current.Previous != nil && current.Previous.Root != previous.Root {
			_ = forgetRoot(paths, previous.Root, previous.Output)
		}
		return 1
	}
	fmt.Printf("%s を以前の版へ戻しました (%s)\n", name, shortRevision(previous.Revision))
	if err := diagnosePath(paths, previous.Commands); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return 0
}

func listPackages() int {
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
	names := sortedNames(state.Packages)
	if len(names) == 0 {
		fmt.Println("インストール済みのパッケージはありません")
		auditManagedApps()
		return 0
	}
	for _, name := range names {
		record := state.Packages[name]
		fmt.Printf("%s\t管理記録 revision: %s\t%s", name, record.Revision, strings.Join(record.Commands, ","))
		if record.VersionSpec != "" {
			fmt.Printf("\tパッケージ: %s\t指定条件: %s\t実バージョン: %s\t属性: %s", packageRecordPackageName(name, record), record.VersionSpec, record.ResolvedVersion, record.Attribute)
		}
		fmt.Println()
		printManagedPackagePathStatus(paths, state, name)
	}
	auditManagedApps()
	return 0
}

func printManagedPackagePathStatus(paths userPaths, state lockState, packageName string) {
	record, exists := state.Packages[packageName]
	if !exists {
		return
	}
	for _, command := range record.Commands {
		candidates := pathCandidates(command)
		selectedMatchesRecord := false
		if len(candidates) == 0 {
			fmt.Printf("\t%s\tPATH候補: ありません\n", command)
		} else {
			for i, candidate := range candidates {
				selection := "後続"
				if candidate.selected {
					selection = "選択"
				}
				stateLabel := "不明"
				switch candidate.state {
				case pathCandidateNonExecutable:
					stateLabel = "実行不可"
				case pathCandidateExecutable:
					stateLabel = "実行可能"
				}
				metadata := inspectPathCandidate(paths, state, candidate)
				version := metadata.Version
				if version == "" {
					version = ownerUnknown
				}
				packageName := metadata.Package
				if packageName == "" {
					packageName = ownerUnknown
				}
				fmt.Printf("\t%s\tPATH候補 #%d (%s, %s): %s / 導入元: %s / パッケージ: %s / 実バージョン: %s",
					command, i+1, selection, stateLabel, candidate.path, metadata.Owner, packageName, version)
				if candidate.state == pathCandidateExecutable {
					if candidate.sameAs >= 0 {
						fmt.Printf(" / 同一実体: #%d", candidate.sameAs+1)
					} else {
						fmt.Printf(" / 実体: %s", candidate.resolvedPath)
					}
				}
				fmt.Println()
				if candidate.selected {
					selectedMatchesRecord = candidate.state == pathCandidateExecutable && metadata.Owner == ownerNixMug && metadata.Package == packageName
				}
			}
		}
		if !selectedMatchesRecord {
			fmt.Printf("\t%s\t食い違い: 管理記録 %s (revision %s) とPATH上の選択候補を確認してください\n", command, packageName, record.Revision)
			fmt.Printf("\t%s\t次の確認: mug doctor %s\n", command, command)
			fmt.Printf("\t%s\tPATHの優先順: printf '%%s\\n' \"$PATH\"\n", command)
		}
	}
}

func doctorCommand(command string) int {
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

	fmt.Printf("%s の診断\n", command)
	recordedPackage, recorded := findCommandOwner(state, command)
	aliasStatus := "不明（対象コマンドの管理記録なし）"
	if recorded {
		record := state.Packages[recordedPackage]
		if record.VersionSpec != "" {
			fmt.Printf("NixMug管理記録: %s (パッケージ %s / 条件 %s / 実バージョン %s / 属性 %s / revision %s / 別名: %s)\n", recordedPackage, packageRecordPackageName(recordedPackage, record), record.VersionSpec, record.ResolvedVersion, record.Attribute, record.Revision, record.Alias)
		} else {
			fmt.Printf("NixMug管理記録: %s (revision %s / 別名: 不明)\n", recordedPackage, record.Revision)
		}
		aliasStatus = "不明（管理記録に別名情報なし）"
	} else {
		fmt.Println("NixMug管理記録: なし（対象コマンドの登録なし）")
	}

	candidates := pathCandidates(command)
	if len(candidates) == 0 {
		fmt.Println("PATH候補: ありません")
		fmt.Printf("次の確認: printf '%%s\\n' \"$PATH\"\n")
		if recorded {
			fmt.Printf("食い違い: 管理記録 %s に対応するPATH候補がありません\n", recordedPackage)
			fmt.Printf("次の確認: printf '%%s\\n' \"$PATH\" で優先順を確認し、必要ならシェルのPATH設定を見直してください\n")
		}
		return 0
	}

	selectedOwner := ownerUnknown
	selectedPackage := ""
	distinctExecutables := 0
	for i, candidate := range candidates {
		selected := "後続候補"
		if candidate.selected {
			selected = "選択候補"
		}
		fmt.Printf("PATH候補 #%d (%s): %s\n", i+1, selected, candidate.path)
		switch candidate.state {
		case pathCandidateUnknown:
			fmt.Println("  実行可否・実体: 不明")
		case pathCandidateNonExecutable:
			fmt.Printf("  実行可否: 実行不可 / 実体: %s\n", candidate.resolvedPath)
		case pathCandidateExecutable:
			if candidate.sameAs >= 0 {
				fmt.Printf("  実体: 同一実体 (#%d)\n", candidate.sameAs+1)
			} else {
				distinctExecutables++
				fmt.Printf("  実体: %s\n", candidate.resolvedPath)
			}
		}

		metadata := inspectPathCandidate(paths, state, candidate)
		version := metadata.Version
		if version == "" {
			version = ownerUnknown
		}
		packageName := metadata.Package
		if packageName == "" {
			packageName = ownerUnknown
		}
		fmt.Printf("  導入元: %s / パッケージ: %s / 別名: %s / 実バージョン: %s\n", metadata.Owner, packageName, aliasStatus, version)
		fmt.Printf("  根拠: %s\n", metadata.Evidence)
		fmt.Printf("  次の確認: %s\n", candidateCheckCommand(metadata, candidate))
		if candidate.selected {
			selectedOwner = metadata.Owner
			selectedPackage = metadata.Package
		}
	}

	if distinctExecutables > 1 {
		fmt.Println("競合: 異なる実行ファイルがPATH上に複数あります")
	}
	if recorded && (selectedOwner != ownerNixMug || selectedPackage != recordedPackage) {
		fmt.Printf("食い違い: 管理記録 %s とPATH上で選ばれる候補が一致しません\n", recordedPackage)
		fmt.Printf("次の確認: printf '%%s\\n' \"$PATH\" で優先順を確認し、必要ならシェルのPATH設定を見直してください\n")
	}
	return 0
}

func candidateCheckCommand(metadata candidateMetadata, candidate pathCandidate) string {
	switch metadata.Owner {
	case ownerNixMug:
		return "mug list"
	case ownerNixProfile:
		return "nix profile list"
	case ownerHomeManager:
		return "home-manager generations"
	case ownerHomebrew:
		if metadata.Package != "" {
			return "brew list --versions " + shellQuote(metadata.Package)
		}
	case ownerNPM:
		if metadata.Package != "" {
			return "npm ls -g --depth=0 " + shellQuote(metadata.Package)
		}
	}
	path := candidate.path
	if !filepath.IsAbs(path) && !strings.HasPrefix(path, "./") {
		path = filepath.Join(".", path)
	}
	return "ls -l " + shellQuote(path)
}

func removePackages(names []string) int {
	if len(names) == 0 {
		return usageError("remove にはパッケージ名が必要です")
	}
	valid, failed := uniqueValidNames(names)
	retryNames := make([]string, 0)
	if len(valid) == 0 {
		return 1
	}
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()
	for _, name := range valid {
		old, exists := state.Packages[name]
		if !exists {
			fmt.Fprintf(os.Stderr, "未登録のパッケージです: %s\n", name)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		if err := verifyPackageRoot(paths, name, old); err != nil {
			printError(name+" の GC root を確認できません", err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		if old.Migration != nil {
			_, err := ensureMigrationSourceRestored(*old.Migration, os.Geteuid())
			if err != nil {
				printError(name+" の npm 移行元を安全に復元できません", err)
				failed = true
				retryNames = append(retryNames, name)
				continue
			}
		}
		rollback, err := applyPackageLinks(paths, name, &old, packageRecord{}, true)
		if err != nil {
			printError(name+" のコマンドを解放できません", err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		updated := cloneState(state)
		delete(updated.Packages, name)
		if err := saveState(paths, updated); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				printError("コマンド公開のロールバックにも失敗しました", rollbackErr)
			}
			printError("ユーザー状態を保存できませんでした", err)
			failed = true
			retryNames = append(retryNames, name)
			continue
		}
		state = updated
		cleanupFailed := false
		if err := forgetRoot(paths, old.Root, old.Output); err != nil {
			reportRootCleanupFailure(paths, name, old, err)
			failed = true
			cleanupFailed = true
		}
		if old.Previous != nil {
			previous := packageRecordFromVersion(old, *old.Previous)
			if err := forgetRoot(paths, previous.Root, previous.Output); err != nil {
				reportRootCleanupFailure(paths, name, previous, err)
				failed = true
				cleanupFailed = true
			}
		}
		if !cleanupFailed {
			fmt.Printf("%s を削除しました\n", name)
		}
	}
	reportRetry("remove", retryNames)
	return exitCode(failed)
}

func syncPackages() int {
	fmt.Println("管理アプリ状態（読み取り専用。Nix CLIの同期ではアプリbundleを置き換えません）:")
	auditManagedApps()
	fmt.Println("Nix CLI package sync:")
	if err := requireNix(); err != nil {
		printError("Nix が必要です。Nix を導入してから再実行してください。変更は行っていません", err)
		return 1
	}
	paths, unlock, state, code := beginMutation()
	if code != 0 {
		return code
	}
	defer unlock()
	failed := false
	failedPackages := false
	for _, name := range sortedNames(state.Packages) {
		record := state.Packages[name]
		if err := verifyPackageRoot(paths, name, record); err != nil {
			printError(name+" の GC root を確認できません", err)
			failed = true
			failedPackages = true
			continue
		}
		if err := diagnosePath(paths, record.Commands); err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", err)
		}
		rootName, err := uniqueRootName(paths, name, record.Revision)
		if err != nil {
			printError(name+" の GC root 名を作成できません", err)
			failed = true
			failedPackages = true
			continue
		}
		newRecord, err := buildPackageAtAttribute(paths, name, packageAttribute(name, record), record.Revision, rootName, record.Output)
		if err != nil {
			printError(name+" のビルドに失敗しました", err)
			failed = true
			failedPackages = true
			continue
		}
		newRecord.NixpkgsRef = record.NixpkgsRef
		newRecord.Attribute = record.Attribute
		newRecord.VersionSpec = record.VersionSpec
		newRecord.ResolvedVersion = record.ResolvedVersion
		newRecord.MainProgram = record.MainProgram
		newRecord.Previous = record.Previous
		newRecord.PackageName = record.PackageName
		newRecord.Alias = record.Alias
		if record.Alias != "" {
			if !contains(newRecord.Commands, record.MainProgram) {
				printError(name+" の主コマンドを確認できません", errors.New("別名の公開を中止しました"))
				failed = true
				failedPackages = true
				_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
				continue
			}
			newRecord.Commands = append([]string(nil), record.Commands...)
		}
		newRecord.Migration = record.Migration
		rollback, err := applyPackageLinks(paths, name, &record, newRecord, false)
		if err != nil {
			printError(name+" のコマンドを復元できません", err)
			failed = true
			failedPackages = true
			_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			continue
		}
		updated := cloneState(state)
		updated.Packages[name] = newRecord
		if err := saveState(paths, updated); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				printError("コマンド公開のロールバックにも失敗しました", rollbackErr)
			}
			printError("ユーザー状態を保存できませんでした", err)
			failed = true
			failedPackages = true
			_ = forgetRoot(paths, newRecord.Root, newRecord.Output)
			continue
		}
		state = updated
		fmt.Printf("%s を再構築しました (%s)\n", name, shortRevision(record.Revision))
		if err := forgetRoot(paths, record.Root, record.Output); err != nil {
			reportRootCleanupFailure(paths, name, record, err)
			failed = true
		}
	}
	if len(state.Packages) == 0 {
		fmt.Println("再構築するパッケージはありません")
	}
	if failedPackages {
		reportRetry("sync", nil)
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
	record, exists := state.Packages[name]
	if !exists {
		fmt.Fprintf(os.Stderr, "未登録のパッケージです: %s\n", name)
		return 1
	}
	if err := runPackage(packageAttribute(name, record), record.Revision, args[1:]); err != nil {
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

func beginMutation() (userPaths, func(), lockState, int) {
	paths, err := pathsForUser()
	if err != nil {
		printError("ユーザー状態の場所を確認できません", err)
		return userPaths{}, nil, lockState{}, 1
	}
	unlock, err := lockUser(paths)
	if err != nil {
		printError("ユーザー状態をロックできませんでした", err)
		return userPaths{}, nil, lockState{}, 1
	}
	state, err := loadState(paths)
	if err != nil {
		unlock()
		printError("ユーザー状態を読み込めませんでした", err)
		return userPaths{}, nil, lockState{}, 1
	}
	return paths, unlock, state, 0
}

func requireNix() error {
	status := inspectNix()
	switch status.kind {
	case nixAvailable:
		return nil
	case nixMissing:
		return errors.New("Nix が見つかりません。初回導入は mug setup を実行してください")
	case nixPartial, nixUnknown:
		return fmt.Errorf("%s。mug setup からの再導入は行わず、公式復旧案内を確認してください: https://nix.dev/manual/nix/2.36/installation/uninstall.html", status.detail)
	default:
		return errors.New("Nix の状態が不明です")
	}
}

func setupNix() int {
	_, err := ensureNix()
	if err != nil {
		printError("Nix の準備を完了できませんでした", err)
		return 1
	}
	fmt.Println("既存の Nix を利用できます")
	return 0
}

func ensureNixForInstall() error {
	_, err := ensureNix()
	return err
}

func ensureNix() (string, error) {
	status := inspectNix()
	switch status.kind {
	case nixAvailable:
		return status.binary, nil
	case nixPartial, nixUnknown:
		return "", fmt.Errorf("Nix の状態を安全に判定できません。再導入しないでください。%s\n復旧案内: https://nix.dev/manual/nix/2.36/installation/uninstall.html", status.detail)
	case nixMissing:
		if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
			return "", errors.New("Nix が見つかりません。この導入経路は Apple Silicon Mac 専用です")
		}
		if err := installNixAfterConsent(os.Stdin, os.Stdout); err != nil {
			return "", err
		}
		binary, err := locateNixBinary()
		if err != nil {
			return "", errors.New("installer は終了しましたが Nix CLI を確認できません。再実行せず、公式の復旧案内を確認してください")
		}
		if err := clearNixInstallCheckpoint(); err != nil {
			return "", fmt.Errorf("Nix は確認できましたが導入記録を整理できません: %w", err)
		}
		return binary, nil
	default:
		return "", errors.New("Nix の状態が不明です")
	}
}

func confirmNixInstall(input io.Reader, output io.Writer) error {
	fmt.Fprintln(output, "Nix の未導入を確認しました。公式のマルチユーザー導入では次の変更が発生します:")
	fmt.Fprintln(output, "  • /nix に APFS ボリュームと Nix store を作成します")
	fmt.Fprintln(output, "  • /etc/synthetic.conf と /etc/fstab に mount 設定を追加します")
	fmt.Fprintln(output, "  • Nix build users/group と launchd daemon を設定します")
	fmt.Fprintln(output, "  • 管理者認証が必要です。NixMug は sudo を代行しません")
	fmt.Fprintln(output, "詳細: https://nix.dev/manual/nix/2.36/installation/installing-binary")
	fmt.Fprint(output, "続行するには yes と入力してください: ")
	line, err := bufio.NewReader(input).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "yes" {
		return errors.New("同意が確認できないため変更していません")
	}
	return nil
}

func optionalRecord(record packageRecord, exists bool) *packageRecord {
	if !exists {
		return nil
	}
	return &record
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

func checkPackageConflicts(paths userPaths, packageName string, commands []string, state lockState) error {
	for _, command := range commands {
		if command == "mug" || command == "nixmug" {
			return fmt.Errorf("%s は NixMug のコマンド名として予約されています", command)
		}
		for owner, record := range state.Packages {
			if owner == packageName {
				continue
			}
			if contains(record.Commands, command) {
				return fmt.Errorf("%s は既にパッケージ %s が管理しています", command, owner)
			}
		}
		if _, owned := findCommandOwner(state, command); owned {
			continue
		}
		if _, err := os.Lstat(filepath.Join(paths.BinDir, command)); err == nil {
			return fmt.Errorf("%s は既存のファイルまたはリンクです: %s。所有元を確認してから対処してください", command, filepath.Join(paths.BinDir, command))
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s の公開先を確認できません: %w", command, err)
		}
		if conflict := pathConflict(paths, command); conflict != "" {
			return fmt.Errorf("%s は PATH 上の既存コマンドと競合します: %s。競合元を確認してから対処してください", command, conflict)
		}
	}
	return nil
}

func checkMigratedPackageUpgrade(paths userPaths, packageName string, old packageRecord, commands []string, state lockState) error {
	if old.Migration == nil || len(old.Commands) != 1 || len(commands) != 1 || commands[0] != old.Commands[0] || filepath.Base(old.Migration.Path) != commands[0] {
		return errors.New("移行済みCLIのコマンド構成が変わったため更新しません")
	}
	command := commands[0]
	if command == "mug" || command == "nixmug" {
		return fmt.Errorf("%s は予約されたコマンド名です", command)
	}
	if owner, exists := findCommandOwner(state, command); exists && owner != packageName {
		return fmt.Errorf("%s はパッケージ %s が管理しています", command, owner)
	}
	publicPath := filepath.Join(paths.BinDir, command)
	current, err := os.Readlink(publicPath)
	if err != nil || current != commandTarget(paths, packageName, old, command) {
		return fmt.Errorf("NixMug の公開リンクの所有を確認できません: %s", publicPath)
	}
	return nil
}

func printMigrationHints(paths userPaths, state lockState, nixAttribute string, commands []string) {
	for _, command := range commands {
		seen := map[string]bool{}
		for _, candidate := range pathCandidates(command) {
			normalized, err := normalizeCandidatePath(candidate)
			if err != nil {
				continue
			}
			metadata := inspectPathCandidate(paths, state, normalized)
			if metadata.Owner != ownerNPM {
				continue
			}
			binPath := normalized.path
			if seen[binPath] {
				continue
			}
			seen[binPath] = true
			fmt.Fprintf(os.Stderr, "npm CLI の移行プレビュー: mug migrate %s --from %s --to %s\n", shellQuote(command), shellQuote(binPath), shellQuote(nixAttribute))
		}
	}
}

func findCommandOwner(state lockState, command string) (string, bool) {
	for owner, record := range state.Packages {
		if contains(record.Commands, command) {
			return owner, true
		}
	}
	return "", false
}

func diagnosePath(paths userPaths, commands []string) error {
	var messages []string
	for _, command := range commands {
		inPath, other := pathStatus(paths, command)
		if other != "" {
			messages = append(messages, fmt.Sprintf("%s: PATH 上で別のコマンドが先に選ばれます (%s)。PATH の順序を確認してください", command, other))
		} else if !inPath {
			messages = append(messages, fmt.Sprintf("%s: %s が PATH にありません。新しいシェルで使うには PATH に追加してください", command, paths.BinDir))
		}
	}
	if len(messages) == 0 {
		return nil
	}
	return errors.New(strings.Join(messages, "\n"))
}

func pathConflict(paths userPaths, command string) string {
	return firstPathCandidate(paths, command)
}

func pathStatus(paths userPaths, command string) (bool, string) {
	pathDirs := filepath.SplitList(os.Getenv("PATH"))
	binIndex := -1
	for i, dir := range pathDirs {
		if filepath.Clean(dir) == paths.BinDir {
			binIndex = i
			break
		}
	}
	if binIndex < 0 {
		return false, firstPathCandidate(paths, command)
	}
	for _, dir := range pathDirs[:binIndex] {
		if candidate := executableAt(dir, command); candidate != "" {
			return true, candidate
		}
	}
	return true, ""
}

func firstPathCandidate(paths userPaths, command string) string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.Clean(dir) == paths.BinDir {
			continue
		}
		if candidate := executableAt(dir, command); candidate != "" {
			return candidate
		}
	}
	return ""
}

func executableAt(dir, command string) string {
	if dir == "" {
		dir = "."
	}
	path := filepath.Join(dir, command)
	info, err := os.Stat(path)
	if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
		return path
	}
	return ""
}

type pathCandidateState uint8

const (
	pathCandidateUnknown pathCandidateState = iota
	pathCandidateNonExecutable
	pathCandidateExecutable
)

type pathCandidate struct {
	path         string
	resolvedPath string
	state        pathCandidateState
	sameAs       int
	selected     bool
	fileInfo     os.FileInfo
}

func pathCandidates(command string) []pathCandidate {
	candidates := make([]pathCandidate, 0)
	selected := false
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		path := filepath.Join(dir, command)
		_, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		candidate := pathCandidate{path: path, state: pathCandidateUnknown, sameAs: -1}
		if err != nil {
			candidates = append(candidates, candidate)
			continue
		}

		absolutePath, err := filepath.Abs(path)
		if err != nil {
			candidates = append(candidates, candidate)
			continue
		}
		resolvedPath, err := filepath.EvalSymlinks(absolutePath)
		if err != nil {
			candidates = append(candidates, candidate)
			continue
		}
		resolvedInfo, err := os.Stat(resolvedPath)
		if err != nil {
			candidates = append(candidates, candidate)
			continue
		}
		candidate.resolvedPath = resolvedPath
		candidate.fileInfo = resolvedInfo
		if !resolvedInfo.Mode().IsRegular() || resolvedInfo.Mode().Perm()&0o111 == 0 {
			candidate.state = pathCandidateNonExecutable
			candidates = append(candidates, candidate)
			continue
		}

		candidate.state = pathCandidateExecutable
		if !selected {
			candidate.selected = true
			selected = true
		}
		for previous := range candidates {
			if candidates[previous].fileInfo != nil && os.SameFile(candidates[previous].fileInfo, resolvedInfo) {
				candidate.sameAs = previous
				break
			}
		}
		candidates = append(candidates, candidate)
	}
	return candidates
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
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

func reportRetry(command string, names []string) {
	if command == "sync" {
		fmt.Fprintln(os.Stderr, "再試行: nixmug sync")
		return
	}
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "再試行: nixmug %s %s\n", command, strings.Join(names, " "))
}

func reportRootCleanupFailure(paths userPaths, name string, record packageRecord, err error) {
	root := packageRootForRecord(paths, record)
	printError("GC root が残っています: "+root, err)
	fmt.Fprintf(os.Stderr, "Nix の参照を確認: nix-store --query --roots %s\n", shellQuote(record.Output))
	fmt.Fprintf(os.Stderr, "参照とリンク先を確認した後、この管理リンクだけを削除してください: rm %s\n", shellQuote(root))
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
