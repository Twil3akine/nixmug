package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestAppDistributionRequiresVerifiableSourceAndIdentity(t *testing.T) {
	d := appDistribution{Name: "demo", Version: "1.0", DMGURL: "https://example.invalid/demo.dmg", DMGSize: 4, DMGSHA256: hex.EncodeToString(make([]byte, 32)), BundleID: "org.example.demo", BundleVersion: "1.0", BundleBuild: "10", Architectures: []string{"arm64"}, MinimumOS: "13.0", AdHocSignature: true}
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	d.DMGURL = "http://example.invalid/demo.dmg"
	if err := d.validate(); err == nil {
		t.Fatal("expected non-HTTPS source rejection")
	}
	d.DMGURL = "https://example.invalid/demo.dmg"
	d.AdHocSignature = false
	if err := d.validate(); err == nil {
		t.Fatal("expected missing signature identity rejection")
	}
}

func TestVerifyDMGIdentityChecksSizeAndHash(t *testing.T) {
	data := []byte("fake")
	sum := sha256.Sum256(data)
	d := appDistribution{Name: "demo", Version: "1.0", DMGURL: "https://example.invalid/demo.dmg", DMGSize: int64(len(data)), DMGSHA256: hex.EncodeToString(sum[:]), BundleID: "org.example.demo", BundleVersion: "1.0", BundleBuild: "10", Architectures: []string{"arm64"}, MinimumOS: "13.0", AdHocSignature: true}
	path := filepath.Join(t.TempDir(), "demo.dmg")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyDMGIdentity(path, d); err != nil {
		t.Fatal(err)
	}
	d.DMGSHA256 = hex.EncodeToString(make([]byte, 32))
	if err := verifyDMGIdentity(path, d); err == nil {
		t.Fatal("expected hash mismatch")
	}
}
