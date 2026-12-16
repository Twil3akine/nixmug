package macapp

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
)

const maxSparkleFeedBytes = 2 << 20
const sparkleXMLNamespace = "http://www.andymatuschak.org/xml-namespaces/sparkle"

// sparkleFeedConfig must come from an already code-signature-verified app
// bundle's Info.plist. Its key and signed-feed policy are trust inputs, never
// read from the feed itself.
type sparkleFeedConfig struct {
	FeedURL           string
	PublicKey         string
	RequireSignedFeed bool
}

// sparkleCandidate exposes which parts of the feed were authenticated. The
// enclosure signature is only a claim until the downloaded DMG is verified.
type sparkleCandidate struct {
	Artifact              appFeedCandidate
	FeedSigned            bool
	FeedSignatureVerified bool
	FeedSignatureRequired bool
	ArchitectureFromFeed  bool
}

// sparkleCandidateFromAppcast selects exactly one full DMG matching the
// already observed bundle version/build and requested architecture. The caller
// must verify the resulting DMG signature and compare its extracted app with
// the updated on-disk bundle before adopting it.
func sparkleCandidateFromAppcast(cfg sparkleFeedConfig, version, build, arch string, raw []byte) (sparkleCandidate, error) {
	if len(raw) == 0 || len(raw) > maxSparkleFeedBytes {
		return sparkleCandidate{}, errors.New("Sparkle feed size is outside the allowed range")
	}
	if version == "" || build == "" || arch != "arm64" {
		return sparkleCandidate{}, errors.New("expected app version/build and arm64 are required")
	}
	feedURL, err := url.Parse(cfg.FeedURL)
	if err != nil || validateAppSourceURL(cfg.FeedURL) != nil || path.Ext(feedURL.Path) != ".xml" {
		return sparkleCandidate{}, errors.New("known Sparkle feed URL is invalid")
	}
	key, err := base64.StdEncoding.DecodeString(cfg.PublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return sparkleCandidate{}, errors.New("trusted Sparkle public key is invalid")
	}
	content, feedSigned, err := extractAndVerifySparkleFeed(raw, ed25519.PublicKey(key), cfg.RequireSignedFeed)
	if err != nil {
		return sparkleCandidate{}, err
	}
	if bytes.Contains(bytes.ToUpper(content), []byte("<!DOCTYPE")) {
		return sparkleCandidate{}, errors.New("XML document type declarations are unsupported")
	}
	rss, err := parseSparkleRSS(content)
	if err != nil {
		return sparkleCandidate{}, err
	}
	var matches []appFeedCandidate
	archKnown := false
	for _, item := range rss.Channel.Items {
		if item.Version != build || item.ShortVersion != version || (item.Channel != "" && item.Channel != "stable") {
			continue
		}
		if item.Hardware != "" {
			if !containsSparkleArch(item.Hardware, arch) {
				continue
			}
			archKnown = true
		}
		for _, enclosure := range item.Enclosures {
			if enclosure.DeltaFrom != "" || path.Ext(enclosure.URL) != ".dmg" {
				continue
			}
			if enclosure.Signature == "" {
				return sparkleCandidate{}, errors.New("matching full DMG has no Sparkle Ed25519 signature")
			}
			sig, e := base64.StdEncoding.DecodeString(enclosure.Signature)
			if e != nil || len(sig) != ed25519.SignatureSize {
				return sparkleCandidate{}, errors.New("DMG enclosure signature has invalid format")
			}
			candidateURL, e := resolveSparkleEnclosure(cfg.FeedURL, enclosure.URL, enclosure.Size)
			if e != nil {
				return sparkleCandidate{}, e
			}
			matches = append(matches, appFeedCandidate{URL: candidateURL, Size: enclosure.Size, SparklePublicKey: cfg.PublicKey, SparkleEd25519: enclosure.Signature})
		}
	}
	if len(matches) != 1 {
		return sparkleCandidate{}, fmt.Errorf("exactly one matching full DMG is required; found %d", len(matches))
	}
	return sparkleCandidate{Artifact: matches[0], FeedSigned: feedSigned, FeedSignatureVerified: feedSigned, FeedSignatureRequired: cfg.RequireSignedFeed, ArchitectureFromFeed: archKnown}, nil
}

type sparkleRSS struct {
	XMLName xml.Name `xml:"rss"`
	Channel struct {
		Items []struct {
			Version      string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle version"`
			ShortVersion string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle shortVersionString"`
			Channel      string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle channel"`
			Hardware     string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle hardwareRequirements"`
			Enclosures   []struct {
				URL       string `xml:"url,attr"`
				Size      int64  `xml:"length,attr"`
				Signature string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle edSignature,attr"`
				DeltaFrom string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle deltaFrom,attr"`
			} `xml:"enclosure"`
		} `xml:"item"`
	} `xml:"channel"`
}

