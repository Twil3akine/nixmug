package macapp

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

	"nixmug/internal/cask"
	"nixmug/internal/userdir"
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

// VerifyPinnedArchive checks the recorded Nix root and exact distribution
// bytes without mounting the image or inspecting a live application.
func VerifyPinnedArchive(rec Record) error {
	if err := verifyPinnedRoot(rec); err != nil {
		return err
	}
	if err := appRestoreDMGVerifier(rec.StorePath, appDistributionFromRecord(rec)); err != nil {
		return fmt.Errorf("could not re-verify the recorded pinned DMG: %w", err)
	}
	return nil
}

func verifyPinnedRoot(rec Record) error {
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		return err
	}
	if err := validateAppRecord(rec, roots, dest); err != nil {
		return fmt.Errorf("existing app record is not trusted: %w", err)
	}
	if err := verifyTrustedAppRoots(os.Getenv("HOME"), dir, roots); err != nil {
		return err
	}
	root := filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)
	rootInfo, err := os.Lstat(root)
	if err != nil || rootInfo.Mode()&os.ModeSymlink == 0 {
		return errors.New("existing Nix GC root is not a regular symlink")
	}
	rootTarget, err := os.Readlink(root)
	if err != nil || rootTarget != rec.StorePath {
		return errors.New("existing Nix GC root does not point to the recorded pinned DMG")
	}
	if _, err := appStorePathStat(rec.StorePath); err != nil {
		return errors.New("recorded DMG is missing from the Nix store")
	}
	return nil
}

// trustedUpdaterSettingsFromPinnedApp is read-only. Its caller must hold the
// app-operation lock and must already have established that rec is the managed
// app being adopted; this function independently validates its record, GC root,
// fixed DMG bytes, mounted app signature, and bundle digest before reading the
// updater configuration. It never reads settings from the mutable installed app.
func trustedUpdaterSettingsFromPinnedApp(rec Record) (trustedUpdaterSettings, error) {
	var empty trustedUpdaterSettings
	if err := VerifyPinnedArchive(rec); err != nil {
		return empty, err
	}
	var settings trustedUpdaterSettings
	hash, digest, err := inspectCandidateAppDMGWith(rec.StorePath, rec, func(appPath, cdhash, bundleDigest string) error {
		if rec.BundleCDHash != "" && !strings.EqualFold(cdhash, rec.BundleCDHash) {
			return errors.New("bundle CDHash in the pinned DMG does not match the record")
		}
		if rec.BundleDigest != "" && bundleDigest != rec.BundleDigest {
			return errors.New("bundle contents in the pinned DMG do not match the record")
		}
		var inspectErr error
		settings, inspectErr = trustedUpdaterSettingsFromVerifiedBundle(appPath)
		return inspectErr
	})
	if err != nil {
		return empty, err
	}
	if rec.BundleCDHash != "" && !strings.EqualFold(hash, rec.BundleCDHash) || rec.BundleDigest != "" && digest != rec.BundleDigest {
		return empty, errors.New("recorded bundle identity does not match the pinned DMG")
	}
	return settings, nil
}

func verifyTrustedAppRoots(home, dir, roots string) error {
	if !filepath.IsAbs(home) || !userdir.Within(home, dir) || !userdir.Within(home, roots) {
		return errors.New("app record or root path is outside HOME")
	}
	for _, target := range []string{dir, roots} {
		rel, err := filepath.Rel(home, target)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return errors.New("invalid app record or root path")
		}
		current := home
		if err := userdir.VerifyDirectory(current, false); err != nil {
			return errors.New("HOME ownership or path is unsafe")
		}
		parts := strings.Split(rel, string(filepath.Separator))
		for i, part := range parts {
			current = filepath.Join(current, part)
			private := i == len(parts)-1
			if err := userdir.VerifyDirectory(current, private); err != nil {
				return errors.New("app record or Nix root directory chain is unsafe")
			}
		}
	}
	return nil
}

