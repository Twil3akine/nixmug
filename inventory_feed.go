package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var errNoUpdateFeed = errors.New("対応する安定版更新feedを確認できません")

const maxInventoryFeedBytes = 2 << 20

type inventoryAppIdentity struct {
	diskIdentity
	teamID string
	archs  []string
}

// checkAppFeed reads a public, supported update feed. It never downloads an
// update artifact, launches the app, or changes app state.
func checkAppFeed(ctx context.Context, path, bundleID string, rec *appRecord) (version, build, via string, err error) {
	if appOS != "darwin" || appArch != "arm64" {
		return "", "", "", fmt.Errorf("%w: macOS arm64のみ対応です", errNoUpdateFeed)
	}
	if ctx == nil || bundleID == "" || path == "" {
		return "", "", "", fmt.Errorf("%w: app identityが不足しています", errNoUpdateFeed)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	identity, err := inspectInventoryApp(path, bundleID, rec)
	if err != nil {
		return "", "", "", err
	}
	if rec != nil && (rec.BundleID != bundleID || filepath.Clean(rec.InstalledPath) != filepath.Clean(path)) {
		return "", "", "", errors.New("管理記録と対象のアプリが一致しません")
	}
	var settings trustedUpdaterSettings
	switch {
	case (bundleID == "jp.kiok.nani" || bundleID == "jp.kiok.paco") && (rec == nil || "jp.kiok."+rec.Name == bundleID):
		name := strings.TrimPrefix(bundleID, "jp.kiok.")
		catalog, e := loadAppCatalog()
		if e != nil || catalog[name].SignatureTeamID != identity.teamID {
			return "", "", "", errors.New("公式の署名元と一致しません")
		}
		settings, err = updaterSettingsForOfficialName(name)
		via = "official:" + name
	case rec != nil:
		settings, err = appTrustedUpdaterSettingsReader(*rec)
	default:
		settings, err = trustedUpdaterSettingsFromVerifiedBundle(path)
	}
	if err != nil {
		return "", "", "", errNoUpdateFeed
	}
	if via == "" {
		via = settings.Kind
	}
	feed, err := fetchInventoryFeed(ctx, settings.FeedURL)
	if err != nil {
		return "", "", "", err
	}
	switch settings.Kind {
	case "sparkle":
		candidate, err := inventorySparkleCandidate(settings, feed)
		return candidate.version, candidate.build, via, err
	case "electron":
		version, err := inventoryElectronCandidate(settings.FeedURL, feed)
		return version, "", via, err
	}
	return "", "", "", errNoUpdateFeed
}

func updaterSettingsForOfficialName(name string) (trustedUpdaterSettings, error) {
	feed, err := officialFeedURL(name)
	if err != nil {
		return trustedUpdaterSettings{}, errNoUpdateFeed
	}
	if name == "paco" {
		catalog, err := loadAppCatalog()
		if err != nil {
			return trustedUpdaterSettings{}, errNoUpdateFeed
		}
		if d := catalog[name]; d.SparklePublicKey != "" {
			return trustedUpdaterSettings{Kind: "sparkle", FeedURL: feed, SparklePublicKey: d.SparklePublicKey, RequireSignedFeed: true}, nil
		}
		return trustedUpdaterSettings{}, errNoUpdateFeed
	}
	return trustedUpdaterSettings{Kind: "electron", FeedURL: feed}, nil
}

func inspectInventoryApp(path, bundleID string, rec *appRecord) (inventoryAppIdentity, error) {
	var out inventoryAppIdentity
	if err := rejectEscapingSymlinks(path); err != nil {
		return out, errors.New("app bundleを安全に確認できません")
	}
	root, err := os.Lstat(path)
	if err != nil || !root.IsDir() || root.Mode()&os.ModeSymlink != 0 {
		return out, errors.New("app bundleが通常のdirectoryではありません")
	}
	_, _, err = readRegularBundleFile(path, filepath.Join("Contents", "Info.plist"), 1<<20, true)
	if err != nil {
		return out, errors.New("Info.plistを安全に読み取れません")
	}
	jsonText, err := runAppTool("plutil", "-convert", "json", "-o", "-", filepath.Join(path, "Contents", "Info.plist"))
	if err != nil || len(jsonText) == 0 || len(jsonText) > maxTrustedInfoPlistJSONBytes || rejectDuplicateJSONKeys([]byte(jsonText)) != nil {
		return out, errors.New("Info.plistが不正または重複項目を含みます")
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(jsonText), &p); err != nil || p["CFBundlePackageType"] != "APPL" {
		return out, errors.New("Info.plistが単一app bundleではありません")
	}
	str := func(key string) string { value, _ := p[key].(string); return value }
	out.diskIdentity = diskIdentity{ID: str("CFBundleIdentifier"), Version: str("CFBundleShortVersionString"), Build: str("CFBundleVersion"), MinimumOS: str("LSMinimumSystemVersion")}
	if out.ID != bundleID || out.Version == "" || out.Build == "" || out.MinimumOS == "" {
		return out, errors.New("app bundle identityが不足または不一致です")
	}
	executable := str("CFBundleExecutable")
	if executable == "" || filepath.Base(executable) != executable {
		return out, errors.New("CFBundleExecutableが不正です")
	}
	archText, err := runAppTool("lipo", "-archs", filepath.Join(path, "Contents", "MacOS", executable))
	if err != nil {
		return out, errors.New("app bundleのarchitectureを確認できません")
	}
	out.archs = strings.Fields(archText)
	if len(out.archs) == 0 || hasDuplicates(out.archs) || !contains(out.archs, "arm64") {
		return out, errors.New("app bundleに一意なarm64 architectureがありません")
	}
	identityText, err := runAppTool("codesign", "-dv", "--verbose=4", path)
	if err != nil {
		return out, errors.New("app bundleの署名情報を読み取れません")
	}
	fields, err := parseCodeSignatureFields(identityText)
	if err != nil || fields["Identifier"] != bundleID || fields["Signature"] == "adhoc" || !developerIDTeamPattern.MatchString(fields["TeamIdentifier"]) {
		return out, errors.New("Developer ID署名identityが確認できません")
	}
	out.teamID = fields["TeamIdentifier"]
	verifyRec := appRecord{BundleID: out.ID, BundleVersion: out.Version, BundleBuild: out.Build, MinimumOS: out.MinimumOS, TeamID: out.teamID, Architectures: out.archs}
	if rec != nil {
		if rec.TeamID == "" || rec.AdHoc || rec.TeamID != out.teamID {
			return out, errors.New("管理記録のDeveloper IDと現物が一致しません")
		}
		verifyRec.TeamID = rec.TeamID
	}
	if err := verifyAppBundle(path, verifyRec); err != nil {
		return out, errors.New("app bundleのDeveloper ID署名を検証できません")
	}
	return out, nil
}

func fetchInventoryFeed(ctx context.Context, feedURL string) ([]byte, error) {
	if appSourceURLValidator(feedURL) != nil {
		return nil, fmt.Errorf("%w: feed URLが公開HTTPSではありません", errNoUpdateFeed)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: feed requestを作成できません", errNoUpdateFeed)
	}
	resp, err := appSourceClientFactory().Do(req)
	if err != nil {
		return nil, errors.New("更新feedを取得できません")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("更新feedがHTTP %dを返しました", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxInventoryFeedBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxInventoryFeedBytes {
		return nil, errors.New("更新feedを制限内で読み取れません")
	}
	return data, nil
}

type inventoryCandidate struct{ version, build string }

func inventorySparkleCandidate(settings trustedUpdaterSettings, raw []byte) (inventoryCandidate, error) {
	var out inventoryCandidate
	feedURL, err := url.Parse(settings.FeedURL)
	key, keyErr := base64.StdEncoding.DecodeString(settings.SparklePublicKey)
	if err != nil || keyErr != nil || len(key) != 32 || validateAppSourceURL(settings.FeedURL) != nil {
		return out, errNoUpdateFeed
	}
	if previewFeed.MatchString(feedURL.Path) {
		return out, errNoUpdateFeed
	}
	content, _, err := extractAndVerifySparkleFeed(raw, key, settings.RequireSignedFeed)
	if err != nil || bytes.Contains(bytes.ToUpper(content), []byte("<!DOCTYPE")) {
		return out, errors.New("Sparkle feed署名またはXMLを検証できません")
	}
	rss, err := parseSparkleRSS(content)
	if err != nil {
		return out, err
	}
	// Not all vendors sort an appcast, and a beta channel may precede
	// the stable one. Never infer availability from a delta or a preview.
	for _, item := range rss.Channel.Items {
		if (item.Channel != "" && item.Channel != "stable") ||
			(item.Hardware != "" && !containsSparkleArch(item.Hardware, "arm64")) ||
			!stableNumericVersion(item.ShortVersion) || !stableNumericVersion(item.Version) {
			continue
		}
		var full int
		for _, a := range item.Enclosures {
			if a.DeltaFrom != "" {
				continue
			}
			if strings.HasSuffix(a.URL, ".dmg") || strings.HasSuffix(a.URL, ".zip") {
				full++
			}
		}
		if full != 1 {
			continue
		}
		if out.version != "" {
			cmp, ok := compareInventoryVersions(item.ShortVersion, out.version)
			if !ok || cmp < 0 {
				continue
			}
			if cmp == 0 {
				buildCmp, ok := compareInventoryVersions(item.Version, out.build)
				if !ok || buildCmp < 0 {
					continue
				}
				if buildCmp == 0 {
					return inventoryCandidate{}, errNoUpdateFeed
				}
			}
		}
		out = inventoryCandidate{version: item.ShortVersion, build: item.Version}
	}
	if out.version == "" {
		return out, errNoUpdateFeed
	}
	for _, item := range rss.Channel.Items {
		if item.ShortVersion != out.version || item.Version != out.build || item.Channel != "" && item.Channel != "stable" ||
			item.Hardware != "" && !containsSparkleArch(item.Hardware, "arm64") {
			continue
		}
		for _, a := range item.Enclosures {
			if a.DeltaFrom != "" {
				continue
			}
			if strings.HasSuffix(a.URL, ".dmg") {
				_, err = sparkleCandidateFromAppcast(sparkleFeedConfig{FeedURL: settings.FeedURL, PublicKey: settings.SparklePublicKey, RequireSignedFeed: settings.RequireSignedFeed}, item.ShortVersion, item.Version, "arm64", raw)
				if err != nil {
					return inventoryCandidate{}, errors.New("Sparkle の DMG 情報を確認できません")
				}
				return out, nil
			}
			// ZIP is an informational release hint only. We do not fetch it
			// or allow the DMG installer or adopt to consume it.
			if strings.HasSuffix(a.URL, ".zip") {
				sig, err := base64.StdEncoding.DecodeString(a.Signature)
				if err != nil || len(sig) != 64 || a.Size <= 0 || validateAppSourceURL(a.URL) != nil {
					return inventoryCandidate{}, errNoUpdateFeed
				}
				return out, nil
			}
		}
	}
	return inventoryCandidate{}, errNoUpdateFeed
}

func inventoryElectronCandidate(feedURL string, raw []byte) (string, error) {
	version, err := electronManifestVersion(raw)
	if err != nil {
		return "", err
	}
	if _, err := electronDMGCandidateFromLatestMacYML(feedURL, version, "unknown", "arm64", raw); err != nil {
		return "", fmt.Errorf("%w: Electron候補を検証できません", errNoUpdateFeed)
	}
	return version, nil
}

func electronManifestVersion(raw []byte) (string, error) {
	if len(raw) == 0 || len(raw) > maxElectronUpdateFeedBytes {
		return "", errNoUpdateFeed
	}
	var version string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "version: ") {
			if version != "" {
				return "", errNoUpdateFeed
			}
			version = strings.TrimPrefix(line, "version: ")
		}
	}
	if !stableNumericVersion(version) {
		return "", errNoUpdateFeed
	}
	return version, nil
}

func stableNumericVersion(v string) bool {
	if len(v) > 128 {
		return false
	}
	for _, part := range strings.Split(v, ".") {
		if !isNumericIdentifier(part) {
			return false
		}
	}
	return true
}

var previewFeed = regexp.MustCompile(`(?i)(alpha|beta|canary|nightly|preview|(^|[^a-z])rc([^a-z]|$))`)
