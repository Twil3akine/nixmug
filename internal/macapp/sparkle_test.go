package macapp

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

const rectangleFeedURL = "https://rectangleapp.com/downloads/updates.xml"
const rectanglePublicKey = "lpt9M3PhocbZ3MZiLH+crEqRfU11kfoNzGxSqiEIdvM="
const pacoFeedURL = "https://paco-assets.kiok.jp/appcast.xml"
const pacoPublicKey = "gABUgWAiCcWXCCAkCLki6BLgiwdyDd6Xv+Y5jHySufI="

func testSparkleFeed(t *testing.T, body []byte, priv ed25519.PrivateKey) []byte {
	t.Helper()
	sig := ed25519.Sign(priv, body)
	return append(append([]byte(nil), body...), []byte("<!-- sparkle-signatures:\nedSignature: "+base64.StdEncoding.EncodeToString(sig)+"\nlength: "+strconv.Itoa(len(body))+"\n-->\n")...)
}

func TestSparkleUnsignedAppcastRequiresEnclosureSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg := sparkleFeedConfig{FeedURL: "https://example.com/downloads/updates.xml", PublicKey: base64.StdEncoding.EncodeToString(pub)}
	body := []byte(`<rss xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel><item><sparkle:version>112</sparkle:version><sparkle:shortVersionString>2.0.5</sparkle:shortVersionString><enclosure url="https://cdn.example.com/app.dmg" length="42" type="application/octet-stream" sparkle:edSignature="` + base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)) + `"/></item></channel></rss>`)
	candidate, err := sparkleCandidateFromAppcast(cfg, "2.0.5", "112", "arm64", body)
	if err != nil {
		t.Fatal(err)
	}
	if candidate.FeedSigned || candidate.FeedSignatureVerified || candidate.FeedSignatureRequired || candidate.ArchitectureFromFeed || candidate.Artifact.Verified {
		t.Fatalf("candidate overclaims trust: %+v", candidate)
	}
	cfg.RequireSignedFeed = true
	if _, err := sparkleCandidateFromAppcast(cfg, "2.0.5", "112", "arm64", body); err == nil {
		t.Fatal("required feed signature was absent but accepted")
	}
	_ = priv
}

func TestSparkleSignedFeedVerificationAndTamper(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg := sparkleFeedConfig{FeedURL: "https://example.com/updates.xml", PublicKey: base64.StdEncoding.EncodeToString(pub), RequireSignedFeed: true}
	body := []byte(`<rss xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel><item><sparkle:version>12</sparkle:version><sparkle:shortVersionString>1.0.2</sparkle:shortVersionString><sparkle:hardwareRequirements>arm64</sparkle:hardwareRequirements><enclosure url="https://example.com/releases/a.dmg" length="99" sparkle:edSignature="` + base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)) + `"/></item></channel></rss>`)
	signed := testSparkleFeed(t, body, priv)
	candidate, err := sparkleCandidateFromAppcast(cfg, "1.0.2", "12", "arm64", signed)
	if err != nil {
		t.Fatal(err)
	}
	if !candidate.FeedSigned || !candidate.FeedSignatureVerified || !candidate.FeedSignatureRequired || !candidate.ArchitectureFromFeed {
		t.Fatalf("signature metadata lost: %+v", candidate)
	}
	signed[len(body)-10] ^= 1
	if _, err := sparkleCandidateFromAppcast(cfg, "1.0.2", "12", "arm64", signed); err == nil {
		t.Fatal("tampered signed feed was accepted")
	}
	cfg.RequireSignedFeed = false
	if _, err := sparkleCandidateFromAppcast(cfg, "1.0.2", "12", "arm64", signed); err == nil {
		t.Fatal("invalid presented signature was ignored when feed signatures were optional")
	}
}

