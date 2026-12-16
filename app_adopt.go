package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var appOfficialFeedFetcher = fetchOfficialAppFeed
var appOfficialDMGFetcher = downloadOfficialAppDMG
var appCandidateInspector = inspectCandidateAppDMG
var appBundleInspector = inspectAppBundleForAdoption
var appPinDistribution = fetchAndPinApp
var appStateWriter = writeAppState
var appStorePathStat = os.Stat
var appTrustedUpdaterSettingsReader = trustedUpdaterSettingsFromPinnedApp

const maxOfficialAppDMGBytes = int64(1 << 30)

func officialFeedURL(name string) (string, error) {
	switch name {
	case "nani":
		return "https://nani-desktop.kiok.jp/artifacts/latest-mac.yml", nil
	case "paco":
		return "https://paco-assets.kiok.jp/appcast.xml", nil
	default:
		return "", errors.New("このアプリのself-update採用は未対応です")
	}
}

func fetchOfficialAppFeed(feedURL string) ([]byte, error) {
	if err := appSourceURLValidator(feedURL); err != nil {
		return nil, errors.New("公開HTTPS feed以外は取得しません")
	}
	req, err := http.NewRequest(http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := appSourceClientFactory().Do(req)
	if err != nil {
		return nil, errors.New("公式feedを取得できません")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("公式feedがHTTP %sを返しました", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxOfficialFeedBytes+1))
	if err != nil || len(data) > maxOfficialFeedBytes {
		return nil, errors.New("公式feedを安全に読み取れません")
	}
	return data, nil
}

func downloadOfficialAppDMG(candidate appFeedCandidate, path string) error {
	if appSourceURLValidator(candidate.URL) != nil || candidate.Size <= 0 || candidate.Size > maxOfficialAppDMGBytes || (candidate.SHA512 == "" && candidate.SparkleEd25519 == "") {
		return errors.New("更新feedのDMG候補に公開HTTPS URLとサイズおよび完全性情報が必要です")
	}
	req, err := http.NewRequest(http.MethodGet, candidate.URL, nil)
	if err != nil {
		return err
	}
	resp, err := appSourceClientFactory().Do(req)
	if err != nil {
		return errors.New("公式DMG候補を取得できません")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("公式DMGがHTTP %sを返しました", resp.Status)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h256, h512 := sha256.New(), sha512.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h256, h512), io.LimitReader(resp.Body, candidate.Size+1))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n != candidate.Size {
		return errors.New("公式DMG候補のサイズがfeedと一致しません")
	}
	if candidate.SHA512 != "" {
		want, err := decodeFeedSHA512(candidate.SHA512)
		if err != nil || hex.EncodeToString(h512.Sum(nil)) != want {
			return errors.New("公式DMG候補のSHA-512がfeedと一致しません")
		}
	}
	if candidate.SHA512 == "" && candidate.SparkleEd25519 == "" {
		return errors.New("更新DMGの署名またはSHA-512がありません")
	}
	if candidate.SparkleEd25519 != "" {
		key, keyErr := base64.StdEncoding.DecodeString(candidate.SparklePublicKey)
		signature, signatureErr := base64.StdEncoding.DecodeString(candidate.SparkleEd25519)
		message, messageErr := os.ReadFile(path)
		if keyErr != nil || len(key) != ed25519.PublicKeySize || signatureErr != nil || len(signature) != ed25519.SignatureSize || messageErr != nil || !ed25519.Verify(ed25519.PublicKey(key), message, signature) {
			return errors.New("公式DMG候補のSparkle署名が一致しません")
		}
	}
	return nil
}

func decodeFeedSHA512(encoded string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) != sha512.Size {
		return "", errors.New("SHA-512形式が不正です")
	}
	return hex.EncodeToString(data), nil
}

func candidateURLAllowed(raw string) bool {
	return appSourceURLValidator(raw) == nil
}

func inspectCandidateAppDMG(dmgPath string, rec appRecord) (string, string, error) {
	return inspectCandidateAppDMGWith(dmgPath, rec, nil)
}

