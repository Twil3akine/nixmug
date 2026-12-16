package macapp

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"testing"

	"nixmug/internal/testfixture"
	"nixmug/internal/versions"
)

func TestInventorySparkleStableSignedCandidate(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString(pub)
	archiveSig := base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	body := []byte(`<rss xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel><item><sparkle:version>113</sparkle:version><sparkle:shortVersionString>2.0.6</sparkle:shortVersionString><sparkle:hardwareRequirements>arm64</sparkle:hardwareRequirements><enclosure url="https://updates.example.com/releases/app.dmg" length="50" sparkle:edSignature="` + archiveSig + `"/></item></channel></rss>`)
	settings := trustedUpdaterSettings{Kind: "sparkle", FeedURL: "https://updates.example.com/appcast.xml", SparklePublicKey: key, RequireSignedFeed: true}
	feed := testSparkleFeed(t, body, priv)
	if _, e := sparkleCandidateFromAppcast(sparkleFeedConfig{FeedURL: settings.FeedURL, PublicKey: key, RequireSignedFeed: true}, "2.0.6", "113", "arm64", feed); e != nil {
		t.Fatalf("existing parser rejected fixture: %v", e)
	}
	candidate, err := inventorySparkleCandidate(settings, feed)
	if err != nil {
		t.Fatal(err)
	}
	if candidate.version != "2.0.6" || candidate.build != "113" {
		t.Fatalf("unexpected candidate: %+v", candidate)
	}
}

func TestInventorySparkleBuildOnlyAndStaleCandidates(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	settings := trustedUpdaterSettings{FeedURL: "https://updates.example.com/appcast.xml", SparklePublicKey: base64.StdEncoding.EncodeToString(pub), RequireSignedFeed: true}
	makeFeed := func(version, build string) []byte {
		body := []byte(`<rss xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel><item><sparkle:version>` + build + `</sparkle:version><sparkle:shortVersionString>` + version + `</sparkle:shortVersionString><sparkle:hardwareRequirements>arm64</sparkle:hardwareRequirements><enclosure url="https://updates.example.com/releases/app.dmg" length="50" sparkle:edSignature="` + base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)) + `"/></item></channel></rss>`)
		return testSparkleFeed(t, body, priv)
	}
	candidate, err := inventorySparkleCandidate(settings, makeFeed("2.0.5", "113"))
	if err != nil || candidate.version != "2.0.5" || candidate.build != "113" {
		t.Fatalf("build-only update rejected: %+v, %v", candidate, err)
	}
	for _, v := range []struct{ ver, build, status string }{{"2.0.4", "99", "ahead"}, {"2.0.5", "111", "ahead"}, {"2.0.5", "112", "current"}, {"2.0.5", "113", "available"}} {
		c, err := inventorySparkleCandidate(settings, makeFeed(v.ver, v.build))
		if err != nil {
			t.Fatal(err)
		}
		if status := versions.UpdateStatus("2.0.5", "112", c.version, c.build); status != v.status {
			t.Errorf("feed %v status %v", v, status)
		}
	}
}

