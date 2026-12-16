package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strconv"
	"strings"
	"testing"
)

func feedTestDistribution(name string) appDistribution {
	if name == "paco" {
		return appDistribution{Name: "paco", BundleName: "Paco.app", Version: "1.0.2", DMGURL: "https://paco-assets.kiok.jp/releases/Paco-1.0.2-12.dmg", DMGSize: 1, DMGSHA256: strings.Repeat("a", 64), BundleID: "jp.kiok.paco", BundleVersion: "1.0.2", BundleBuild: "12", Architectures: []string{"arm64"}, MinimumOS: "26.0", SignatureTeamID: "564X7RU5D4", SparklePublicKey: base64.StdEncoding.EncodeToString(make([]byte, ed25519.PublicKeySize)), SparkleEd25519: base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))}
	}
	return appDistribution{Name: "nani", BundleName: "Nani.app", Version: "1.1.18", DMGURL: "https://nani-desktop.kiok.jp/artifacts/nani-1.1.18.dmg", DMGSize: 1, DMGSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", DMGSHA512: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", BundleID: "jp.kiok.nani", BundleVersion: "1.1.18", BundleBuild: "1.1.18", Architectures: []string{"arm64"}, MinimumOS: "12.0", SignatureTeamID: "564X7RU5D4"}
}

func TestNaniFeedFindsOnlyDMGAndKeepsPublishedHash(t *testing.T) {
	d := feedTestDistribution("nani")
	f := []byte("version: 1.1.18\nfiles:\n  - url: Nani-1.1.18-arm64-mac.zip\n    sha512: /WQHSVUaPFWB5yjFRpPtR5RCad6r5kv91oOQF93O2372xJ2nR9bEp91uITGZrxkhMp96k/oGmXs/YZih1dSSkQ==\n    size: 123849199\n  - url: nani-1.1.18.dmg\n    sha512: hNL39xAoimL/HhiQP4O0YiNdVuUWsGOnYMLa6wW0PjnDsj4K5BQONF4KceiDv5wFnkyxaNNK73GwC/1REXuxEA==\n    size: 129187379\npath: Nani-1.1.18-arm64-mac.zip\nsha512: /WQHSVUaPFWB5yjFRpPtR5RCad6r5kv91oOQF93O2372xJ2nR9bEp91uITGZrxkhMp96k/oGmXs/YZih1dSSkQ==\n")
	c, err := appFeedCandidateFromOfficialFeed(d, "1.1.18", "1.1.18", "arm64", f)
	if err != nil {
		t.Fatal(err)
	}
	if c.URL != "https://nani-desktop.kiok.jp/artifacts/nani-1.1.18.dmg" || c.Size != 129187379 || c.SHA512 == "" || c.SHA256 != "" || c.Verified {
		t.Fatalf("candidate=%+v", c)
	}
}

func TestPacoFeedRequiresValidSignatureAndUniqueEnclosure(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	d := feedTestDistribution("paco")
	d.SparklePublicKey = base64.StdEncoding.EncodeToString(pub)
	body := []byte(`<rss><channel><item><version>12</version><shortVersionString>1.0.2</shortVersionString><hardwareRequirements>arm64</hardwareRequirements><enclosure url="Paco-1.0.2-12.dmg" length="10" edSignature="` + base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)) + `"/></item></channel></rss>`)
	sig := ed25519.Sign(priv, body)
	feed := append(append([]byte(nil), body...), []byte("<!-- sparkle-signatures:\nedSignature: "+base64.StdEncoding.EncodeToString(sig)+"\nlength: "+strconv.Itoa(len(body))+"\n-->\n")...)
	c, err := appFeedCandidateFromOfficialFeed(d, "1.0.2", "12", "arm64", feed)
	if err != nil {
		t.Fatal(err)
	}
	if c.URL != "https://paco-assets.kiok.jp/releases/Paco-1.0.2-12.dmg" || c.Size != 10 || c.SparkleEd25519 == "" {
		t.Fatalf("candidate=%+v", c)
	}
	feed[0] ^= 1
	if _, err := appFeedCandidateFromOfficialFeed(d, "1.0.2", "12", "arm64", feed); err == nil {
		t.Fatal("tampered appcast was accepted")
	}
}

func TestFeedRejectsAmbiguousOrMismatchedMetadata(t *testing.T) {
	d := feedTestDistribution("nani")
	f := []byte("version: 1.1.18\nfiles:\n  - url: one.dmg\n    sha512: hNL39xAoimL/HhiQP4O0YiNdVuUWsGOnYMLa6wW0PjnDsj4K5BQONF4KceiDv5wFnkyxaNNK73GwC/1REXuxEA==\n    size: 12\n  - url: two.dmg\n    sha512: hNL39xAoimL/HhiQP4O0YiNdVuUWsGOnYMLa6wW0PjnDsj4K5BQONF4KceiDv5wFnkyxaNNK73GwC/1REXuxEA==\n    size: 12\n")
	if _, err := appFeedCandidateFromOfficialFeed(d, "1.1.17", "1.1.18", "arm64", f); err == nil {
		t.Fatal("version mismatch was accepted")
	}
	if _, err := appFeedCandidateFromOfficialFeed(d, "1.1.18", "1.1.18", "arm64", f); err == nil {
		t.Fatal("ambiguous DMG metadata was accepted")
	}
}