func inspectCandidateAppDMGWith(dmgPath string, rec appRecord, visit func(string, string, string) error) (string, string, error) {
	mount, err := os.MkdirTemp("", "nixmug-adopt-mount-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(mount)
	if _, err := runAppTool("hdiutil", "attach", "-readonly", "-nobrowse", "-noautoopen", "-mountpoint", mount, dmgPath); err != nil {
		return "", "", err
	}
	mounted := true
	defer func() {
		if mounted {
			_, _ = runAppTool("hdiutil", "detach", mount)
		}
	}()
	entries, err := os.ReadDir(mount)
	if err != nil {
		return "", "", err
	}
	var appPath string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".app") {
			if appPath != "" {
				return "", "", errors.New("DMGに複数の.appがあります")
			}
			appPath = filepath.Join(mount, entry.Name())
		}
	}
	if appPath == "" || filepath.Base(appPath) != rec.BundleName {
		return "", "", errors.New("DMG内の.app名が期待値と一致しません")
	}
	if err := rejectEscapingSymlinks(appPath); err != nil {
		return "", "", err
	}
	cdhash, digest, err := inspectAppBundleForAdoption(appPath, rec)
	if err != nil {
		return "", "", err
	}
	if visit != nil {
		if err := visit(appPath, cdhash, digest); err != nil {
			return "", "", err
		}
	}
	if _, err := runAppTool("hdiutil", "detach", mount); err != nil {
		return "", "", err
	}
	mounted = false
	return cdhash, digest, nil
}

func inspectAppBundleForAdoption(path string, rec appRecord) (string, string, error) {
	if err := verifyAppBundle(path, rec); err != nil {
		return "", "", err
	}
	cdhash, err := bundleCDHash(path)
	if err != nil {
		return "", "", err
	}
	digest, err := appBundleDigest(path)
	if err != nil {
		return "", "", err
	}
	return cdhash, digest, nil
}

