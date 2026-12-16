package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const maxTrustedInfoPlistJSONBytes = 2 << 20

// trustedUpdaterSettings are read only from an already recorded, reverified
// Nix input. They describe the updater path; they do not establish trust in a
// newer app or feed artifact.
type trustedUpdaterSettings struct {
	Kind              string
	FeedURL           string
	SparklePublicKey  string
	RequireSignedFeed bool
}

// trustedUpdaterSettingsFromPinnedApp is read-only. Its caller must hold the
// app-operation lock and must already have established that rec is the managed
// app being adopted; this function independently validates its record, GC root,
// fixed DMG bytes, mounted app signature, and bundle digest before reading the
// updater configuration. It never reads settings from the mutable installed app.
func trustedUpdaterSettingsFromPinnedApp(rec appRecord) (trustedUpdaterSettings, error) {
	var empty trustedUpdaterSettings
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		return empty, err
	}
	if err := validateAppRecord(rec, roots, dest); err != nil {
		return empty, fmt.Errorf("既存アプリ記録が信頼できません: %w", err)
	}
	if err := verifyTrustedAppRoots(os.Getenv("HOME"), dir, roots); err != nil {
		return empty, err
	}
	root := filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)
	rootInfo, err := os.Lstat(root)
	if err != nil || rootInfo.Mode()&os.ModeSymlink == 0 {
		return empty, errors.New("既存Nix GC rootが通常のsymlinkではありません")
	}
	rootTarget, err := os.Readlink(root)
	if err != nil || rootTarget != rec.StorePath {
		return empty, errors.New("既存Nix GC rootが記録済み固定DMGを指していません")
	}
	if _, err := appStorePathStat(rec.StorePath); err != nil {
		return empty, errors.New("記録済みNix store DMGがありません")
	}
	d := appDistributionFromRecord(rec)
	if err := appRestoreDMGVerifier(rec.StorePath, d); err != nil {
		return empty, fmt.Errorf("記録済み固定DMGを再検証できません: %w", err)
	}
	var settings trustedUpdaterSettings
	hash, digest, err := inspectCandidateAppDMGWith(rec.StorePath, rec, func(appPath, cdhash, bundleDigest string) error {
		if rec.BundleCDHash != "" && !strings.EqualFold(cdhash, rec.BundleCDHash) {
			return errors.New("固定DMG内のbundle CDHashが記録と一致しません")
		}
		if rec.BundleDigest != "" && bundleDigest != rec.BundleDigest {
			return errors.New("固定DMG内のbundle内容が記録と一致しません")
		}
		var inspectErr error
		settings, inspectErr = trustedUpdaterSettingsFromVerifiedBundle(appPath)
		return inspectErr
	})
	if err != nil {
		return empty, err
	}
	if rec.BundleCDHash != "" && !strings.EqualFold(hash, rec.BundleCDHash) || rec.BundleDigest != "" && digest != rec.BundleDigest {
		return empty, errors.New("記録済みbundle identityが固定DMGと一致しません")
	}
	return settings, nil
}

func verifyTrustedAppRoots(home, dir, roots string) error {
	if !filepath.IsAbs(home) || !withinDirectory(home, dir) || !withinDirectory(home, roots) {
		return errors.New("app記録とrootのpathがHOME外です")
	}
	for _, target := range []string{dir, roots} {
		rel, err := filepath.Rel(home, target)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return errors.New("app記録とrootのpathが不正です")
		}
		current := home
		if err := verifyManagedDirectory(current, false); err != nil {
			return errors.New("HOMEの所有またはpathが安全ではありません")
		}
		parts := strings.Split(rel, string(filepath.Separator))
		for i, part := range parts {
			current = filepath.Join(current, part)
			private := i == len(parts)-1
			if err := verifyManagedDirectory(current, private); err != nil {
				return errors.New("app記録またはNix rootのdirectory chainが安全ではありません")
			}
		}
	}
	return nil
}