func trustedUpdaterSettingsFromVerifiedBundle(appPath string) (trustedUpdaterSettings, error) {
	var empty trustedUpdaterSettings
	if err := rejectEscapingSymlinks(appPath); err != nil {
		return empty, errors.New("could not safely verify symlinks in the trusted bundle")
	}
	infoPath := filepath.Join("Contents", "Info.plist")
	if _, _, err := ReadRegularBundleFile(appPath, infoPath, 1<<20, true); err != nil {
		return empty, fmt.Errorf("could not safely read the signed Info.plist: %w", err)
	}
	jsonText, err := runAppTool("plutil", "-convert", "json", "-o", "-", filepath.Join(appPath, infoPath))
	if err != nil || len(jsonText) == 0 || len(jsonText) > maxTrustedInfoPlistJSONBytes || cask.RejectDuplicateJSONKeys([]byte(jsonText)) != nil {
		return empty, errors.New("signed Info.plist JSON is invalid or too large")
	}
	var info map[string]any
	if err := json.Unmarshal([]byte(jsonText), &info); err != nil || info == nil {
		return empty, errors.New("could not parse the signed Info.plist")
	}
	_, hasFeed := info["SUFeedURL"]
	_, hasKey := info["SUPublicEDKey"]
	_, hasSignedPolicy := info["SURequireSignedFeed"]
	hasAnySparkle := hasFeed || hasKey || hasSignedPolicy
	electronPath := filepath.Join("Contents", "Resources", "app-update.yml")
	electronBytes, electronPresent, err := ReadRegularBundleFile(appPath, electronPath, maxElectronUpdateConfigBytes, false)
	if err != nil {
		return empty, fmt.Errorf("could not safely read the signed Electron updater configuration: %w", err)
	}
	if hasAnySparkle && electronPresent {
		return empty, errors.New("rejected because both Sparkle and Electron update mechanisms are present")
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
			return empty, errors.New("could not fully verify the Sparkle source, Ed25519 public key, and signature policy")
		}
		return trustedUpdaterSettings{Kind: "sparkle", FeedURL: feedURL, SparklePublicKey: publicKey, RequireSignedFeed: requireSignedFeed}, nil
	}
	if electronPresent {
		target, err := electronFeedTargetFromAppUpdateConfig(electronBytes)
		if err != nil || appSourceURLValidator(target.FeedURL) != nil {
			return empty, errors.New("could not verify the generic HTTPS Electron source")
		}
		return trustedUpdaterSettings{Kind: "electron", FeedURL: target.FeedURL}, nil
	}
	return empty, ErrNoUpdateFeed
}

// ReadRegularBundleFile refuses symlinked path components and only reads a
// bounded regular file under the already verified mounted app bundle.
func ReadRegularBundleFile(appPath, relative string, max int64, required bool) ([]byte, bool, error) {
	clean := filepath.Clean(relative)
	if filepath.IsAbs(relative) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return nil, false, errors.New("invalid bundle-relative path")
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
			return nil, false, errors.New("symlinks are not allowed in configuration paths")
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				return nil, false, errors.New("configuration path parent is not a regular directory")
			}
			continue
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > max {
			return nil, false, errors.New("configuration is not a regular file or exceeds the size limit")
		}
		f, err := os.Open(current)
		if err != nil {
			return nil, false, err
		}
		opened, statErr := f.Stat()
		if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) || opened.Size() != info.Size() {
			_ = f.Close()
			return nil, false, errors.New("configuration file changed while being read")
		}
		data, readErr := io.ReadAll(io.LimitReader(f, max+1))
		closeErr := f.Close()
		if readErr != nil || closeErr != nil || int64(len(data)) != info.Size() || int64(len(data)) > max {
			return nil, false, errors.New("could not read the complete configuration file")
		}
		return data, true, nil
	}
	return nil, false, errors.New("invalid configuration file path")
}
