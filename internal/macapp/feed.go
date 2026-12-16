package macapp

import (
	"errors"
	"net/url"

	"nixmug/internal/versions"
)

const maxOfficialFeedBytes = 2 << 20

// A candidate identifies a download. Its signature or digest must be checked
// against the actual bytes before the DMG can become a recovery input.
type appFeedCandidate struct {
	URL              string
	Size             int64
	SHA512           string
	SparklePublicKey string
	SparkleEd25519   string
	SHA256           string
	Verified         bool
}

func (d Distribution) updater() trustedUpdaterSettings {
	return trustedUpdaterSettings{Kind: d.FeedKind, FeedURL: d.FeedURL,
		SparklePublicKey: d.SparklePublicKey, RequireSignedFeed: d.FeedKind == "sparkle"}
}

func (s trustedUpdaterSettings) latest(raw []byte) (inventoryCandidate, error) {
	switch s.Kind {
	case "sparkle":
		return inventorySparkleCandidate(s, raw)
	case "electron":
		version, err := inventoryElectronCandidate(s.FeedURL, raw)
		return inventoryCandidate{version: version}, err
	default:
		return inventoryCandidate{}, ErrNoUpdateFeed
	}
}

// The exact same parsers serve installation, import, and in-app adoption.
func (s trustedUpdaterSettings) artifact(version, build string, raw []byte) (appFeedCandidate, error) {
	switch s.Kind {
	case "sparkle":
		cfg := sparkleFeedConfig{FeedURL: s.FeedURL, PublicKey: s.SparklePublicKey, RequireSignedFeed: s.RequireSignedFeed}
		parsed, err := sparkleCandidateFromAppcast(cfg, version, build, "arm64", raw)
		return parsed.Artifact, err
	case "electron":
		if build == "" {
			build = "unknown" // The manifest has no build. Read it from the signed bundle.
		}
		parsed, err := electronDMGCandidateFromLatestMacYML(s.FeedURL, version, build, "arm64", raw)
		return parsed.Artifact, err
	default:
		return appFeedCandidate{}, ErrNoUpdateFeed
	}
}

func (d Distribution) catalogArtifact(version, build string, raw []byte) (appFeedCandidate, error) {
	c, err := d.updater().artifact(version, build, raw)
	if err != nil {
		return appFeedCandidate{}, err
	}
	base, err := url.Parse(d.FeedURL)
	target, targetErr := url.Parse(c.URL)
	if err != nil || targetErr != nil || base.Host != target.Host {
		return appFeedCandidate{}, errors.New("catalog DMG changed origin")
	}
	return c, nil
}

// A fresh install may advance beyond the catalog's known release. An import
// must match the existing app exactly. Recovery always uses the saved record.
func downloadCatalogDMG(path string, d Distribution, installed *diskIdentity) (Distribution, error) {
	if installed != nil && installed.ID != d.BundleID {
		return Distribution{}, errors.New("installed bundle ID differs from the catalog")
	}
	if d.FeedURL == "" || installed != nil && installed.Version == d.BundleVersion && installed.Build == d.BundleBuild {
		return d, downloadAppDMG(path, d)
	}
	raw, err := appOfficialFeedFetcher(d.FeedURL)
	if err != nil {
		return Distribution{}, err
	}
	var target inventoryCandidate
	if installed != nil {
		target = inventoryCandidate{version: installed.Version, build: installed.Build}
	} else {
		target, err = d.updater().latest(raw)
		if err != nil {
			return Distribution{}, err
		}
		switch versions.UpdateStatus(d.BundleVersion, d.BundleBuild, target.version, target.build) {
		case "current":
			// Never accept different bytes for the same catalog release.
			return d, downloadAppDMG(path, d)
		case "available":
		default:
			return Distribution{}, errors.New("update feed is older than the catalog or cannot be compared")
		}
	}
	c, err := d.catalogArtifact(target.version, target.build, raw)
	if err != nil {
		return Distribution{}, err
	}
	if err := appOfficialDMGFetcher(c, path); err != nil {
		return Distribution{}, err
	}
	d.DMGSHA256, d.DMGSHA512, err = hashFileSHA256SHA512(path)
	if err != nil {
		return Distribution{}, err
	}
	d.DMGURL, d.DMGSize, d.SparkleEd25519 = c.URL, c.Size, c.SparkleEd25519
	d.Version, d.BundleVersion, d.BundleBuild = target.version, target.version, target.build
	return d, nil
}
