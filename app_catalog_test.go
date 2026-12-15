package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestAppDistributionRequiresVerifiableSourceAndIdentity(t *testing.T) {
	d := appDistribution{Name: "demo", BundleName: "Demo.app", Version: "1.0", DMGURL: "https://example.invalid/demo.dmg", DMGSize: 4, DMGSHA256: hex.EncodeToString(make([]byte, 32)), BundleID: "org.example.demo", BundleVersion: "1.0", BundleBuild: "10", Architectures: []string{"arm64"}, MinimumOS: "13.0", AdHocSignature: true}
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	d.DMGURL = "http://example.invalid/demo.dmg"
	if err := d.validate(); err == nil {
		t.Fatal("expected non-HTTPS source rejection")
	}
	d.DMGURL = "https://example.invalid/demo.dmg"
	d.BundleName = "../Demo.app"
	if err := d.validate(); err == nil {
		t.Fatal("expected unsafe bundle filename rejection")
	}
	d.BundleName = "Demo.app"
	d.AdHocSignature = false
	if err := d.validate(); err == nil {
		t.Fatal("expected missing signature identity rejection")
	}
}

func TestPacoCatalogDistributionAndSparkleSignature(t *testing.T) {
	catalog, err := loadAppCatalog()
	if err != nil {
		t.Fatal(err)
	}
	d, ok := catalog["paco"]
	if !ok {
		t.Fatal("Paco distribution is missing")
	}
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	if d.Version != "1.0.2" || d.BundleName != "Paco.app" || d.BundleID != "jp.kiok.paco" || d.BundleBuild != "12" || d.MinimumOS != "26.0" || d.DMGSize != 11384985 || d.DMGSHA256 != "d9822b3cde61cd4dcf9ff024f66eaee516241d90374def2ad858f30d18afe293" {
		t.Fatalf("unexpected Paco distribution: %+v", d)
	}
	data := []byte("signed fixture")
	publicKey, privateKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	d.DMGSize = int64(len(data))
	d.DMGSHA256 = hex.EncodeToString(sum[:])
	d.SparklePublicKey = base64.StdEncoding.EncodeToString(publicKey)
	d.SparkleEd25519 = base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, data))
	path := filepath.Join(t.TempDir(), "signed.dmg")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyDMGIdentity(path, d); err != nil {
		t.Fatal(err)
	}
	d.SparkleEd25519 = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	if err := verifyDMGIdentity(path, d); err == nil {
		t.Fatal("expected bad Sparkle signature rejection")
	}
}

func TestKagaminaHostCatalogDistribution(t *testing.T) {
	catalog, err := loadAppCatalog()
	if err != nil {
		t.Fatal(err)
	}
	d, ok := catalog["kagamina-host"]
	if !ok {
		t.Fatal("Kagamina Host distribution is missing")
	}
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	if d.Version != "1.2.0" || d.BundleName != "KagaminaHost.app" || d.BundleID != "org.kagamina.host" || d.BundleBuild != "3" || d.MinimumOS != "14.0" || d.DMGSize != 2113860 || d.DMGSHA256 != "9da0f58b538cdb04890401970f8ce4143410e6c311f1291b580d91bd75c0c4e6" || !d.AdHocSignature || d.SignatureTeamID != "" {
		t.Fatalf("unexpected Kagamina Host distribution: %+v", d)
	}
}

func TestNaniCatalogDistribution(t *testing.T) {
	catalog, err := loadAppCatalog()
	if err != nil {
		t.Fatal(err)
	}
	d, ok := catalog["nani"]
	if !ok {
		t.Fatal("Nani distribution is missing")
	}
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	if d.Version != "1.1.18" || d.BundleName != "Nani.app" || d.BundleID != "jp.kiok.nani" || d.BundleVersion != "1.1.18" || d.BundleBuild != "1.1.18" || d.MinimumOS != "12.0" || d.DMGSize != 129187379 || d.DMGSHA256 != "e59237acd695ef1cb9774d3a0f6caa00037faca34e3e747d4ae1b4e2e03fced7" || d.DMGSHA512 == "" {
		t.Fatalf("unexpected Nani distribution: %+v", d)
	}
}

func TestVerifyDMGIdentityChecksSizeAndHash(t *testing.T) {
	data := []byte("fake")
	sum := sha256.Sum256(data)
	d := appDistribution{Name: "demo", BundleName: "Demo.app", Version: "1.0", DMGURL: "https://example.invalid/demo.dmg", DMGSize: int64(len(data)), DMGSHA256: hex.EncodeToString(sum[:]), BundleID: "org.example.demo", BundleVersion: "1.0", BundleBuild: "10", Architectures: []string{"arm64"}, MinimumOS: "13.0", AdHocSignature: true}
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
