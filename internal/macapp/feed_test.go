package macapp

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"nixmug/internal/cask"
)

func TestNaniFeedFindsOnlyDMGAndKeepsPublishedHash(t *testing.T) {
	d := Distribution{FeedURL: "https://nani-desktop.kiok.jp/artifacts/latest-mac.yml", FeedKind: "electron"}
	f := []byte("version: 1.1.18\nfiles:\n  - url: Nani-1.1.18-arm64-mac.zip\n    sha512: /WQHSVUaPFWB5yjFRpPtR5RCad6r5kv91oOQF93O2372xJ2nR9bEp91uITGZrxkhMp96k/oGmXs/YZih1dSSkQ==\n    size: 123849199\n  - url: nani-1.1.18.dmg\n    sha512: hNL39xAoimL/HhiQP4O0YiNdVuUWsGOnYMLa6wW0PjnDsj4K5BQONF4KceiDv5wFnkyxaNNK73GwC/1REXuxEA==\n    size: 129187379\npath: Nani-1.1.18-arm64-mac.zip\nsha512: /WQHSVUaPFWB5yjFRpPtR5RCad6r5kv91oOQF93O2372xJ2nR9bEp91uITGZrxkhMp96k/oGmXs/YZih1dSSkQ==\n")
	c, err := d.catalogArtifact("1.1.18", "1.1.18", f)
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
	d := Distribution{FeedURL: "https://paco-assets.kiok.jp/appcast.xml", FeedKind: "sparkle"}
	d.SparklePublicKey = base64.StdEncoding.EncodeToString(pub)
	body := []byte(`<rss xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel><item><sparkle:version>12</sparkle:version><sparkle:shortVersionString>1.0.2</sparkle:shortVersionString><sparkle:hardwareRequirements>arm64</sparkle:hardwareRequirements><enclosure url="releases/Paco-1.0.2-12.dmg" length="10" sparkle:edSignature="` + base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)) + `"/></item></channel></rss>`)
	sig := ed25519.Sign(priv, body)
	feed := append(append([]byte(nil), body...), []byte("<!-- sparkle-signatures:\nedSignature: "+base64.StdEncoding.EncodeToString(sig)+"\nlength: "+strconv.Itoa(len(body))+"\n-->\n")...)
	c, err := d.catalogArtifact("1.0.2", "12", feed)
	if err != nil {
		t.Fatal(err)
	}
	if c.URL != "https://paco-assets.kiok.jp/releases/Paco-1.0.2-12.dmg" || c.Size != 10 || c.SparkleEd25519 == "" {
		t.Fatalf("candidate=%+v", c)
	}
	feed[0] ^= 1
	if _, err := d.catalogArtifact("1.0.2", "12", feed); err == nil {
		t.Fatal("tampered appcast was accepted")
	}
}

func TestFeedRejectsAmbiguousOrMismatchedMetadata(t *testing.T) {
	d := Distribution{FeedURL: "https://nani-desktop.kiok.jp/artifacts/latest-mac.yml", FeedKind: "electron"}
	f := []byte("version: 1.1.18\nfiles:\n  - url: one.dmg\n    sha512: hNL39xAoimL/HhiQP4O0YiNdVuUWsGOnYMLa6wW0PjnDsj4K5BQONF4KceiDv5wFnkyxaNNK73GwC/1REXuxEA==\n    size: 12\n  - url: two.dmg\n    sha512: hNL39xAoimL/HhiQP4O0YiNdVuUWsGOnYMLa6wW0PjnDsj4K5BQONF4KceiDv5wFnkyxaNNK73GwC/1REXuxEA==\n    size: 12\n")
	if _, err := d.catalogArtifact("1.1.17", "1.1.18", f); err == nil {
		t.Fatal("version mismatch was accepted")
	}
	if _, err := d.catalogArtifact("1.1.18", "1.1.18", f); err == nil {
		t.Fatal("ambiguous DMG metadata was accepted")
	}
}

// Simulate a publisher releasing new versions after the binary has shipped.
// Use an arbitrary app name and a single unchanged catalog definition.
func TestCatalogFollowsSignedReleasesAndImportsExactBuild(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(b []byte) string { return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, b)) }
	d := Distribution{Name: "example", BundleName: "Example.app", BundleID: "org.example.demo", SignatureTeamID: "ABCDEFGHIJ", Architectures: []string{"arm64"}, MinimumOS: "13.0",
		Version: "1.0", BundleVersion: "1.0", BundleBuild: "10", DMGURL: "https://updates.example.com/base.dmg", DMGSize: 1, DMGSHA256: strings.Repeat("a", 64),
		FeedKind: "sparkle", FeedURL: "https://updates.example.com/feed.xml", SparklePublicKey: base64.StdEncoding.EncodeToString(pub), SparkleEd25519: sign([]byte("base"))}
	oldFeed, oldDownload, oldInspect := appOfficialFeedFetcher, appOfficialDMGFetcher, appDirectInspector
	t.Cleanup(func() {
		appOfficialFeedFetcher, appOfficialDMGFetcher, appDirectInspector = oldFeed, oldDownload, oldInspect
	})
	release := func(version, build string) string {
		return fmt.Sprintf(`<item><sparkle:version>%s</sparkle:version><sparkle:shortVersionString>%s</sparkle:shortVersionString><enclosure url="%s.dmg" length="%d" sparkle:edSignature="%s"/></item>`, build, version, build, len(build), sign([]byte(build)))
	}
	body := func(items string) []byte {
		return testSparkleFeed(t, []byte(`<rss xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel>`+items+`</channel></rss>`), priv)
	}
	feed := body(release("1.2", "12") + release("1.1", "11"))
	appOfficialFeedFetcher = func(string) ([]byte, error) { return feed, nil }
	appOfficialDMGFetcher = func(c appFeedCandidate, path string) error {
		return os.WriteFile(path, []byte(strings.TrimSuffix(strings.TrimPrefix(c.URL, "https://updates.example.com/"), ".dmg")), 0600)
	}
	appDirectInspector = func(_ string, c cask.Candidate, hash string, size int64, _ string) (Record, error) {
		return Record{BundleID: d.BundleID, BundleName: d.BundleName, TeamID: d.SignatureTeamID, BundleVersion: c.BundleShortVersion, BundleBuild: c.BundleVersion, BundleCDHash: "signed", BundleDigest: "contents", DMGSHA256: hash, DMGSize: size, SourceURL: c.URL}, nil
	}
	installed := &diskIdentity{ID: d.BundleID, Version: "1.1", Build: "11"}
	for _, tc := range []struct {
		disk  *diskIdentity
		build string
	}{{nil, "12"}, {installed, "11"}} {
		got, err := prepareCatalogSource(d, tc.disk)
		if err != nil {
			t.Fatal(err)
		}
		defer got.cleanup()
		if got.record.BundleBuild != tc.build || got.record.Name != d.Name || got.record.SparklePublicKey != d.SparklePublicKey {
			t.Fatalf("wrong release: %+v", got.record)
		}
	}
	feed = body(release("1.2", "12"))
	if _, err := prepareCatalogSource(d, installed); err == nil {
		t.Fatal("silently substituted a newer version for an import")
	}
	feed = body(release("0.9", "9"))
	if _, err := prepareCatalogSource(d, nil); err == nil {
		t.Fatal("stale feed downgraded a fresh install")
	}
	feed[0] ^= 1
	if _, err := prepareCatalogSource(d, nil); err == nil {
		t.Fatal("tampered feed accepted")
	}
}
