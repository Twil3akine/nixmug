package macapp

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
	"slices"
	"strings"
	"time"

	"nixmug/internal/cask"
	"nixmug/internal/versions"
)

// ErrNoUpdateFeed indicates that no supported stable feed could be identified.
var ErrNoUpdateFeed = errors.New("no supported stable update feed found")

const maxInventoryFeedBytes = 2 << 20

type inventoryAppIdentity struct {
	diskIdentity
	teamID string
	archs  []string
}

// CheckFeed reads a public, supported update feed. It never downloads an
// update artifact, launches the app, or changes app state.
func CheckFeed(ctx context.Context, path, bundleID string, rec *Record) (version, build, via string, err error) {
	if appOS != "darwin" || appArch != "arm64" {
		return "", "", "", fmt.Errorf("%w: only macOS arm64 is supported", ErrNoUpdateFeed)
	}
	if ctx == nil || bundleID == "" || path == "" {
		return "", "", "", fmt.Errorf("%w: app identity is incomplete", ErrNoUpdateFeed)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	identity, err := inspectInventoryApp(path, bundleID, rec)
	if err != nil {
		return "", "", "", err
	}
	if rec != nil && (rec.BundleID != bundleID || filepath.Clean(rec.InstalledPath) != filepath.Clean(path)) {
		return "", "", "", errors.New("management record does not match the app")
	}
	var settings trustedUpdaterSettings
	switch {
	case (bundleID == "jp.kiok.nani" || bundleID == "jp.kiok.paco") && (rec == nil || "jp.kiok."+rec.Name == bundleID):
		name := strings.TrimPrefix(bundleID, "jp.kiok.")
		catalog, e := LoadCatalog()
		if e != nil || catalog[name].SignatureTeamID != identity.teamID {
			return "", "", "", errors.New("signing team does not match the official app")
		}
		settings, err = updaterSettingsForOfficialName(name)
		via = "official:" + name
	case rec != nil:
		settings, err = appTrustedUpdaterSettingsReader(*rec)
	default:
		settings, err = trustedUpdaterSettingsFromVerifiedBundle(path)
	}
	if err != nil {
		return "", "", "", ErrNoUpdateFeed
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
	return "", "", "", ErrNoUpdateFeed
}

func updaterSettingsForOfficialName(name string) (trustedUpdaterSettings, error) {
	feed, err := officialFeedURL(name)
	if err != nil {
		return trustedUpdaterSettings{}, ErrNoUpdateFeed
	}
	if name == "paco" {
		catalog, err := LoadCatalog()
		if err != nil {
			return trustedUpdaterSettings{}, ErrNoUpdateFeed
		}
		if d := catalog[name]; d.SparklePublicKey != "" {
			return trustedUpdaterSettings{Kind: "sparkle", FeedURL: feed, SparklePublicKey: d.SparklePublicKey, RequireSignedFeed: true}, nil
		}
		return trustedUpdaterSettings{}, ErrNoUpdateFeed
	}
	return trustedUpdaterSettings{Kind: "electron", FeedURL: feed}, nil
}

func inspectInventoryApp(path, bundleID string, rec *Record) (inventoryAppIdentity, error) {
	var out inventoryAppIdentity
	if err := rejectEscapingSymlinks(path); err != nil {
		return out, errors.New("cannot safely inspect app bundle")
	}
	root, err := os.Lstat(path)
	if err != nil || !root.IsDir() || root.Mode()&os.ModeSymlink != 0 {
		return out, errors.New("app bundle is not a regular directory")
	}
	_, _, err = ReadRegularBundleFile(path, filepath.Join("Contents", "Info.plist"), 1<<20, true)
	if err != nil {
		return out, errors.New("cannot safely read Info.plist")
	}
	jsonText, err := runAppTool("plutil", "-convert", "json", "-o", "-", filepath.Join(path, "Contents", "Info.plist"))
	if err != nil || len(jsonText) == 0 || len(jsonText) > maxTrustedInfoPlistJSONBytes || cask.RejectDuplicateJSONKeys([]byte(jsonText)) != nil {
		return out, errors.New("Info.plist is invalid or contains duplicate keys")
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(jsonText), &p); err != nil || p["CFBundlePackageType"] != "APPL" {
		return out, errors.New("Info.plist does not describe a single app bundle")
	}
	str := func(key string) string { value, _ := p[key].(string); return value }
	out.diskIdentity = diskIdentity{ID: str("CFBundleIdentifier"), Version: str("CFBundleShortVersionString"), Build: str("CFBundleVersion"), MinimumOS: str("LSMinimumSystemVersion")}
	if out.ID != bundleID || out.Version == "" || out.Build == "" || out.MinimumOS == "" {
		return out, errors.New("app bundle identity is incomplete or does not match")
	}
	executable := str("CFBundleExecutable")
	if executable == "" || filepath.Base(executable) != executable {
		return out, errors.New("CFBundleExecutable is invalid")
	}
	archText, err := runAppTool("lipo", "-archs", filepath.Join(path, "Contents", "MacOS", executable))
	if err != nil {
		return out, errors.New("cannot verify app bundle architectures")
	}
	out.archs = strings.Fields(archText)
	if len(out.archs) == 0 || hasDuplicates(out.archs) || !slices.Contains(out.archs, "arm64") {
		return out, errors.New("app bundle has no unique arm64 architecture")
	}
	identityText, err := runAppTool("codesign", "-dv", "--verbose=4", path)
	if err != nil {
		return out, errors.New("cannot read app bundle signature information")
	}
	fields, err := parseCodeSignatureFields(identityText)
	if err != nil || fields["Identifier"] != bundleID || fields["Signature"] == "adhoc" || !developerIDTeamPattern.MatchString(fields["TeamIdentifier"]) {
		return out, errors.New("cannot verify Developer ID signing identity")
	}
	out.teamID = fields["TeamIdentifier"]
	verifyRec := Record{BundleID: out.ID, BundleVersion: out.Version, BundleBuild: out.Build, MinimumOS: out.MinimumOS, TeamID: out.teamID, Architectures: out.archs}
	if rec != nil {
		if rec.TeamID == "" || rec.AdHoc || rec.TeamID != out.teamID {
			return out, errors.New("installed app does not match the recorded Developer ID")
		}
		verifyRec.TeamID = rec.TeamID
	}
	if err := verifyAppBundle(path, verifyRec); err != nil {
		return out, errors.New("cannot verify app bundle Developer ID signature")
	}
	return out, nil
}

func fetchInventoryFeed(ctx context.Context, feedURL string) ([]byte, error) {
	if appSourceURLValidator(feedURL) != nil {
		return nil, fmt.Errorf("%w: feed URL is not public HTTPS", ErrNoUpdateFeed)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot create feed request", ErrNoUpdateFeed)
	}
	resp, err := appSourceClientFactory().Do(req)
	if err != nil {
		return nil, errors.New("cannot fetch update feed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("update feed returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxInventoryFeedBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxInventoryFeedBytes {
		return nil, errors.New("cannot read update feed within size limit")
	}
	return data, nil
}

type inventoryCandidate struct{ version, build string }

func inventorySparkleCandidate(settings trustedUpdaterSettings, raw []byte) (inventoryCandidate, error) {
	var out inventoryCandidate
	feedURL, err := url.Parse(settings.FeedURL)
	key, keyErr := base64.StdEncoding.DecodeString(settings.SparklePublicKey)
	if err != nil || keyErr != nil || len(key) != 32 || validateAppSourceURL(settings.FeedURL) != nil {
		return out, ErrNoUpdateFeed
	}
	if previewFeed.MatchString(feedURL.Path) {
		return out, ErrNoUpdateFeed
	}
	content, _, err := extractAndVerifySparkleFeed(raw, key, settings.RequireSignedFeed)
	if err != nil || bytes.Contains(bytes.ToUpper(content), []byte("<!DOCTYPE")) {
		return out, errors.New("cannot verify Sparkle feed signature or XML")
	}
	rss, err := parseSparkleRSS(content)
	if err != nil {
		return out, err
	}
	// Not all vendors sort an appcast, and a beta channel may precede
	// the stable one. Never infer availability from a delta or a preview.
	ambiguous := false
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
			cmp, ok := versions.Compare(item.ShortVersion, out.version)
			if !ok || cmp < 0 {
				continue
			}
			if cmp == 0 {
				buildCmp, ok := versions.Compare(item.Version, out.build)
				if !ok || buildCmp < 0 {
					continue
				}
				if buildCmp == 0 {
					ambiguous = true
					continue
				}
			}
		}
		ambiguous = false
		out = inventoryCandidate{version: item.ShortVersion, build: item.Version}
	}
	if out.version == "" || ambiguous {
		return inventoryCandidate{}, ErrNoUpdateFeed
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
					return inventoryCandidate{}, errors.New("cannot verify Sparkle DMG metadata")
				}
				return out, nil
			}
			// ZIP is an informational release hint only. We do not fetch it
			// or allow the DMG installer or adopt to consume it.
			if strings.HasSuffix(a.URL, ".zip") {
				sig, err := base64.StdEncoding.DecodeString(a.Signature)
				if err != nil || len(sig) != 64 || a.Size <= 0 || validateAppSourceURL(a.URL) != nil {
					return inventoryCandidate{}, ErrNoUpdateFeed
				}
				return out, nil
			}
		}
	}
	return inventoryCandidate{}, ErrNoUpdateFeed
}

