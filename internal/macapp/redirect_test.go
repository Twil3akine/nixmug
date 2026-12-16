package macapp

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type redirectRoundTripper func(*http.Request) (*http.Response, error)

func (f redirectRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func redirectRequest(t *testing.T, raw string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		t.Fatal("invalid test URL")
	}
	return req
}

func redirectResponse(req *http.Request, location string) *http.Response {
	return &http.Response{StatusCode: http.StatusFound, Status: "302 Found", Header: http.Header{"Location": []string{location}}, Body: io.NopCloser(strings.NewReader("")), Request: req}
}

const kagaminaHostDMGURL = "https://github.com/Twil3akine/Kagamina/releases/download/v1.2.0/KagaminaHost-v1.2.0-arm64.dmg"

func TestCheckAppDMGRedirect(t *testing.T) {
	source := redirectRequest(t, kagaminaHostDMGURL)
	cases := []struct {
		name, target string
		via          []*http.Request
		reject       bool
	}{
		{"canonical HTTPS CDN", "https://release-assets.githubusercontent.com/path?token=secret", []*http.Request{source}, false},
		{"default port", "https://release-assets.githubusercontent.com:443/path", []*http.Request{source}, false},
		{"second hop", "https://release-assets.githubusercontent.com/path", []*http.Request{source, redirectRequest(t, "https://release-assets.githubusercontent.com/first")}, true},
		{"wrong source path", "https://release-assets.githubusercontent.com/path", []*http.Request{redirectRequest(t, "https://github.com/Twil3akine/Kagamina/releases/download/v1.2.0/other.dmg")}, true},
		{"source query", "https://release-assets.githubusercontent.com/path", []*http.Request{redirectRequest(t, kagaminaHostDMGURL+"?x=1")}, true},
		{"source userinfo", "https://release-assets.githubusercontent.com/path", []*http.Request{redirectRequest(t, "https://user@github.com/Twil3akine/Kagamina/releases/download/v1.2.0/KagaminaHost-v1.2.0-arm64.dmg")}, true},
		{"source HTTP", "https://release-assets.githubusercontent.com/path", []*http.Request{redirectRequest(t, strings.Replace(kagaminaHostDMGURL, "https:", "http:", 1))}, true},
		{"target HTTP", "http://release-assets.githubusercontent.com/path", []*http.Request{source}, true},
		{"target userinfo", "https://user@release-assets.githubusercontent.com/path", []*http.Request{source}, true},
		{"bad port", "https://release-assets.githubusercontent.com:444/path", []*http.Request{source}, true},
		{"lookalike", "https://release-assets.githubusercontent.com.evil.test/path", []*http.Request{source}, true},
		{"unrelated", "https://example.com/path", []*http.Request{source}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkAppDMGRedirect(kagaminaHostDMGURL, redirectRequest(t, tc.target), tc.via)
			if (err != nil) != tc.reject {
				t.Fatalf("rejected=%v, want %v", err != nil, tc.reject)
			}
		})
	}
}

func TestDownloadAppDMGRedirectPreservesVerificationAndRedactsFailure(t *testing.T) {
	payload := []byte("synthetic dmg fixture")
	sum := sha256.Sum256(payload)
	seen := 0
	transport := redirectRoundTripper(func(req *http.Request) (*http.Response, error) {
		seen++
		if seen == 1 {
			return redirectResponse(req, "https://release-assets.githubusercontent.com/path?token=SIGNED-SECRET"), nil
		}
		if req.URL.Hostname() != githubReleaseAssetsHost {
			return nil, io.ErrUnexpectedEOF
		}
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(payload))), Request: req}, nil
	})
	oldFactory, oldValidator := appSourceClientFactory, appSourceURLValidator
	appSourceURLValidator = validateAppSourceURL
	appSourceClientFactory = func() *http.Client { return &http.Client{CheckRedirect: checkAppSourceRedirect, Transport: transport} }
	defer func() { appSourceClientFactory, appSourceURLValidator = oldFactory, oldValidator }()
	path := filepath.Join(t.TempDir(), "verified.dmg")
	d := Distribution{Name: "kagamina-host", BundleName: "KagaminaHost.app", Version: "1.2.0", DMGURL: kagaminaHostDMGURL, DMGSize: int64(len(payload)), DMGSHA256: hex.EncodeToString(sum[:]), BundleID: "org.kagamina.host", BundleVersion: "1.2.0", BundleBuild: "3", Architectures: []string{"arm64"}, MinimumOS: "14.0", AdHocSignature: true}
	if err := downloadAppDMG(path, d); err != nil {
		t.Fatal("approved redirect failed")
	}
	if seen != 2 {
		t.Fatalf("request count=%d", seen)
	}
	if err := verifyDMGIdentity(path, d); err != nil {
		t.Fatalf("payload verification: %v", err)
	}
	if d.DMGURL != kagaminaHostDMGURL {
		t.Fatal("canonical source changed")
	}

	seen = 0
	transport = redirectRoundTripper(func(req *http.Request) (*http.Response, error) {
		seen++
		if seen == 1 {
			return redirectResponse(req, "https://release-assets.githubusercontent.com/path?token=SIGNED-SECRET"), nil
		}
		return redirectResponse(req, "https://127.0.0.1/path?token=SIGNED-SECRET"), nil
	})
	appSourceClientFactory = func() *http.Client { return &http.Client{CheckRedirect: checkAppSourceRedirect, Transport: transport} }
	bad := filepath.Join(t.TempDir(), "rejected.dmg")
	err := downloadAppDMG(bad, d)
	if err == nil || strings.Contains(err.Error(), "SIGNED-SECRET") {
		t.Fatal("redirect failure missing or leaked signed URL")
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatal("failed transfer left a file")
	}
}