func TestInventorySparkleRejectsPreviewUnsignedAndAmbiguous(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString(pub)
	item := `<item><sparkle:version>113</sparkle:version><sparkle:shortVersionString>2.0.6</sparkle:shortVersionString><sparkle:hardwareRequirements>arm64</sparkle:hardwareRequirements><enclosure url="https://updates.example.com/releases/app.dmg" length="50" sparkle:edSignature="` + base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)) + `"/></item>`
	wrap := func(item string) []byte {
		return []byte(`<rss xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel>` + item + `</channel></rss>`)
	}
	settings := trustedUpdaterSettings{Kind: "sparkle", FeedURL: "https://updates.example.com/appcast.xml", SparklePublicKey: key, RequireSignedFeed: true}
	preview := strings.Replace(item, "</item>", `<sparkle:channel>beta</sparkle:channel></item>`, 1)
	older := strings.Replace(item, "113", "112", 1)
	for _, items := range []string{older + older + item, item + older + older, preview + item} {
		got, err := inventorySparkleCandidate(settings, testSparkleFeed(t, wrap(items), priv))
		if err != nil || got.build != "113" {
			t.Errorf("older or preview release hid latest stable build: %+v %v", got, err)
		}
	}
	if _, err := inventorySparkleCandidate(settings, testSparkleFeed(t, wrap(item+item), priv)); !errors.Is(err, ErrNoUpdateFeed) {
		t.Errorf("ambiguous latest update accepted: %v", err)
	}
	for _, ext := range []string{"dmg", "zip"} {
		noArch := strings.Replace(item, "<sparkle:hardwareRequirements>arm64</sparkle:hardwareRequirements>", "", 1)
		body := wrap(strings.Replace(noArch, "app.dmg", "app."+ext, 1))
		got, err := inventorySparkleCandidate(settings, testSparkleFeed(t, body, priv))
		if err != nil || got.version != "2.0.6" || got.build != "113" {
			t.Fatalf("stable %s hint without hardware field: %+v %v", ext, got, err)
		}
	}
	for name, feed := range map[string][]byte{"preview": testSparkleFeed(t, wrap(preview), priv), "multiple DMGs": testSparkleFeed(t, wrap(strings.Replace(item, `</item>`, strings.Replace(item, `<item>`, ``, 1), 1)), priv)} {
		t.Run(name, func(t *testing.T) {
			if _, err := inventorySparkleCandidate(settings, feed); !errors.Is(err, ErrNoUpdateFeed) {
				t.Fatalf("expected unsupported feed, got %v", err)
			}
		})
	}
	unsigned := wrap(item)
	if _, err := inventorySparkleCandidate(settings, unsigned); err == nil {
		t.Fatal("required unsigned feed accepted")
	}
	badSig := testSparkleFeed(t, wrap(item), priv)
	badSig[0] ^= 1
	if _, err := inventorySparkleCandidate(settings, badSig); err == nil {
		t.Fatal("tampered signed feed accepted")
	}
}

func TestInventoryElectronCandidateRequiresOneSupportedDMG(t *testing.T) {
	valid := "version: 2.1.0\nfiles:\n  - url: app.dmg\n    sha512: " + base64.StdEncoding.EncodeToString(make([]byte, 64)) + "\n    size: 100\n"
	version, err := inventoryElectronCandidate("https://updates.example.com/mac/latest-mac.yml", []byte(valid))
	if err != nil || version != "2.1.0" {
		t.Fatalf("got %q, %v", version, err)
	}
	for _, feed := range []string{
		strings.Replace(valid, "2.1.0", "2.1.0-beta.1", 1),
		strings.Replace(valid, "app.dmg", "app.zip", 1),
		strings.Replace(valid, "url: app.dmg", "url: https://evil.example.net/app.dmg", 1),
	} {
		if _, err := inventoryElectronCandidate("https://updates.example.com/mac/latest-mac.yml", []byte(feed)); !errors.Is(err, ErrNoUpdateFeed) {
			t.Errorf("unsupported Electron feed error = %v", err)
		}
	}
}

func TestInventoryFetchRedactsErrorsAndHonorsContext(t *testing.T) {
	oldValidator, oldFactory := appSourceURLValidator, appSourceClientFactory
	t.Cleanup(func() { appSourceURLValidator, appSourceClientFactory = oldValidator, oldFactory })
	appSourceURLValidator = func(string) error { return nil }
	appSourceClientFactory = func() *http.Client {
		return &http.Client{Transport: testfixture.RoundTripper(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("https://secret.example.test/?token=private")
		})}
	}
	_, err := fetchInventoryFeed(context.Background(), "https://public.example.test/feed.xml")
	if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "token") {
		t.Fatalf("unredacted fetch error: %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	appSourceClientFactory = func() *http.Client {
		return &http.Client{Transport: testfixture.RoundTripper(func(r *http.Request) (*http.Response, error) { return nil, r.Context().Err() })}
	}
	_, err = fetchInventoryFeed(canceled, "https://public.example.test/feed.xml")
	if err == nil || strings.Contains(err.Error(), "public.example") {
		t.Fatalf("context/fetch error was not redacted: %v", err)
	}
}
