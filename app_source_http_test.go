package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestValidateAppSourceURLAcceptsPublicCanonicalHTTPS(t *testing.T) {
	for _, raw := range []string{
		"https://example.com/archive.dmg",
		"https://example.com:443/archive.dmg",
		"https://github.com/rxhanson/Rectangle/releases/download/v2.0.5/Rectangle2.0.5.dmg",
		"https://[2606:4700:4700::1111]/source.dmg",
		"https://8.8.8.8/source.dmg",
	} {
		if err := validateAppSourceURL(raw); err != nil {
			t.Errorf("validate %q: %v", raw, err)
		}
	}
}

func TestValidateAppSourceURLRejectsAmbiguousOrUnsafeInputs(t *testing.T) {
	for _, raw := range []string{
		"http://example.com/file.dmg",
		"https://user:password@example.com/file.dmg",
		"https://example.com/file.dmg?token=secret",
		"https://example.com/file.dmg?",
		"https://example.com/file.dmg#frag",
		"https://example.com:444/file.dmg",
		"https://example.com:0443/file.dmg",
		"https://example.com./file.dmg",
		"https://EXAMPLE.com/file.dmg",
		"https://example.com\\@127.0.0.1/file.dmg",
		"https://localhost/file.dmg",
		"https://printer.local/file.dmg",
		"https://metadata.google.internal/latest",
		"https://singlelabel/file.dmg",
		"https://example.123/file.dmg",
		"https://127.0.0.1/file.dmg",
		"https://169.254.169.254/latest/meta-data",
		"https://[::1]/file.dmg",
		"https://[fe80::1%25en0]/file.dmg",
	} {
		if err := validateAppSourceURL(raw); err == nil {
			t.Errorf("unsafe URL accepted: %q", raw)
		}
	}
}

func TestAppSourceRedirectAllowsPublicSignedCDNQuery(t *testing.T) {
	original, _ := http.NewRequest(http.MethodHead, "https://github.com/rxhanson/Rectangle/releases/download/v2.0.5/Rectangle2.0.5.dmg", nil)
	target, _ := http.NewRequest(http.MethodHead, "https://release-assets.githubusercontent.com/asset.dmg?token=SIGNED-SECRET", nil)
	if err := checkAppSourceRedirect(target, []*http.Request{original}); err != nil {
		t.Fatalf("public signed CDN redirect rejected: %v", err)
	}
}

func TestAppSourceRedirectRejectsUnsafeURLAndLoops(t *testing.T) {
	original, _ := http.NewRequest(http.MethodGet, "https://example.com/file", nil)
	for _, raw := range []string{
		"http://release-assets.githubusercontent.com/file",
		"https://release-assets.githubusercontent.com.evil.example/file",
		"https://user@release-assets.githubusercontent.com/file",
		"https://release-assets.githubusercontent.com:444/file",
		"https://127.0.0.1/file",
		"https://[::1]/file",
		"https://release-assets.githubusercontent.com/file#fragment",
	} {
		target, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkAppSourceRedirect(target, []*http.Request{original}); err == nil {
			t.Errorf("unsafe redirect accepted: %q", raw)
		}
	}
	target, _ := http.NewRequest(http.MethodGet, original.URL.String(), nil)
	if err := checkAppSourceRedirect(target, []*http.Request{original}); err == nil {
		t.Fatal("redirect loop accepted")
	}
	if err := checkAppSourceRedirect(original, []*http.Request{original, original, original, original, original}); err == nil {
		t.Fatal("redirect limit exceeded")
	}
}

func TestAppSourceIPPolicyRejectsSpecialAndPrivateRanges(t *testing.T) {
	for _, value := range []string{
		"0.1.2.3", "10.0.0.1", "100.64.0.1", "127.0.0.1", "169.254.1.1",
		"172.16.0.1", "192.0.0.1", "192.0.2.1", "192.168.1.1", "198.18.0.1",
		"198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::", "::1", "::ffff:127.0.0.1", "64:ff9b::a00:1", "100::1", "2001:db8::1",
		"2002::1", "fc00::1", "fe80::1", "ff02::1", "3fff::1", "5f00::1",
	} {
		ip := netip.MustParseAddr(value)
		if isPublicAppSourceIP(ip) {
			t.Errorf("non-public IP accepted: %s", ip)
		}
	}
	for _, value := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111", "2001:4860:4860::8888"} {
		if !isPublicAppSourceIP(netip.MustParseAddr(value)) {
			t.Errorf("public IP rejected: %s", value)
		}
	}
}

type appSourceTestConn struct{}

