package macapp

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
	d := Distribution{Name: "demo", BundleName: "Demo.app", Version: "1.0", DMGURL: "https://example.invalid/demo.dmg", DMGSize: 4, DMGSHA256: hex.EncodeToString(make([]byte, 32)), BundleID: "org.example.demo", BundleVersion: "1.0", BundleBuild: "10", Architectures: []string{"arm64"}, MinimumOS: "13.0", AdHocSignature: true}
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

func TestNotesCatalogDistributionAndSparkleSignature(t *testing.T) {
	useTestCatalog(t)
	catalog, err := LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	d, ok := catalog["notes"]
	if !ok {
		t.Fatal("Notes distribution is missing")
	}
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	if d.FeedKind != "sparkle" || d.FeedURL == "" || d.SignatureTeamID != "ABCDE12345" || d.BundleID != "org.example.notes" || d.SparklePublicKey == "" {
		t.Fatalf("unexpected Notes distribution: %+v", d)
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

func TestStudioCatalogDistribution(t *testing.T) {
	useTestCatalog(t)
	catalog, err := LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	d, ok := catalog["studio"]
	if !ok {
		t.Fatal("Studio distribution is missing")
	}
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	if d.FeedURL != "" || d.BundleID != "org.example.studio" || !d.AdHocSignature || d.SignatureTeamID != "" {
		t.Fatalf("unexpected Studio distribution: %+v", d)
	}
}

func TestSketchCatalogDistribution(t *testing.T) {
	useTestCatalog(t)
	catalog, err := LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	d, ok := catalog["sketch"]
	if !ok {
		t.Fatal("Sketch distribution is missing")
	}
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	if d.FeedKind != "electron" || d.FeedURL == "" || d.SignatureTeamID != "ABCDE12345" || d.BundleID != "org.example.sketch" {
		t.Fatalf("unexpected Sketch distribution: %+v", d)
	}
}

func TestVerifyDMGIdentityChecksSizeAndHash(t *testing.T) {
	data := []byte("fake")
	sum := sha256.Sum256(data)
	d := Distribution{Name: "demo", BundleName: "Demo.app", Version: "1.0", DMGURL: "https://example.invalid/demo.dmg", DMGSize: int64(len(data)), DMGSHA256: hex.EncodeToString(sum[:]), BundleID: "org.example.demo", BundleVersion: "1.0", BundleBuild: "10", Architectures: []string{"arm64"}, MinimumOS: "13.0", AdHocSignature: true}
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

func useTestCatalog(t *testing.T) {
	t.Helper()
	before := appCatalogFile
	t.Cleanup(func() { appCatalogFile = before })
	appCatalogFile = filepath.Join("testdata", "catalog.json")
}

func TestPersonalCatalogIsOptionalAndOwned(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if items, err := LoadCatalog(); err != nil || len(items) != 0 {
		t.Fatalf("unexpected default catalog: %v %v", items, err)
	}
	data, err := os.ReadFile("testdata/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".config", "nixmug")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "catalog.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if items, err := LoadCatalog(); err != nil || len(items) != 3 {
		t.Fatalf("personal catalog: %v %v", items, err)
	}
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCatalog(); err == nil {
		t.Fatal("accepted writable catalog")
	}
}
