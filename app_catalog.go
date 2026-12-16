package main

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

// appDistribution binds one named app to one exact upstream DMG and bundle identity.
type appDistribution struct {
	Name             string   `json:"name"`
	BundleName       string   `json:"bundle_name"`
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

func (d appDistribution) validate() error {
	parsedURL, urlErr := url.Parse(d.DMGURL)
	validOrigin := urlErr == nil && parsedURL != nil && parsedURL.Scheme == "https" && parsedURL.Hostname() != "" && parsedURL.User == nil
	if d.SourceKind == "direct-local" {
		validOrigin = validateLocalDMGOrigin(d.DMGURL) == nil
	} else if d.SourceKind == "direct-https" || d.SourceKind == "sparkle-update" || d.SourceKind == "electron-update" {
		validOrigin = validOrigin && appSourceURLValidator(d.DMGURL) == nil
	}
	if !validAppName(d.Name) || d.BundleName == "" || filepath.Base(d.BundleName) != d.BundleName || !strings.HasSuffix(d.BundleName, ".app") || d.Version == "" || !validOrigin || d.DMGSize <= 0 || !sha256Hex.MatchString(d.DMGSHA256) {
		return errors.New("アプリ名、HTTPS配布URL、サイズ、SHA-256がそろっていません")
	}
	if d.DMGSHA512 != "" && !sha512Hex.MatchString(d.DMGSHA512) {
		return errors.New("公表SHA-512の形式が不正です")
	}
	if (d.SparklePublicKey == "") != (d.SparkleEd25519 == "") {
		return errors.New("Sparkle公開鍵とDMG署名は両方指定してください")
	}
	if d.SparklePublicKey != "" {
		key, keyErr := base64.StdEncoding.DecodeString(d.SparklePublicKey)
		signature, signatureErr := base64.StdEncoding.DecodeString(d.SparkleEd25519)
		if keyErr != nil || len(key) != ed25519.PublicKeySize || signatureErr != nil || len(signature) != ed25519.SignatureSize {
			return errors.New("Sparkle Ed25519公開鍵または署名の形式が不正です")
		}
	}
	if !reverseDNS.MatchString(d.BundleID) || d.BundleVersion == "" || d.BundleBuild == "" || d.MinimumOS == "" || len(d.Architectures) == 0 {
		return errors.New("bundle ID、version/build、対応OS、アーキテクチャがそろっていません")
	}
	if (d.SignatureTeamID == "") == !d.AdHocSignature {
		return errors.New("署名Team IDまたは明示的なad-hoc署名のどちらかを指定してください")
	}
	return nil
}

// verifyDMGIdentity checks bytes against the app-specific distribution record.
// A size or hash mismatch is never reported as verified.
func verifyDMGIdentity(path string, d appDistribution) error {
	if err := d.validate(); err != nil {
		return fmt.Errorf("配布定義が未完成のため未検証です: %w", err)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("DMGを開けません: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("DMGを確認できません: %w", err)
	}
	if info.Size() != d.DMGSize {
		return fmt.Errorf("DMGサイズ不一致: expected=%d actual=%d", d.DMGSize, info.Size())
	}
	h := sha256.New()
	h512 := sha512.New()
	if _, err := io.Copy(io.MultiWriter(h, h512), f); err != nil {
		return fmt.Errorf("DMGを読み取れません: %w", err)
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if actual != d.DMGSHA256 {
		return fmt.Errorf("DMG SHA-256不一致: expected=%s actual=%s", d.DMGSHA256, actual)
	}
	if d.DMGSHA512 != "" && hex.EncodeToString(h512.Sum(nil)) != d.DMGSHA512 {
		return errors.New("公表DMG SHA-512と一致しません")
	}
	if d.SparklePublicKey != "" {
		key, _ := base64.StdEncoding.DecodeString(d.SparklePublicKey)
		signature, _ := base64.StdEncoding.DecodeString(d.SparkleEd25519)
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("Sparkle署名対象を読み戻せません: %w", err)
		}
		message, err := io.ReadAll(f)
		if err != nil || !ed25519.Verify(ed25519.PublicKey(key), message, signature) {
			return errors.New("Sparkle Ed25519署名がDMGと一致しません")
		}
	}
	return nil
}