func trustedUpdaterSettingsFromVerifiedBundle(appPath string) (trustedUpdaterSettings, error) {
	var empty trustedUpdaterSettings
	if err := rejectEscapingSymlinks(appPath); err != nil {
		return empty, errors.New("信頼済みbundleのsymlinkを安全に確認できません")
	}
	infoPath := filepath.Join("Contents", "Info.plist")
	if _, _, err := readRegularBundleFile(appPath, infoPath, 1<<20, true); err != nil {
		return empty, fmt.Errorf("署名済みInfo.plistを安全に読み取れません: %w", err)
	}
	jsonText, err := runAppTool("plutil", "-convert", "json", "-o", "-", filepath.Join(appPath, infoPath))
	if err != nil || len(jsonText) == 0 || len(jsonText) > maxTrustedInfoPlistJSONBytes || rejectDuplicateJSONKeys([]byte(jsonText)) != nil {
		return empty, errors.New("署名済みInfo.plistのJSONが不正または過大です")
	}
	var info map[string]any
	if err := json.Unmarshal([]byte(jsonText), &info); err != nil || info == nil {
		return empty, errors.New("署名済みInfo.plistを解析できません")
	}
	_, hasFeed := info["SUFeedURL"]
	_, hasKey := info["SUPublicEDKey"]
	_, hasSignedPolicy := info["SURequireSignedFeed"]
	hasAnySparkle := hasFeed || hasKey || hasSignedPolicy
	electronPath := filepath.Join("Contents", "Resources", "app-update.yml")
	electronBytes, electronPresent, err := readRegularBundleFile(appPath, electronPath, maxElectronUpdateConfigBytes, false)
	if err != nil {
		return empty, fmt.Errorf("署名済みElectron updater設定を安全に読み取れません: %w", err)
	}
	if hasAnySparkle && electronPresent {
		return empty, errors.New("SparkleとElectronの更新経路が両方あるため拒否しました")
	}
	if hasAnySparkle {
		feedURL, feedOK := info["SUFeedURL"].(string)
		publicKey, keyOK := info["SUPublicEDKey"].(string)
		requireSignedFeed := false
		policyOK := true
		if hasSignedPolicy {
			requireSignedFeed, policyOK = info["SURequireSignedFeed"].(bool)
		}
		key, keyErr := base64.StdEncoding.DecodeString(publicKey)
		u, urlErr := url.Parse(feedURL)
		if !hasFeed || !hasKey || !feedOK || !keyOK || !policyOK || keyErr != nil || len(key) != 32 || urlErr != nil || u == nil || filepath.Ext(u.Path) != ".xml" || appSourceURLValidator(feedURL) != nil {
			return empty, errors.New("Sparkleの取得元・Ed25519公開鍵・署名ポリシーが完全に検証できません")
		}
		return trustedUpdaterSettings{Kind: "sparkle", FeedURL: feedURL, SparklePublicKey: publicKey, RequireSignedFeed: requireSignedFeed}, nil
	}
	if electronPresent {
		target, err := electronFeedTargetFromAppUpdateConfig(electronBytes)
		if err != nil || appSourceURLValidator(target.FeedURL) != nil {
			return empty, errors.New("Electronのgeneric HTTPS取得元を検証できません")
		}
		return trustedUpdaterSettings{Kind: "electron", FeedURL: target.FeedURL}, nil
	}
	return empty, errors.New("対応するSparkleまたはElectron更新設定がありません")
}

// readRegularBundleFile refuses symlinked path components and only reads a
// bounded regular file under the already verified mounted app bundle.
func readRegularBundleFile(appPath, relative string, max int64, required bool) ([]byte, bool, error) {
	clean := filepath.Clean(relative)
	if filepath.IsAbs(relative) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return nil, false, errors.New("bundle相対pathが不正です")
	}
	parts := strings.Split(clean, string(filepath.Separator))
	current := appPath
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) && !required {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, false, errors.New("設定pathのsymlinkは許可されません")
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				return nil, false, errors.New("設定pathの親が通常のdirectoryではありません")
			}
			continue
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > max {
			return nil, false, errors.New("設定ファイルが通常fileでないかサイズ制限外です")
		}
		f, err := os.Open(current)
		if err != nil {
			return nil, false, err
		}
		opened, statErr := f.Stat()
		if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) || opened.Size() != info.Size() {
			_ = f.Close()
			return nil, false, errors.New("設定fileが読み取り中に差し替わりました")
		}
		data, readErr := io.ReadAll(io.LimitReader(f, max+1))
		closeErr := f.Close()
		if readErr != nil || closeErr != nil || int64(len(data)) != info.Size() || int64(len(data)) > max {
			return nil, false, errors.New("設定fileの完全な読み取りに失敗しました")
		}
		return data, true, nil
	}
	return nil, false, errors.New("設定file pathが不正です")
}
