package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha512"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"strconv"
	"strings"
)

const maxOfficialFeedBytes = 2 << 20

// appFeedCandidate is a feed-derived download hint. It is never a verified
// distribution: SHA256 is populated only after downloading and hashing bytes.
type appFeedCandidate struct {
	URL              string
	Size             int64
	SHA512           string
	SparklePublicKey string
	SparkleEd25519   string
	SHA256           string
	Verified         bool
}

func appFeedCandidateFromOfficialFeed(d appDistribution, version, build, arch string, feed []byte) (appFeedCandidate, error) {
	if len(feed) == 0 || len(feed) > maxOfficialFeedBytes {
		return appFeedCandidate{}, errors.New("feed exceeds the size limit")
	}
	if err := d.validate(); err != nil {
		return appFeedCandidate{}, fmt.Errorf("invalid catalog definition: %w", err)
	}
	if version == "" || build == "" || version != d.BundleVersion || build != d.BundleBuild || arch == "" || !containsString(d.Architectures, arch) {
		return appFeedCandidate{}, errors.New("requested version/build/architecture does not match the catalog definition")
	}
	switch d.Name {
	case "paco":
		return pacoCandidate(d, version, build, arch, feed)
	case "nani":
		return naniCandidate(d, version, build, arch, feed)
	default:
		return appFeedCandidate{}, errors.New("unsupported official feed")
	}
}

func containsString(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}