func parseSparkleRSS(content []byte) (sparkleRSS, error) {
	var rss sparkleRSS
	dec := xml.NewDecoder(bytes.NewReader(content))
	dec.Strict = true
	if err := dec.Decode(&rss); err != nil || rss.XMLName.Local != "rss" {
		return rss, errors.New("Sparkle RSS XML is malformed or unsupported")
	}
	for {
		tok, err := dec.Token()
		if err == nil {
			switch t := tok.(type) {
			case xml.CharData:
				if strings.TrimSpace(string(t)) != "" {
					return rss, errors.New("unexpected data after RSS root")
				}
			case xml.Comment:
			default:
				return rss, errors.New("unexpected XML after RSS root")
			}
			continue
		}
		if err.Error() == "EOF" {
			break
		}
		return rss, errors.New("Sparkle RSS trailing data is malformed")
	}
	return rss, nil
}

func containsSparkleArch(requirements, arch string) bool {
	for _, part := range strings.FieldsFunc(requirements, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if part == arch {
			return true
		}
	}
	return false
}

func resolveSparkleEnclosure(feedURL, href string, size int64) (string, error) {
	if href == "" || size <= 0 {
		return "", errors.New("Sparkle enclosure URL or length is invalid")
	}
	feed, _ := url.Parse(feedURL)
	ref, err := url.Parse(href)
	if err != nil || ref.User != nil || ref.RawQuery != "" || ref.Fragment != "" || ref.Opaque != "" {
		return "", errors.New("Sparkle enclosure URL is ambiguous")
	}
	if ref.Scheme == "" && ref.Host == "" {
		for _, segment := range strings.Split(ref.Path, "/") {
			if segment == ".." || segment == "." {
				return "", errors.New("relative enclosure path traversal is rejected")
			}
		}
	}
	u := feed.ResolveReference(ref)
	if u.Scheme != "https" || u.RawPath != "" || u.User != nil || path.Ext(u.Path) != ".dmg" || validateAppSourceURL(u.String()) != nil {
		return "", errors.New("enclosure is not a validated public HTTPS DMG URL")
	}
	dir, _ := path.Split(feed.Path)
	if ref.Scheme == "" && (u.Host != feed.Host || !strings.HasPrefix(u.Path, dir)) {
		return "", errors.New("relative enclosure must stay under the appcast directory")
	}
	return u.String(), nil
}

func extractAndVerifySparkleFeed(raw []byte, key ed25519.PublicKey, required bool) ([]byte, bool, error) {
	const prefix = "<!-- sparkle-signatures:\n"
	count := bytes.Count(raw, []byte(prefix))
	if count == 0 {
		if required {
			return nil, false, errors.New("signed appcast is required but the signature block is missing")
		}
		return raw, false, nil
	}
	if count != 1 {
		return nil, false, errors.New("multiple Sparkle feed signature blocks are ambiguous")
	}
	start := bytes.Index(raw, []byte(prefix))
	endRel := bytes.Index(raw[start+len(prefix):], []byte("-->"))
	if endRel < 0 {
		return nil, false, errors.New("Sparkle feed signature block is unterminated")
	}
	end := start + len(prefix) + endRel
	if end+3 != len(raw)-1 || raw[len(raw)-1] != '\n' {
		return nil, false, errors.New("unexpected bytes after Sparkle signature block")
	}
	var signatureText, lengthText string
	for _, line := range strings.Split(string(raw[start+len(prefix):end]), "\n") {
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			return nil, false, errors.New("invalid Sparkle feed signature field")
		}
		v = strings.TrimSpace(v)
		switch k {
		case "edSignature":
			if signatureText != "" {
				return nil, false, errors.New("duplicate feed signature")
			}
			signatureText = v
		case "length":
			if lengthText != "" {
				return nil, false, errors.New("duplicate signed length")
			}
			lengthText = v
		default:
			return nil, false, fmt.Errorf("unsupported feed signature field %q", k)
		}
	}
	length, err := strconv.ParseInt(lengthText, 10, 64)
	if err != nil || length != int64(start) {
		return nil, false, errors.New("Sparkle feed signed byte length does not match")
	}
	sig, err := base64.StdEncoding.DecodeString(signatureText)
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(key, raw[:start], sig) {
		return nil, false, errors.New("Sparkle appcast signature verification failed")
	}
	return raw[:start], true, nil
}