func inventoryElectronCandidate(feedURL string, raw []byte) (string, error) {
	version, err := electronManifestVersion(raw)
	if err != nil {
		return "", err
	}
	if _, err := electronDMGCandidateFromLatestMacYML(feedURL, version, "unknown", "arm64", raw); err != nil {
		return "", fmt.Errorf("%w: cannot verify Electron candidate", ErrNoUpdateFeed)
	}
	return version, nil
}

func electronManifestVersion(raw []byte) (string, error) {
	if len(raw) == 0 || len(raw) > maxElectronUpdateFeedBytes {
		return "", ErrNoUpdateFeed
	}
	var version string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "version: ") {
			if version != "" {
				return "", ErrNoUpdateFeed
			}
			version = strings.TrimPrefix(line, "version: ")
		}
	}
	if !stableNumericVersion(version) {
		return "", ErrNoUpdateFeed
	}
	return version, nil
}

func stableNumericVersion(v string) bool {
	if len(v) > 128 {
		return false
	}
	for _, part := range strings.Split(v, ".") {
		if !versions.IsNumeric(part) {
			return false
		}
	}
	return true
}

var previewFeed = regexp.MustCompile(`(?i)(alpha|beta|canary|nightly|preview|(^|[^a-z])rc([^a-z]|$))`)
