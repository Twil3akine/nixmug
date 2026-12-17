package macapp

import (
	"net/url"
	"strings"
	"testing"
)

const sketchAppUpdateConfig = `provider: generic
url: https://updates.example.org/artifacts/
updaterCacheDirName: sketch-desktop-updater
`

const sketchLatestMacYML = `version: 1.1.18
files:
  - url: Sketch-1.1.18-arm64-mac.zip
    sha512: AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyAhIiMkJSYnKCkqKywtLi8wMTIzNDU2Nzg5Ojs8PT4/QA==
    size: 3072
  - url: sketch-1.1.18.dmg
    sha512: AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8gISIjJCUmJygpKissLS4vMDEyMzQ1Njc4OTo7PD0+Pw==
    size: 4096
path: Sketch-1.1.18-arm64-mac.zip
sha512: AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyAhIiMkJSYnKCkqKywtLi8wMTIzNDU2Nzg5Ojs8PT4/QA==
releaseDate: '2025-01-01T00:00:00Z'
`

func TestElectronSketchConfigAndDMGMetadata(t *testing.T) {
	target, err := electronFeedTargetFromAppUpdateConfig([]byte(sketchAppUpdateConfig))
	if err != nil {
		t.Fatal(err)
	}
	if target.Provider != "generic" || target.FeedURL != "https://updates.example.org/artifacts/latest-mac.yml" {
		t.Fatalf("unexpected target: %+v", target)
	}
	candidate, err := electronDMGCandidateFromLatestMacYML(target.FeedURL, "1.1.18", "1.1.18", "arm64", []byte(sketchLatestMacYML))
	if err != nil {
		t.Fatal(err)
	}
	if candidate.Artifact.URL != "https://updates.example.org/artifacts/sketch-1.1.18.dmg" || candidate.Artifact.Size != 4096 || candidate.Artifact.SHA512 == "" {
		t.Fatalf("unexpected DMG: %+v", candidate)
	}
	if candidate.BuildFromManifest || candidate.ArchitectureFromManifest || candidate.Artifact.Verified || candidate.Artifact.SHA256 != "" {
		t.Fatalf("candidate overclaims verification: %+v", candidate)
	}
}

func TestElectronRootFeed(t *testing.T) {
	const host = "https://updates.example.org"
	for _, base := range []string{host, host + "/"} {
		target, err := electronFeedTargetFromAppUpdateConfig([]byte("provider: generic\nurl: " + base + "\n"))
		if err != nil || target.FeedURL != host+"/latest-mac.yml" {
			t.Errorf("root feed %q: %+v %v", base, target, err)
		}
	}
	candidate, err := electronDMGCandidateFromLatestMacYML(host+"/latest-mac.yml", "1.1.18", "1", "arm64", []byte(sketchLatestMacYML))
	if err != nil || candidate.Artifact.URL != host+"/sketch-1.1.18.dmg" {
		t.Errorf("root DMG: %+v %v", candidate, err)
	}
	for _, invalid := range []string{"../other.dmg", "https://other.example.org/a.dmg", "dir/../a.dmg"} {
		raw := strings.Replace(sketchLatestMacYML, "sketch-1.1.18.dmg", invalid, 1)
		if _, err := electronDMGCandidateFromLatestMacYML(host+"/latest-mac.yml", "1.1.18", "1", "arm64", []byte(raw)); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
}

func TestElectronRejectsUnsafeUpdateConfig(t *testing.T) {
	bad := []string{
		"provider: github\nowner: example\nrepo: app\n",
		"provider: generic\nurl: http://updates.example/app/\n",
		"provider: generic\nurl: https://user:pass@updates.example/app/\n",
		"provider: generic\nurl: https://updates.example/app/\nupdateManifestPublicKey: AAAAAA==\n",
		"provider: generic\nurl: https://updates.example/app/\nchannel: beta\n",
		"provider: generic\nprovider: generic\nurl: https://updates.example/app/\n",
		"provider: generic\nurl: https://updates.example/app/\nrequestHeaders:\n  Authorization: secret\n",
	}
	for _, sample := range bad {
		if _, err := electronFeedTargetFromAppUpdateConfig([]byte(sample)); err == nil {
			t.Errorf("accepted config %q", sample)
		}
	}
}

func TestElectronRejectsAmbiguousTamperedOrWrongDMGMetadata(t *testing.T) {
	target, err := electronFeedTargetFromAppUpdateConfig([]byte(sketchAppUpdateConfig))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct{ name, feed, version string }{
		{"version mismatch", sketchLatestMacYML, "1.1.17"},
		{"duplicate DMG", strings.Replace(sketchLatestMacYML, "path: Sketch-1.1.18-arm64-mac.zip", "  - url: mirror.dmg\n    sha512: AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8gISIjJCUmJygpKissLS4vMDEyMzQ1Njc4OTo7PD0+Pw==\n    size: 4096\npath: Sketch-1.1.18-arm64-mac.zip", 1), "1.1.18"},
		{"missing file sha512", strings.Replace(sketchLatestMacYML, "    sha512: AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8gISIjJCUmJygpKissLS4vMDEyMzQ1Njc4OTo7PD0+Pw==\n", "", 1), "1.1.18"},
		{"manifest signature unsupported", sketchLatestMacYML + "signature: whatever\n", "1.1.18"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := electronDMGCandidateFromLatestMacYML(target.FeedURL, tc.version, "build", "arm64", []byte(tc.feed)); err == nil {
				t.Fatal("accepted unsafe metadata")
			}
		})
	}
	for _, ref := range []string{"https://evil.example/a.dmg", "../escape.dmg", "sub/../../../escape.dmg", "sketch.dmg?token=x", "%2e%2e/escape.dmg"} {
		if _, err := resolveElectronArtifact(mustURL(t, target.FeedURL), "/artifacts/", ref); err == nil {
			t.Errorf("accepted URL %q", ref)
		}
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