func appBundleDigest(root string) (string, error) {
	rootInfo, err := os.Lstat(root)
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("bundleは通常のディレクトリではありません")
	}
	if err := rejectEscapingSymlinks(root); err != nil {
		return "", err
	}
	h := sha256.New()
	var paths []string
	err = filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel != "." {
			paths = append(paths, rel)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(paths)
	for _, rel := range paths {
		path := filepath.Join(root, rel)
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		mode := info.Mode()
		fmt.Fprintf(h, "%s\x00%#o\x00", filepath.ToSlash(rel), mode.Perm())
		switch {
		case mode.IsDir():
			io.WriteString(h, "dir\x00")
		case mode&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(h, "symlink\x00%s\x00", target)
		case mode.IsRegular():
			fmt.Fprintf(h, "file\x00%d\x00", info.Size())
			f, err := os.Open(path)
			if err != nil {
				return "", err
			}
			_, copyErr := io.Copy(h, f)
			closeErr := f.Close()
			if copyErr != nil {
				return "", copyErr
			}
			if closeErr != nil {
				return "", closeErr
			}
		default:
			return "", fmt.Errorf("未対応のbundle内ファイル種別です: %s", rel)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func adoptApp(name string) int {
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "app管理はApple Silicon macOSでのみ利用できます")
		return 1
	}
	catalog, err := loadAppCatalog()
	if err != nil {
		printError("アプリ定義を確認できません", err)
		return 1
	}
	base, ok := catalog[name]
	legacyFeed := ok && (name == "nani" || name == "paco")
	if legacyFeed {
		if err := base.validate(); err != nil {
			printError("組み込み配布定義が不正です", err)
			return 1
		}
	}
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
		printError("未完了のアプリ復元があるため採用を止めました", err)
		return 1
	}
	statePath := filepath.Join(dir, "apps.json")
	state, err := readAppState(statePath)
	if err != nil {
		printError("アプリ記録を確認できません", err)
		return 1
	}
	old, ok := state.Apps[name]
	if !ok {
		fmt.Fprintf(os.Stderr, "%s: 既存の管理記録がありません\n", name)
		return 1
	}
	if !legacyFeed {
		base = appDistributionFromRecord(old)
	}
	if err := validateAppRecord(old, roots, dest); err != nil {
		printError("既存記録を検証できません", err)
		return 1
	}
	oldRoot := filepath.Join(roots, old.Name+"-"+old.DMGSHA256)
	rootTarget, err := os.Readlink(oldRoot)
	if err != nil || rootTarget != old.StorePath {
		fmt.Fprintln(os.Stderr, "現在の復元rootが記録と一致しません。採用前の状態を保ちます")
		return 1
	}
	if _, err := appStorePathStat(old.StorePath); err != nil {
		fmt.Fprintln(os.Stderr, "現在の復元DMGがNix storeにありません。採用を中止します")
		return 1
	}
	if legacyFeed && (old.BundleID != base.BundleID || old.BundleName != base.BundleName) {
		fmt.Fprintln(os.Stderr, "既存記録と組み込み配布定義の識別子が一致しません")
		return 1
	}
	if _, err := os.Lstat(old.InstalledPath); err != nil {
		printError("管理対象ディスク版を確認できません", err)
		return 1
	}
	running, err := appRunningCode(old.BundleID)
	if err != nil {
		printError("起動中コードを確認できません", err)
		return 1
	}
	if running.Found && (filepath.Clean(running.BundlePath) != filepath.Clean(old.InstalledPath) || running.Identifier != old.BundleID) {
		fmt.Fprintln(os.Stderr, "起動中アプリが管理対象ディスク版と同一と確認できないため採用しません")
		return 1
	}
	diskIdentity, err := diskBundleIdentity(old.InstalledPath)
	if err != nil {
		printError("ディスク版のidentityを確認できません", err)
		return 1
	}
	if diskIdentity.ID != old.BundleID || diskIdentity.Version == "" || diskIdentity.Build == "" {
		fmt.Fprintln(os.Stderr, "ディスク版のidentityを確認できません")
		return 1
	}
	dynamic := base
	dynamic.Version, dynamic.BundleVersion, dynamic.BundleBuild, dynamic.MinimumOS = diskIdentity.Version, diskIdentity.Version, diskIdentity.Build, diskIdentity.MinimumOS
	diskRecord := old
	diskRecord.Version, diskRecord.BundleVersion, diskRecord.BundleBuild, diskRecord.MinimumOS = diskIdentity.Version, diskIdentity.Version, diskIdentity.Build, diskIdentity.MinimumOS
	diskRecord.BundleCDHash, diskRecord.BundleDigest = "", ""
	diskHash, diskDigest, err := appBundleInspector(old.InstalledPath, diskRecord)
	if err != nil {
		printError("ディスク版bundleを検証できません", err)
		return 1
	}
	if diskIdentity.Version == old.BundleVersion && diskIdentity.Build == old.BundleBuild {
		oldCDHash, oldDigest, err := appCandidateInspector(old.StorePath, old)
		if err == nil && old.BundleCDHash != "" && strings.EqualFold(diskHash, old.BundleCDHash) && strings.EqualFold(oldCDHash, old.BundleCDHash) && diskDigest == oldDigest && (old.BundleDigest == "" || old.BundleDigest == diskDigest) {
			fmt.Printf("%s: ディスク版はすでに復元記録と一致します。変更しません\n", name)
			return 0
		}
		fmt.Fprintln(os.Stderr, "同じversion/buildで内容が異なるため採用しません")
		return 1
	}
	feedURL := ""
	var settings trustedUpdaterSettings
	if legacyFeed {
		feedURL, err = officialFeedURL(name)
	} else {
		settings, err = appTrustedUpdaterSettingsReader(old)
		feedURL = settings.FeedURL
	}
	if err != nil || feedURL == "" {
		printError("信頼済みアプリの更新feedを確認できません", err)
		return 1
	}
	feed, err := appOfficialFeedFetcher(feedURL)
	if err != nil {
		printError("公式feedを取得できません", err)
		return 1
	}
	var candidate appFeedCandidate
	if legacyFeed {
		candidate, err = appFeedCandidateFromOfficialFeed(dynamic, diskIdentity.Version, diskIdentity.Build, "arm64", feed)
	} else if settings.Kind == "sparkle" {
		var parsed sparkleCandidate
		parsed, err = sparkleCandidateFromAppcast(sparkleFeedConfig{FeedURL: settings.FeedURL, PublicKey: settings.SparklePublicKey, RequireSignedFeed: settings.RequireSignedFeed}, diskIdentity.Version, diskIdentity.Build, "arm64", feed)
		candidate = parsed.Artifact
		if err == nil && candidate.SparkleEd25519 == "" {
			err = errors.New("Sparkle DMG Ed25519署名がありません")
		}
	} else if settings.Kind == "electron" {
		var parsed electronCandidate
		parsed, err = electronDMGCandidateFromLatestMacYML(settings.FeedURL, diskIdentity.Version, diskIdentity.Build, "arm64", feed)
		candidate = parsed.Artifact
	} else {
		err = errors.New("未対応の更新方式です")
	}
	if err != nil {
		printError("信頼済みfeedにディスク版の検証可能なDMGがありません", err)
		return 1
	}
	tmp, err := os.CreateTemp("", "nixmug-adopt-*.dmg")
	if err != nil {
		printError("一時DMGを準備できません", err)
		return 1
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(tmpPath)
	defer os.Remove(tmpPath)
	if err := appOfficialDMGFetcher(candidate, tmpPath); err != nil {
		printError("公式DMGを取得・照合できません", err)
		return 1
	}
	info, err := os.Stat(tmpPath)
	if err != nil || info.Size() != candidate.Size {
		fmt.Fprintln(os.Stderr, "取得DMGのsizeを確認できません")
		return 1
	}
	hash, sha512hex, err := hashFileSHA256SHA512(tmpPath)
	if err != nil {
		printError("取得DMGのhashを計算できません", err)
		return 1
	}
	if !legacyFeed {
		dynamic = appDistributionFromRecord(old)
		dynamic.SourceKind = settings.Kind + "-update"
		dynamic.Version, dynamic.BundleVersion, dynamic.BundleBuild, dynamic.MinimumOS = diskIdentity.Version, diskIdentity.Version, diskIdentity.Build, diskIdentity.MinimumOS
	}
	dynamic.DMGURL, dynamic.DMGSize, dynamic.DMGSHA256 = candidate.URL, candidate.Size, hash
	dynamic.DMGSHA512 = sha512hex
	dynamic.SparklePublicKey, dynamic.SparkleEd25519 = candidate.SparklePublicKey, candidate.SparkleEd25519
	if err := verifyDMGIdentity(tmpPath, dynamic); err != nil {
		printError("候補DMGの署名・hashを確認できません", err)
		return 1
	}
	newRec := appRecord{Name: name, BundleName: old.BundleName, SourceURL: candidate.URL, Version: diskIdentity.Version, BundleVersion: diskIdentity.Version, BundleBuild: diskIdentity.Build, BundleID: old.BundleID, TeamID: old.TeamID, SignatureSubject: old.SignatureSubject, AdHoc: old.AdHoc, MinimumOS: diskIdentity.MinimumOS, Architectures: append([]string(nil), old.Architectures...), DMGSHA256: hash, DMGSHA512: sha512hex, SparklePublicKey: candidate.SparklePublicKey, SparkleEd25519: candidate.SparkleEd25519, DMGSize: candidate.Size, InstalledPath: old.InstalledPath, SourceKind: dynamic.SourceKind}
	if !legacyFeed && settings.Kind == "sparkle" {
		requireSigned := settings.RequireSignedFeed
		newRec.SparkleRequireSignedFeed = &requireSigned
	}
	if legacyFeed {
		newRec.SourceKind, newRec.SparklePublicKey = old.SourceKind, base.SparklePublicKey
		if newRec.SourceKind == "direct-local" {
			newRec.SourceKind = "direct-https"
		}
		newRec.SparkleRequireSignedFeed = old.SparkleRequireSignedFeed
	}
	newRec.extraFields = old.extraFields
	newRec.BundleCDHash = diskHash
	candidateCDHash, candidateDigest, err := appCandidateInspector(tmpPath, newRec)
	if err != nil {
		printError("DMG内bundleを検証できません", err)
		return 1
	}
	if !strings.EqualFold(diskHash, candidateCDHash) || diskDigest != candidateDigest {
		fmt.Fprintln(os.Stderr, "DMG内bundleとディスク版の完全な内容が一致しません")
		return 1
	}
	newRec.BundleDigest = candidateDigest
	currentHash, currentDigest, err := appBundleInspector(old.InstalledPath, newRec)
	if err != nil || !strings.EqualFold(currentHash, diskHash) || currentDigest != diskDigest {
		fmt.Fprintln(os.Stderr, "検証中にディスク版が変化しました。管理記録と復元rootは維持しました")
		return 1
	}
	if err := cacheVerifiedCandidate(dir, tmpPath, hash); err != nil {
		printError("検証済みDMGをNix固定用に準備できません", err)
		return 1
	}
	pinned, err := appPinDistribution(dir, roots, dynamic)
	if err != nil {
		printError("公式DMGを固定できません", err)
		return 1
	}
	if !pinnedMatchesDistribution(pinned, dynamic) {
		removeOwnedAppRoot(roots, pinned)
		fmt.Fprintln(os.Stderr, "Nix固定結果が検証済み配布情報と一致しないため、以前の記録を維持しました")
		return 1
	}
	postPinHash, postPinDigest, postPinErr := appBundleInspector(old.InstalledPath, newRec)
	if postPinErr != nil || !strings.EqualFold(postPinHash, diskHash) || postPinDigest != diskDigest {
		removeOwnedAppRoot(roots, pinned)
		fmt.Fprintln(os.Stderr, "Nix固定中にディスク版が変化しました。以前の記録と復元rootを維持しました")
		return 1
	}
	pinned.InstalledPath, pinned.Placement, pinned.BundleCDHash = old.InstalledPath, old.Placement, diskHash
	pinned.BundleDigest = candidateDigest
	pinned.SignatureSubject = old.SignatureSubject
	pinned.SparkleRequireSignedFeed = newRec.SparkleRequireSignedFeed
	pinned.extraFields = old.extraFields
	previous := old
	previous.Previous = nil
	pinned.Previous = &previous
	state.Apps[name] = pinned
	if err := appStateWriter(statePath, state); err != nil {
		removeOwnedAppRoot(roots, pinned)
		state.Apps[name] = old
		printError("採用版の記録を保存できませんでした。以前の記録と復元rootを維持しました", err)
		return 1
	}
	if old.Previous != nil {
		removeOwnedAppRoot(roots, *old.Previous)
	}
	if running.Found {
		fmt.Printf("%s %s を復元対象に採用しました。起動中プロセス (PID %d) は現在のコードを継続し、次回起動以降はディスク版が対象です\n", name, diskIdentity.Version, running.PID)
	} else {
		fmt.Printf("%s %s を検証・復元対象に採用しました\n", name, diskIdentity.Version)
	}
	return 0
}

func pinnedMatchesDistribution(rec appRecord, d appDistribution) bool {
	return rec.Name == d.Name && rec.BundleName == d.BundleName && rec.SourceURL == d.DMGURL && rec.Version == d.Version && rec.BundleVersion == d.BundleVersion && rec.BundleID == d.BundleID && rec.BundleBuild == d.BundleBuild && rec.TeamID == d.SignatureTeamID && rec.AdHoc == d.AdHocSignature && rec.MinimumOS == d.MinimumOS && strings.Join(rec.Architectures, "\x00") == strings.Join(d.Architectures, "\x00") && rec.DMGSHA256 == d.DMGSHA256 && rec.DMGSHA512 == d.DMGSHA512 && rec.SparklePublicKey == d.SparklePublicKey && rec.SparkleEd25519 == d.SparkleEd25519 && rec.DMGSize == d.DMGSize && filepath.IsAbs(rec.StorePath) && strings.HasPrefix(filepath.Clean(rec.StorePath), "/nix/store/")
}

type diskIdentity struct{ ID, Version, Build, MinimumOS string }

func diskBundleIdentity(path string) (diskIdentity, error) {
	if err := rejectEscapingSymlinks(path); err != nil {
		return diskIdentity{}, err
	}
	data, err := runAppTool("plutil", "-convert", "json", "-o", "-", filepath.Join(path, "Contents", "Info.plist"))
	if err != nil {
		return diskIdentity{}, err
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(data), &p); err != nil {
		return diskIdentity{}, err
	}
	str := func(key string) string { value, _ := p[key].(string); return value }
	out := diskIdentity{ID: str("CFBundleIdentifier"), Version: str("CFBundleShortVersionString"), Build: str("CFBundleVersion"), MinimumOS: str("LSMinimumSystemVersion")}
	if out.ID == "" || out.Version == "" || out.Build == "" || out.MinimumOS == "" {
		return diskIdentity{}, errors.New("bundle identityが不足しています")
	}
	return out, nil
}

func hashFileSHA256SHA512(path string) (string, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	h, h512 := sha256.New(), sha512.New()
	if _, err := io.Copy(io.MultiWriter(h, h512), f); err != nil {
		return "", "", err
	}
	return hex.EncodeToString(h.Sum(nil)), hex.EncodeToString(h512.Sum(nil)), nil
}

func cacheVerifiedCandidate(dir, source, sha string) error {
	downloads := filepath.Join(dir, "downloads")
	if err := ensureDirectoryChain(os.Getenv("HOME"), downloads, 0700); err != nil {
		return err
	}
	if err := verifyManagedDirectory(downloads, true); err != nil {
		return err
	}
	target := filepath.Join(downloads, sha+".dmg")
	if _, err := os.Lstat(target); err == nil {
		info, statErr := os.Lstat(target)
		if statErr != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("既存DMG cacheが通常ファイルではありません")
		}
		actual, _, hashErr := hashFileSHA256SHA512(target)
		if hashErr != nil || actual != sha {
			return errors.New("既存DMG cacheが同じSHA-256ではありません")
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(downloads, ".adopt-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		f.Close()
		return err
	}
	_, copyErr := io.Copy(f, in)
	in.Close()
	if copyErr != nil {
		f.Close()
		return copyErr
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	actual, _, err := hashFileSHA256SHA512(tmp)
	if err != nil || actual != sha {
		return errors.New("stage後のDMG SHA-256が変化しました")
	}
	if err := os.Link(tmp, target); err != nil {
		return err
	}
	return nil
}