func (appSourceTestConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (appSourceTestConn) Write(p []byte) (int, error)      { return len(p), nil }
func (appSourceTestConn) Close() error                     { return nil }
func (appSourceTestConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (appSourceTestConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (appSourceTestConn) SetDeadline(time.Time) error      { return nil }
func (appSourceTestConn) SetReadDeadline(time.Time) error  { return nil }
func (appSourceTestConn) SetWriteDeadline(time.Time) error { return nil }

func TestDialUsesOnlyTheValidatedDNSAddress(t *testing.T) {
	oldLookup, oldDial := appSourceLookupIP, appSourceDialIP
	defer func() { appSourceLookupIP, appSourceDialIP = oldLookup, oldDial }()
	var dialed []string
	appSourceLookupIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("1.1.1.1")}, nil
	}
	appSourceDialIP = func(_ context.Context, network, address string) (net.Conn, error) {
		dialed = append(dialed, network+" "+address)
		return appSourceTestConn{}, nil
	}
	conn, err := dialPublicAppSource(context.Background(), "tcp", "downloads.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if len(dialed) != 1 || dialed[0] != "tcp 8.8.8.8:443" {
		t.Fatalf("dialed unchecked address: %v", dialed)
	}
}

func TestDialRejectsMixedPublicAndPrivateDNSAnswersWithoutConnecting(t *testing.T) {
	oldLookup, oldDial := appSourceLookupIP, appSourceDialIP
	defer func() { appSourceLookupIP, appSourceDialIP = oldLookup, oldDial }()
	dials := 0
	appSourceLookupIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("10.0.0.4")}, nil
	}
	appSourceDialIP = func(context.Context, string, string) (net.Conn, error) {
		dials++
		return nil, errors.New("unexpected dial")
	}
	if _, err := dialPublicAppSource(context.Background(), "tcp", "mixed.example.com:443"); err == nil {
		t.Fatal("mixed DNS response accepted")
	}
	if dials != 0 {
		t.Fatalf("connected before validating all answers: %d", dials)
	}
}

func TestNewAppSourceHTTPClientDisablesProxiesAndKeepsBoundedPolicy(t *testing.T) {
	client := newAppSourceHTTPClient()
	if client.Timeout <= 0 || client.Timeout > 5*time.Minute {
		t.Fatalf("timeout=%s", client.Timeout)
	}
	guard, ok := client.Transport.(appSourceValidatingRoundTripper)
	if !ok {
		t.Fatal("request URL validation is missing")
	}
	transport, ok := guard.base.(*http.Transport)
	if !ok || transport.Proxy != nil || transport.DialContext == nil || transport.TLSClientConfig != nil {
		t.Fatal("transport proxy, dial, or TLS defaults are unsafe")
	}
	if client.CheckRedirect == nil {
		t.Fatal("redirect policy is missing")
	}
	redirectURL, err := url.Parse("https://user@release-assets.githubusercontent.com/file?token=SIGNED-SECRET")
	if err != nil {
		t.Fatal(err)
	}
	redirectErr := client.CheckRedirect(&http.Request{URL: redirectURL}, nil)
	if redirectErr == nil || strings.Contains(redirectErr.Error(), "SIGNED-SECRET") {
		t.Fatal("redirect error missing or leaked signed query")
	}
}

func TestRequestTransportRejectsCredentialAndQueryOnStoredSource(t *testing.T) {
	called := false
	guard := appSourceValidatingRoundTripper{base: appSourceRoundTripperFunc(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("should not reach base")
	})}
	for _, raw := range []string{"https://user:pass@example.com/file", "https://example.com/file?token=secret", "http://example.com/file"} {
		req, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := guard.RoundTrip(req); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("unsafe initial request accepted or leaked query: %q", raw)
		}
	}
	if called {
		t.Fatal("invalid URL reached base RoundTripper")
	}
}

type appSourceRoundTripperFunc func(*http.Request) (*http.Response, error)

func (f appSourceRoundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestRequestTransportAllowsSignedQueryOnlyOnRedirect(t *testing.T) {
	guard := appSourceValidatingRoundTripper{base: appSourceRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.RawQuery != "token=SIGNED-SECRET" {
			t.Fatalf("query=%q", req.URL.RawQuery)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Request: req}, nil
	})}
	redirectURL, _ := url.Parse("https://release-assets.githubusercontent.com/asset.dmg?token=SIGNED-SECRET")
	redirectReq := &http.Request{URL: redirectURL, Response: &http.Response{StatusCode: http.StatusFound}}
	if _, err := guard.RoundTrip(redirectReq); err != nil {
		t.Fatalf("signed redirect rejected: %v", err)
	}
}
