package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

var appImportConfirmer = confirmAppImport
var appImportSourcePreparer = prepareImportSource
var appImportPinnedStore = pinVerifiedAppDMG
var appImportStateWriter = writeAppState

func confirmAppImport(path string, rec appRecord) bool {
	fmt.Printf("既存.app: %s\nbundle ID: %s\n版/build: %s / %s\n署名Team: %s\nDMG取得元: %s\nDMG SHA-256: %s\n復元用DMGをNix storeで管理します。既存.appと設定は変更しません。\n", path, rec.BundleID, rec.BundleVersion, rec.BundleBuild, rec.TeamID, rec.SourceURL, rec.DMGSHA256)
	if source := appSourceSummary(rec); source != "" {
		fmt.Printf("配布識別: %s\n", source)
	}
	fmt.Print("このDMGを復元用に管理する場合は yes と入力してください: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return err == nil && strings.TrimSpace(line) == "yes"
}

type preparedImportSource struct {
	record  appRecord
	dmg     string
	cleanup func()
}

func resolveImportSource(path string) (string, error) {
	base := filepath.Base(path)
	catalog, err := loadAppCatalog()
	if err != nil {
		return "", err
	}
	var builtins []string
	for name, d := range catalog {
		if d.BundleName == base {
			builtins = append(builtins, "catalog:"+name)
		}
	}
	if len(builtins) == 1 {
		return builtins[0], nil
	}
	if len(builtins) > 1 {
		return "", errors.New("同じ.app名の組込み配布定義が複数あります。--from catalog:NAMEを指定してください")
	}
	index, err := appCaskIndexFetcher()
	if err != nil {
		return "", errors.New("一意な公式配布候補を特定できません。--from cask:TOKENまたはDMG path/URLを指定してください")
	}
	macOS, err := appCaskSystemVersion()
	if err != nil {
		return "", err
	}
	var tokens []string
	for token, raw := range index {
		candidate, parseErr := appCaskParser(raw, token, macOS)
		if parseErr == nil && candidate.BundleName == base {
			tokens = append(tokens, token)
		}
	}
	sort.Strings(tokens)
	if len(tokens) == 1 {
		return "cask:" + tokens[0], nil
	}
	if len(tokens) > 1 {
		return "", errors.New("同じ.app名の署名済みCask候補が複数あります。--from cask:TOKENを指定してください")
	}
	return "", errors.New("一意な公式配布元を特定できません。--from cask:TOKEN、catalog:NAME、またはDMG path/URLを指定してください")
}

func prepareImportSource(spec string) (preparedImportSource, error) {
	if strings.HasPrefix(spec, "catalog:") {
		name := strings.TrimPrefix(spec, "catalog:")
		catalog, err := loadAppCatalog()
		if err != nil {
			return preparedImportSource{}, err
		}
		d, ok := catalog[name]
		if !ok {
			return preparedImportSource{}, errors.New("組込み公式カタログに配布定義がありません")
		}
		if err := d.validate(); err != nil {
			return preparedImportSource{}, err
		}
		f, err := os.CreateTemp("", "nixmug-import-*.dmg")
		if err != nil {
			return preparedImportSource{}, err
		}
		path := f.Name()
		_ = f.Close()
		_ = os.Remove(path)
		cleanup := func() { _ = os.Remove(path) }
		if err := downloadAppDMG(path, d); err != nil {
			cleanup()
			return preparedImportSource{}, err
		}
		actual, _, err := hashFileSHA256SHA512(path)
		info, statErr := os.Stat(path)
		if err != nil || statErr != nil {
			cleanup()
			return preparedImportSource{}, errors.New("公式DMGの実サイズまたはhashを確認できません")
		}
		candidate, err := appDirectInspector(path, caskCandidate{URL: d.DMGURL, Version: d.Version, SHA256: d.DMGSHA256, BundleName: d.BundleName, BundleVersion: d.BundleBuild, BundleShortVersion: d.BundleVersion}, actual, info.Size())
		if err != nil {
			cleanup()
			return preparedImportSource{}, err
		}
		candidate.Name, candidate.Version, candidate.SourceKind = d.Name, d.Version, "catalog"
		if err := importCandidateMatches(candidate, d.BundleName, d.BundleID, d.BundleVersion, d.BundleBuild, d.SignatureTeamID); err != nil {
			cleanup()
			return preparedImportSource{}, err
		}
		return preparedImportSource{record: candidate, dmg: path, cleanup: cleanup}, nil
	}
	if strings.HasPrefix(spec, "cask:") {
		token := strings.TrimPrefix(spec, "cask:")
		index, err := appCaskIndexFetcher()
		if err != nil {
			return preparedImportSource{}, err
		}
		raw, ok := index[token]
		if !ok {
			return preparedImportSource{}, errors.New("署名済みCask catalogにtokenがありません")
		}
		macOS, err := appCaskSystemVersion()
		if err != nil {
			return preparedImportSource{}, err
		}
		candidate, err := appCaskParser(raw, token, macOS)
		if err != nil {
			return preparedImportSource{}, err
		}
		path, size, err := appCaskDownloader(candidate)
		if err != nil {
			return preparedImportSource{}, err
		}
		cleanup := func() { _ = os.Remove(path) }
		hash, _, err := hashFileSHA256SHA512(path)
		if err != nil {
			cleanup()
			return preparedImportSource{}, err
		}
		rec, err := appCaskInspector(path, candidate, hash, size)
		if err != nil {
			cleanup()
			return preparedImportSource{}, err
		}
		rec.SourceKind, rec.SourceCatalog, rec.SourceToken = "homebrew-cask", "homebrew/cask", token
		sum := sha256.Sum256(raw)
		rec.SourceMetadataSHA256 = hex.EncodeToString(sum[:])
		return preparedImportSource{record: rec, dmg: path, cleanup: cleanup}, nil
	}
	rec, path, cleanup, err := prepareDirectAppSource(spec)
	if err != nil {
		return preparedImportSource{}, err
	}
	return preparedImportSource{record: rec, dmg: path, cleanup: cleanup}, nil
}

func importCandidateMatches(rec appRecord, bundleName, bundleID, version, build, teamID string) error {
	if rec.BundleName != bundleName || rec.BundleID != bundleID || rec.BundleVersion != version || rec.BundleBuild != build || rec.TeamID != teamID || rec.BundleCDHash == "" || rec.BundleDigest == "" {
		return errors.New("配布.appと既存.appのbundle名・ID・版/build・Team・署名hash・内容が一致しません")
	}
	return nil
}

func inspectExternalApp(path string, expected appRecord) error {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("既存.appはsymlinkでない通常ディレクトリである必要があります")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Clean(resolved) != filepath.Clean(path) {
		return errors.New("既存.appの実体pathが一意でないため拒否します")
	}
	cdhash, digest, err := appBundleInspector(path, expected)
	if err != nil {
		return err
	}
	if !strings.EqualFold(cdhash, expected.BundleCDHash) || digest != expected.BundleDigest {
		return errors.New("既存.appの署名済CDHashまたは全体digestが配布DMGと一致しません")
	}
	return nil
}

func cleanupImportRoot(roots string, rec appRecord) error {
	path := filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)
	target, err := os.Readlink(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if target != rec.StorePath {
		return errors.New("Nix rootが記録と一致しないため削除しません")
	}
	return os.Remove(path)
}

func ensureImportAppStopped(bundleID string) error {
	running, err := appRunningCode(bundleID)
	if err != nil {
		return errors.New("既存.appの起動状態を確認できません")
	}
	if running.Found {
		return fmt.Errorf("既存.appが起動中です (PID %d)", running.PID)
	}
	return nil
}

func importApp(path, source string) int {
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "app importはApple Silicon macOSでのみ利用できます")
		return 1
	}
	path = filepath.Clean(path)
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		printError("アプリ領域を確認できません", err)
		return 1
	}
	unlock, err := lockApps(dir)
	if err != nil {
		printError("アプリ操作を開始できません", err)
		return 1
	}
	defer unlock()
	if err := refusePendingAppRestore(dir); err != nil {
		printError("未完了の復元があるためimportを止めました", err)
		return 1
	}
	statePath := filepath.Join(dir, "apps.json")
	state, err := readAppState(statePath)
	if err != nil {
		printError("管理記録を確認できません", err)
		return 1
	}
	if source == "" {
		source, err = resolveImportSource(path)
		if err != nil {
			printError("配布元を特定できません", err)
			return 1
		}
	}
	prepared, err := appImportSourcePreparer(source)
	if err != nil {
		printError("配布DMGを検証できません", err)
		return 1
	}
	defer prepared.cleanup()
	rec := prepared.record
	if filepath.Base(path) != rec.BundleName {
		fmt.Fprintln(os.Stderr, "指定.app名が検証済み配布.appと一致しません")
		return 1
	}
	if err := inspectExternalApp(path, rec); err != nil {
		printError("既存.appを配布DMGと照合できません", err)
		return 1
	}
	for key, old := range state.Apps {
		if key == rec.Name || old.BundleID == rec.BundleID || old.BundleName == rec.BundleName || filepath.Clean(old.InstalledPath) == path {
			fmt.Fprintf(os.Stderr, "%s: 管理記録 %s と衝突するため登録しません\n", rec.Name, key)
			return 1
		}
	}
	if pathWithin(dest, path) {
		fmt.Fprintln(os.Stderr, "NixMug配置領域内の.appはimport対象ではありません")
		return 1
	}
	if err := ensureImportAppStopped(rec.BundleID); err != nil {
		printError("同じbundle IDのアプリが起動中または状態不明のためimportを中止します", err)
		return 1
	}
	rec.InstalledPath, rec.Placement = path, "external"
	if !appImportConfirmer(path, rec) {
		fmt.Fprintln(os.Stderr, "確認されなかったため記録とNix rootは変更していません")
		return 1
	}
	confirmedState, err := readAppState(statePath)
	if err != nil || !reflect.DeepEqual(confirmedState, state) {
		fmt.Fprintln(os.Stderr, "確認中にアプリ管理記録が変化したためimportを中止しました")
		return 1
	}
	if err := inspectExternalApp(path, rec); err != nil {
		printError("確認中に既存.appが変化したため中止しました", err)
		return 1
	}
	if err := ensureImportAppStopped(rec.BundleID); err != nil {
		printError("確認中に起動状態が変化したためimportを中止しました", err)
		return 1
	}
	d := appDistributionFromRecord(rec)
	pinned, err := appImportPinnedStore(dir, roots, d, prepared.dmg)
	if err != nil {
		printError("検証済みDMGをNixに固定できません", err)
		return 1
	}
	if !pinnedMatchesDistribution(pinned, d) {
		cleanupErr := errors.New("pinnerの返却記録と配布定義が一致しません")
		if pinned.Name == rec.Name && pinned.DMGSHA256 == rec.DMGSHA256 {
			cleanupErr = cleanupImportRoot(roots, pinned)
		}
		fmt.Fprintf(os.Stderr, "Nix固定結果が配布定義と一致しないため記録しませんでした (root cleanup: %v)\n", cleanupErr)
		return 1
	}
	pinned.InstalledPath, pinned.Placement = path, "external"
	pinned.SignatureSubject, pinned.BundleCDHash, pinned.BundleDigest = rec.SignatureSubject, rec.BundleCDHash, rec.BundleDigest
	pinned.SourceKind, pinned.SourceCatalog, pinned.SourceToken, pinned.SourceMetadataSHA256 = rec.SourceKind, rec.SourceCatalog, rec.SourceToken, rec.SourceMetadataSHA256
	if err := validateAppRecord(pinned, roots, dest); err != nil {
		cleanupErr := cleanupImportRoot(roots, pinned)
		fmt.Fprintf(os.Stderr, "Nix管理記録が不正なため保存しませんでした (記録: %v; root cleanup: %v)\n", err, cleanupErr)
		return 1
	}
	pinnedHash, pinnedDigest, err := appCandidateInspector(pinned.StorePath, pinned)
	if err != nil || !strings.EqualFold(pinnedHash, rec.BundleCDHash) || pinnedDigest != rec.BundleDigest {
		cleanupErr := cleanupImportRoot(roots, pinned)
		fmt.Fprintf(os.Stderr, "Nix store内DMGの署名済み.appが確認対象と一致しません。記録しませんでした (root cleanup: %v)\n", cleanupErr)
		return 1
	}
	if err := inspectExternalApp(path, pinned); err != nil {
		cleanupErr := cleanupImportRoot(roots, pinned)
		fmt.Fprintf(os.Stderr, "Nix固定後に既存.appが変化しました。記録しませんでした (既存.app確認: %v; root cleanup: %v)\n", err, cleanupErr)
		return 1
	}
	if err := ensureImportAppStopped(rec.BundleID); err != nil {
		cleanupErr := cleanupImportRoot(roots, pinned)
		fmt.Fprintf(os.Stderr, "確認中に起動状態が変化しました。記録しませんでした (状態: %v; root cleanup: %v)\n", err, cleanupErr)
		return 1
	}
	state.Apps[pinned.Name] = pinned
	if err := appImportStateWriter(statePath, state); err != nil {
		cleanupErr := cleanupImportRoot(roots, pinned)
		fmt.Fprintf(os.Stderr, "import記録を保存できません (記録: %v; root cleanup: %v)\n", err, cleanupErr)
		return 1
	}
	fmt.Printf("%s %s (%s build %s) を既存pathで確認し、復元用DMGだけをNix管理に登録しました: %s\n", pinned.Name, pinned.Version, pinned.BundleVersion, pinned.BundleBuild, path)
	return 0
}
