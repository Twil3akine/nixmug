package macapp

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Distribution binds one named app to one exact upstream DMG and bundle identity.
type Distribution struct {
	Name             string   `json:"name"`
	BundleName       string   `json:"bundle_name"`
	FeedKind         string   `json:"feed_kind,omitempty"`
	FeedURL          string   `json:"feed_url,omitempty"`
	Version          string   `json:"version"`
	DMGURL           string   `json:"dmg_url"`
	DMGSize          int64    `json:"dmg_size"`
	DMGSHA256        string   `json:"dmg_sha256"`
	DMGSHA512        string   `json:"dmg_sha512,omitempty"`
	BundleID         string   `json:"bundle_id"`
	BundleVersion    string   `json:"bundle_version"`
	BundleBuild      string   `json:"bundle_build"`
	Architectures    []string `json:"architectures"`
	MinimumOS        string   `json:"minimum_os"`
	SignatureTeamID  string   `json:"signature_team_id,omitempty"`
	AdHocSignature   bool     `json:"ad_hoc_signature,omitempty"`
	SparklePublicKey string   `json:"sparkle_public_key,omitempty"`
	SparkleEd25519   string   `json:"sparkle_ed25519,omitempty"`
	SourceKind       string   `json:"-"`
}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)
var sha512Hex = regexp.MustCompile(`^[0-9a-f]{128}$`)
var reverseDNS = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)

func (d Distribution) validate() error {
	parsedURL, urlErr := url.Parse(d.DMGURL)
	validOrigin := urlErr == nil && parsedURL != nil && parsedURL.Scheme == "https" && parsedURL.Hostname() != "" && parsedURL.User == nil
	if d.SourceKind == "direct-local" {
		validOrigin = validateLocalDMGOrigin(d.DMGURL) == nil
	} else if d.SourceKind == "direct-https" || d.SourceKind == "sparkle-update" || d.SourceKind == "electron-update" {
		validOrigin = validOrigin && appSourceURLValidator(d.DMGURL) == nil
	}
	if !validAppName(d.Name) || d.BundleName == "" || filepath.Base(d.BundleName) != d.BundleName || !strings.HasSuffix(d.BundleName, ".app") || d.Version == "" || !validOrigin || d.DMGSize <= 0 || !sha256Hex.MatchString(d.DMGSHA256) {
		return errors.New("app name, HTTPS download URL, size, and SHA-256 are required")
	}
	if d.DMGSHA512 != "" && !sha512Hex.MatchString(d.DMGSHA512) {
		return errors.New("published SHA-512 has an invalid format")
	}
	if (d.SparklePublicKey == "") != (d.SparkleEd25519 == "") {
		return errors.New("both a Sparkle public key and DMG signature are required")
	}
	if d.SparklePublicKey != "" {
		key, keyErr := base64.StdEncoding.DecodeString(d.SparklePublicKey)
		signature, signatureErr := base64.StdEncoding.DecodeString(d.SparkleEd25519)
		if keyErr != nil || len(key) != ed25519.PublicKeySize || signatureErr != nil || len(signature) != ed25519.SignatureSize {
			return errors.New("Sparkle Ed25519 public key or signature has an invalid format")
		}
	}
	if !reverseDNS.MatchString(d.BundleID) || d.BundleVersion == "" || d.BundleBuild == "" || d.MinimumOS == "" || len(d.Architectures) == 0 {
		return errors.New("bundle ID, version/build, minimum OS, and architectures are required")
	}
	if (d.SignatureTeamID == "") == !d.AdHocSignature {
		return errors.New("specify either a signing Team ID or an explicit ad-hoc signature")
	}
	if d.FeedURL != "" || d.FeedKind != "" {
		feed, err := url.Parse(d.FeedURL)
		if err != nil || validateAppSourceURL(d.FeedURL) != nil || feed.Host != parsedURL.Host || d.AdHocSignature || !developerIDTeamPattern.MatchString(d.SignatureTeamID) {
			return errors.New("catalog updates require a same-origin HTTPS feed and a Developer ID team")
		}
		switch d.FeedKind {
		case "sparkle":
			if d.SparklePublicKey == "" || !strings.HasSuffix(feed.Path, ".xml") {
				return errors.New("expected a signed Sparkle appcast")
			}
		case "electron":
			if d.SparklePublicKey != "" || !strings.HasSuffix(feed.Path, "/latest-mac.yml") {
				return errors.New("expected an Electron latest-mac.yml manifest")
			}
		default:
			return errors.New("unsupported catalog update feed")
		}
	}
	return nil
}

// verifyDMGIdentity checks bytes against the app-specific distribution record.
// A size or hash mismatch is never reported as verified.
func verifyDMGIdentity(path string, d Distribution) error {
	if err := d.validate(); err != nil {
		return fmt.Errorf("distribution definition is incomplete and unverified: %w", err)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("cannot open DMG: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("cannot inspect DMG: %w", err)
	}
	if info.Size() != d.DMGSize {
		return fmt.Errorf("DMG size mismatch: expected=%d actual=%d", d.DMGSize, info.Size())
	}
	h := sha256.New()
	h512 := sha512.New()
	if _, err := io.Copy(io.MultiWriter(h, h512), f); err != nil {
		return fmt.Errorf("cannot read DMG: %w", err)
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if actual != d.DMGSHA256 {
		return fmt.Errorf("DMG SHA-256 mismatch: expected=%s actual=%s", d.DMGSHA256, actual)
	}
	if d.DMGSHA512 != "" && hex.EncodeToString(h512.Sum(nil)) != d.DMGSHA512 {
		return errors.New("DMG does not match the published SHA-512")
	}
	if d.SparklePublicKey != "" {
		key, _ := base64.StdEncoding.DecodeString(d.SparklePublicKey)
		signature, _ := base64.StdEncoding.DecodeString(d.SparkleEd25519)
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("cannot read back Sparkle signature payload: %w", err)
		}
		message, err := io.ReadAll(f)
		if err != nil || !ed25519.Verify(ed25519.PublicKey(key), message, signature) {
			return errors.New("Sparkle Ed25519 signature does not match the DMG")
		}
	}
	return nil
}

// ValidBundleID reports whether id has the expected reverse-DNS format.
func ValidBundleID(id string) bool { return reverseDNS.MatchString(id) }