func pacoCandidate(d appDistribution, version, build, arch string, raw []byte) (appFeedCandidate, error) {
	const prefix = "<!-- sparkle-signatures:\n"
	start := bytes.LastIndex(raw, []byte(prefix))
	if start < 0 {
		return appFeedCandidate{}, errors.New("Sparkle signature block is missing")
	}
	endRel := bytes.Index(raw[start+len(prefix):], []byte("-->"))
	if endRel < 0 {
		return appFeedCandidate{}, errors.New("Sparkle signature block is not terminated")
	}
	end := start + len(prefix) + endRel
	if end+3 != len(raw)-1 || raw[len(raw)-1] != '\n' {
		return appFeedCandidate{}, errors.New("rejected trailing data after the signature block")
	}
	var sig64, declared string
	for _, line := range strings.Split(string(raw[start+len(prefix):end]), "\n") {
		if strings.HasPrefix(line, "edSignature:") {
			if sig64 != "" {
				return appFeedCandidate{}, errors.New("duplicate signature field")
			}
			sig64 = strings.TrimSpace(strings.TrimPrefix(line, "edSignature:"))
		}
		if strings.HasPrefix(line, "length:") {
			if declared != "" {
				return appFeedCandidate{}, errors.New("duplicate length field")
			}
			declared = strings.TrimSpace(strings.TrimPrefix(line, "length:"))
		}
	}
	length, err := strconv.ParseInt(declared, 10, 64)
	if err != nil || length != int64(start) {
		return appFeedCandidate{}, errors.New("signed byte length does not match")
	}
	sig, err := base64.StdEncoding.DecodeString(sig64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return appFeedCandidate{}, errors.New("invalid feed signature format")
	}
	key, err := base64.StdEncoding.DecodeString(d.SparklePublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return appFeedCandidate{}, errors.New("invalid catalog public key")
	}
	if !ed25519.Verify(key, raw[:start], sig) {
		return appFeedCandidate{}, errors.New("could not verify the appcast signature")
	}
	var rss struct {
		XMLName xml.Name `xml:"rss"`
		Channel struct {
			Items []struct {
				Version      string `xml:"version"`
				ShortVersion string `xml:"shortVersionString"`
				Hardware     string `xml:"hardwareRequirements"`
				Enclosure    struct {
					URL       string `xml:"url,attr"`
					Size      int64  `xml:"length,attr"`
					Signature string `xml:"edSignature,attr"`
				} `xml:"enclosure"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	dec := xml.NewDecoder(bytes.NewReader(raw[:start]))
	dec.Strict = true
	if err := dec.Decode(&rss); err != nil || rss.XMLName.Local != "rss" {
		return appFeedCandidate{}, errors.New("could not parse signed appcast XML")
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return appFeedCandidate{}, errors.New("could not parse the end of the signed appcast")
		}
		switch tok.(type) {
		case xml.CharData, xml.Comment:
			if strings.TrimSpace(stringToken(tok)) != "" {
				return appFeedCandidate{}, errors.New("data follows the appcast XML root")
			}
		default:
			return appFeedCandidate{}, errors.New("elements follow the appcast XML root")
		}
	}
	var matches []appFeedCandidate
	for _, item := range rss.Channel.Items {
		if item.Version != build || item.ShortVersion != version || item.Hardware != arch {
			continue
		}
		c, err := candidateURL(d, item.Enclosure.URL, item.Enclosure.Size)
		if err != nil {
			return appFeedCandidate{}, err
		}
		if item.Enclosure.Signature == "" {
			return appFeedCandidate{}, errors.New("DMG enclosure signature is missing")
		}
		decoded, e := base64.StdEncoding.DecodeString(item.Enclosure.Signature)
		if e != nil || len(decoded) != ed25519.SignatureSize {
			return appFeedCandidate{}, errors.New("invalid DMG enclosure signature format")
		}
		c.SparkleEd25519 = item.Enclosure.Signature
		c.SparklePublicKey = d.SparklePublicKey
		matches = append(matches, c)
	}
	if len(matches) != 1 {
		return appFeedCandidate{}, fmt.Errorf("expected exactly one matching signed DMG, found %d", len(matches))
	}
	return matches[0], nil
}

func stringToken(token xml.Token) string {
	if data, ok := token.(xml.CharData); ok {
		return string(data)
	}
	return ""
}

func candidateURL(d appDistribution, href string, size int64) (appFeedCandidate, error) {
	if size <= 0 || href == "" {
		return appFeedCandidate{}, errors.New("invalid official feed URL or size")
	}
	base, _ := url.Parse(d.DMGURL)
	ref, err := url.Parse(href)
	if err != nil {
		return appFeedCandidate{}, errors.New("could not parse the feed URL")
	}
	u := base.ResolveReference(ref)
	if u.Scheme != "https" || u.Host != base.Host || u.User != nil || u.RawQuery != "" || u.Fragment != "" || path.Ext(u.Path) != ".dmg" {
		return appFeedCandidate{}, errors.New("not a DMG URL from the official distribution host")
	}
	return appFeedCandidate{URL: u.String(), Size: size}, nil
}

// Nani's electron-updater YAML is parsed as the small generated subset used by
// latest-mac.yml; fields outside files are ignored and never used as DMG hashes.
func naniCandidate(d appDistribution, version, build, arch string, raw []byte) (appFeedCandidate, error) {
	if arch != "arm64" {
		return appFeedCandidate{}, errors.New("Nani feed supports arm64 only")
	}
	text := string(raw)
	if !strings.HasPrefix(text, "version: "+version+"\n") {
		return appFeedCandidate{}, errors.New("Nani feed version does not match the requested version")
	}
	lines := strings.Split(text, "\n")
	filesCount := 0
	var records []struct {
		url, hash string
		size      int64
	}
	for i, line := range lines {
		if line == "files:" {
			filesCount++
			j := i + 1
			for ; j < len(lines) && strings.HasPrefix(lines[j], "  "); j++ {
				if !strings.HasPrefix(lines[j], "  - url: ") {
					continue
				}
				r := struct {
					url, hash string
					size      int64
				}{url: strings.TrimPrefix(lines[j], "  - url: ")}
				for k := j + 1; k < j+4 && k < len(lines) && strings.HasPrefix(lines[k], "    "); k++ {
					if strings.HasPrefix(lines[k], "    sha512: ") {
						r.hash = strings.TrimPrefix(lines[k], "    sha512: ")
					}
					if strings.HasPrefix(lines[k], "    size: ") {
						n, e := strconv.ParseInt(strings.TrimPrefix(lines[k], "    size: "), 10, 64)
						if e != nil {
							return appFeedCandidate{}, errors.New("invalid Nani DMG size")
						}
						r.size = n
					}
				}
				records = append(records, r)
			}
			if j < len(lines) && strings.HasPrefix(lines[j], " ") {
				return appFeedCandidate{}, errors.New("unsupported Nani files YAML structure")
			}
		}
	}
	if filesCount != 1 {
		return appFeedCandidate{}, errors.New("expected exactly one files entry in the Nani feed")
	}
	_ = build // latest-mac.yml carries no build identifier; caller's catalog pins it.
	var matches []appFeedCandidate
	// Parse file records by their explicit url/hash/size grouping.
	for _, r := range records {
		if path.Ext(r.url) != ".dmg" {
			continue
		}
		decoded, e := base64.StdEncoding.DecodeString(r.hash)
		if e != nil || len(decoded) != sha512.Size {
			return appFeedCandidate{}, errors.New("invalid Nani DMG SHA-512 format")
		}
		c, e := candidateURL(d, r.url, r.size)
		if e != nil {
			return appFeedCandidate{}, e
		}
		c.SHA512 = r.hash
		matches = append(matches, c)
	}
	if len(matches) != 1 {
		return appFeedCandidate{}, fmt.Errorf("expected exactly one matching Nani DMG, found %d", len(matches))
	}
	return matches[0], nil
}