func TestSparkleRejectsAmbiguousOrUntrustedCandidates(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg := sparkleFeedConfig{FeedURL: "https://example.com/updates.xml", PublicKey: base64.StdEncoding.EncodeToString(pub)}
	good := `<item><sparkle:version>112</sparkle:version><sparkle:shortVersionString>2.0.5</sparkle:shortVersionString><enclosure url="https://cdn.example.com/app.dmg" length="42" sparkle:edSignature="` + base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)) + `"/></item>`
	wrap := func(items string) []byte {
		return []byte(`<rss xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel>` + items + `</channel></rss>`)
	}
	relative := strings.Replace(good, "https://cdn.example.com/app.dmg", "app.dmg", 1)
	if got, err := sparkleCandidateFromAppcast(cfg, "2.0.5", "112", "arm64", wrap(relative)); err != nil || got.Artifact.URL != "https://example.com/app.dmg" {
		t.Errorf("root appcast: %+v %v", got, err)
	}
	beta := strings.Replace(good, "</item>", "<sparkle:channel>beta</sparkle:channel></item>", 1)
	if _, err := sparkleCandidateFromAppcast(cfg, "2.0.5", "112", "arm64", wrap(beta+good)); err != nil {
		t.Errorf("beta release hid stable candidate: %v", err)
	}
	for _, tc := range []struct{ name, items string }{
		{"beta only", beta},
		{"two full dmgs", good + strings.Replace(good, "app.dmg", "other.dmg", 1)},
		{"hardware mismatch", strings.Replace(good, "<enclosure", `<sparkle:hardwareRequirements>x86_64</sparkle:hardwareRequirements><enclosure`, 1)},
		{"zip only", strings.Replace(good, "app.dmg", "app.zip", 1)},
		{"missing archive signature", strings.Replace(good, ` sparkle:edSignature="`+base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))+`"`, "", 1)},
		{"delta only", strings.Replace(good, `<enclosure `, `<enclosure sparkle:deltaFrom="111" `, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := sparkleCandidateFromAppcast(cfg, "2.0.5", "112", "arm64", wrap(tc.items)); err == nil {
				t.Fatal("unsafe item accepted")
			}
		})
	}
	for _, href := range []string{"http://example.com/a.dmg", "https://user@example.com/a.dmg", "https://127.0.0.1/a.dmg", "../../escape.dmg", "//evil.example/a.dmg", "a.dmg?token=x", "https://example.com/a.zip"} {
		if _, err := resolveSparkleEnclosure(cfg.FeedURL, href, 42); err == nil {
			t.Errorf("unsafe enclosure accepted: %s", href)
		}
	}
}

func TestSparkleOfficialPublicFeeds(t *testing.T) {
	if os.Getenv("NIXMUG_RUN_OFFICIAL_SPARKLE_FEEDS") != "1" {
		t.Skip("network check is opt-in")
	}
	tests := []struct {
		name, url, key, version, build string
		require                        bool
		signed                         bool
	}{
		{"Rectangle", rectangleFeedURL, rectanglePublicKey, "2.0.5", "112", false, false},
		{"Paco", pacoFeedURL, pacoPublicKey, "1.0.2", "12", true, true},
	}
	client := http.Client{Timeout: 15 * time.Second}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, tc.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("feed HTTP %s", resp.Status)
			}
			feed, err := io.ReadAll(io.LimitReader(resp.Body, maxSparkleFeedBytes+1))
			if err != nil {
				t.Fatal(err)
			}
			candidate, err := sparkleCandidateFromAppcast(sparkleFeedConfig{FeedURL: tc.url, PublicKey: tc.key, RequireSignedFeed: tc.require}, tc.version, tc.build, "arm64", feed)
			if err != nil {
				t.Fatal(err)
			}
			if candidate.FeedSigned != tc.signed || candidate.Artifact.SparkleEd25519 == "" || candidate.Artifact.Size <= 0 {
				t.Fatalf("unexpected verified feed candidate: %+v", candidate)
			}
		})
	}
}
