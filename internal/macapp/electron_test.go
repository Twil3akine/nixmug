package macapp

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

const naniAppUpdateConfig = `provider: generic
url: https://nani-desktop.kiok.jp/artifacts/
updaterCacheDirName: nani-desktop-updater
`

const naniLatestMacYML = `version: 1.1.18
files:
  - url: Nani-1.1.18-arm64-mac.zip
    sha512: /WQHSVUaPFWB5yjFRpPtR5RCad6r5kv91oOQF93O2372xJ2nR9bEp91uITGZrxkhMp96k/oGmXs/YZih1dSSkQ==
    size: 123849199
  - url: nani-1.1.18.dmg
    sha512: hNL39xAoimL/HhiQP4O0YiNdVuUWsGOnYMLa6wW0PjnDsj4K5BQONF4KceiDv5wFnkyxaNNK73GwC/1REXuxEA==
    size: 129187379
path: Nani-1.1.18-arm64-mac.zip
sha512: /WQHSVUaPFWB5yjFRpPtR5RCad6r5kv91oOQF93O2372xJ2nR9bEp91uITGZrxkhMp96k/oGmXs/YZih1dSSkQ==
releaseDate: '2026-11-20T08:01:43.035Z'
`

func TestElectronNaniConfigAndDMGMetadata(t *testing.T) {
	target, err := electronFeedTargetFromAppUpdateConfig([]byte(naniAppUpdateConfig))
	if err != nil {
		t.Fatal(err)
	}
	if target.Provider != "generic" || target.FeedURL != "https://nani-desktop.kiok.jp/artifacts/latest-mac.yml" {
		t.Fatalf("unexpected target: %+v", target)
	}
	candidate, err := electronDMGCandidateFromLatestMacYML(target.FeedURL, "1.1.18", "1.1.18", "arm64", []byte(naniLatestMacYML))
	if err != nil {
		t.Fatal(err)
	}
	if candidate.Artifact.URL != "https://nani-desktop.kiok.jp/artifacts/nani-1.1.18.dmg" || candidate.Artifact.Size != 129187379 || candidate.Artifact.SHA512 == "" {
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
	candidate, err := electronDMGCandidateFromLatestMacYML(host+"/latest-mac.yml", "1.1.18", "1", "arm64", []byte(naniLatestMacYML))
	if err != nil || candidate.Artifact.URL != host+"/nani-1.1.18.dmg" {
		t.Errorf("root DMG: %+v %v", candidate, err)
	}
	for _, invalid := range []string{"../other.dmg", "https://other.example.org/a.dmg", "dir/../a.dmg"} {
		raw := strings.Replace(naniLatestMacYML, "nani-1.1.18.dmg", invalid, 1)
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
	target, err := electronFeedTargetFromAppUpdateConfig([]byte(naniAppUpdateConfig))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct{ name, feed, version string }{
		{"version mismatch", naniLatestMacYML, "1.1.17"},
		{"duplicate DMG", strings.Replace(naniLatestMacYML, "path: Nani-1.1.18-arm64-mac.zip", "  - url: mirror.dmg\n    sha512: hNL39xAoimL/HhiQP4O0YiNdVuUWsGOnYMLa6wW0PjnDsj4K5BQONF4KceiDv5wFnkyxaNNK73GwC/1REXuxEA==\n    size: 129187379\npath: Nani-1.1.18-arm64-mac.zip", 1), "1.1.18"},
		{"missing file sha512", strings.Replace(naniLatestMacYML, "    sha512: hNL39xAoimL/HhiQP4O0YiNdVuUWsGOnYMLa6wW0PjnDsj4K5BQONF4KceiDv5wFnkyxaNNK73GwC/1REXuxEA==\n", "", 1), "1.1.18"},
		{"manifest signature unsupported", naniLatestMacYML + "signature: whatever\n", "1.1.18"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := electronDMGCandidateFromLatestMacYML(target.FeedURL, tc.version, "build", "arm64", []byte(tc.feed)); err == nil {
				t.Fatal("accepted unsafe metadata")
			}
		})
	}
	for _, ref := range []string{"https://evil.example/a.dmg", "../escape.dmg", "sub/../../../escape.dmg", "nani.dmg?token=x", "%2e%2e/escape.dmg"} {
		if _, err := resolveElectronArtifact(mustURL(t, target.FeedURL), "/artifacts/", ref); err == nil {
			t.Errorf("accepted URL %q", ref)
		}
	}
}

func TestElectronOfficialNaniMetadata(t *testing.T) {
	if os.Getenv("NIXMUG_RUN_OFFICIAL_FEED") != "1" {
		t.Skip("network check is opt-in")
	}
	target, err := electronFeedTargetFromAppUpdateConfig([]byte(naniAppUpdateConfig))
	if err != nil {
		t.Fatal(err)
	}
	client := http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(target.FeedURL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("feed status %s", resp.Status)
	}
	feed, err := io.ReadAll(io.LimitReader(resp.Body, maxElectronUpdateFeedBytes+1))
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := electronDMGCandidateFromLatestMacYML(target.FeedURL, "1.1.18", "1.1.18", "arm64", feed)
	if err != nil {
		t.Fatal(err)
	}
	if candidate.Artifact.URL != "https://nani-desktop.kiok.jp/artifacts/nani-1.1.18.dmg" {
		t.Fatalf("unexpected official candidate: %+v", candidate)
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
