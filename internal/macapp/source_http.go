package macapp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	appSourceTimeout      = 5 * time.Minute
	appSourceMaxRedirects = 5
)

// These indirections let offline tests prove that DNS answers are pinned to
// the address that was checked before the TCP connection is opened.
var appSourceLookupIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

var appSourceDialIP = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext

var appSourceDeniedPrefixes = parseAppSourceDeniedPrefixes()

func parseAppSourceDeniedPrefixes() []netip.Prefix {
	raw := []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "255.255.255.255/32",
		"64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "100:0:0:1::/64", "2001::/23",
		"2001:2::/48", "2001:db8::/32", "2002::/16", "3fff::/20", "5f00::/16",
	}
	prefixes := make([]netip.Prefix, 0, len(raw))
	for _, value := range raw {
		prefixes = append(prefixes, netip.MustParsePrefix(value))
	}
	return prefixes
}

// validateAppSourceURL validates the canonical, query-free HTTPS URL stored in
// an app source definition. Temporary redirect query tokens are never stored.
func validateAppSourceURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return errors.New("could not parse the distribution URL")
	}
	if err := validateAppSourceURLParts(u, false); err != nil {
		return err
	}
	return nil
}

func validateAppSourceRedirectURL(u *url.URL) error {
	return validateAppSourceURLParts(u, true)
}

func validateAppSourceURLParts(u *url.URL, allowQuery bool) error {
	if u == nil || u.Scheme != "https" || u.Opaque != "" || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawFragment != "" {
		return errors.New("only public HTTPS URLs are allowed")
	}
	if !allowQuery && (u.RawQuery != "" || u.ForceQuery) {
		return errors.New("saved distribution URLs cannot include a query")
	}
	host := u.Hostname()
	if err := validateAppSourceHost(host); err != nil {
		return err
	}
	port := u.Port()
	if port != "" && port != "443" {
		return errors.New("HTTPS is allowed only on port 443")
	}
	authority := host
	if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	if port != "" {
		authority += ":443"
	}
	if u.Host != authority {
		return errors.New("ambiguous URL authority")
	}
	return nil
}

func validateAppSourceHost(host string) error {
	if host == "" || strings.ContainsAny(host, "%\\\x00\r\n\t ") || host != strings.ToLower(host) || strings.HasSuffix(host, ".") {
		return errors.New("invalid host format")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" || !isPublicAppSourceIP(ip) {
			return errors.New("connections to non-public IP addresses are not allowed")
		}
		return nil
	}
	if len(host) > 253 || strings.Contains(host, ":") {
		return errors.New("invalid public DNS hostname")
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return errors.New("single-label hostnames are not allowed")
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return errors.New("invalid DNS label")
		}
		for _, c := range label {
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return errors.New("DNS hostname must use ASCII characters")
			}
		}
	}
	tld := labels[len(labels)-1]
	if len(tld) < 2 || allDigits(tld) {
		return errors.New("invalid public DNS suffix")
	}
	for _, suffix := range []string{".localhost", ".local", ".localdomain", ".internal", ".lan", ".home", ".test", ".invalid", ".example", ".onion", ".arpa"} {
		if host == strings.TrimPrefix(suffix, ".") || strings.HasSuffix(host, suffix) {
			return errors.New("internal or reserved hostnames are not allowed")
		}
	}
	return nil
}

func allDigits(value string) bool {
	for _, c := range value {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(value) != 0
}

func isPublicAppSourceIP(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, prefix := range appSourceDeniedPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// DialPublicSource connects to a validated public HTTPS destination over TCP.
func DialPublicSource(ctx context.Context, network, address string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, errors.New("HTTP sources may use TCP only")
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, errors.New("invalid HTTPS destination")
	}
	if err := validateAppSourceHost(host); err != nil {
		return nil, err
	}
	if literal, err := netip.ParseAddr(host); err == nil {
		return appSourceDialIP(ctx, network, net.JoinHostPort(literal.Unmap().String(), "443"))
	}
	// The trailing dot suppresses search-domain expansion in the OS resolver.
	ips, err := appSourceLookupIP(ctx, host+".")
	if err != nil || len(ips) == 0 {
		return nil, errors.New("could not resolve public DNS hostname")
	}
	for _, ip := range ips {
		if !isPublicAppSourceIP(ip) {
			return nil, errors.New("DNS response contains a private or reserved IP address")
		}
	}
	var lastErr error
	for _, ip := range ips {
		conn, err := appSourceDialIP(ctx, network, net.JoinHostPort(ip.Unmap().String(), "443"))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, errors.New("could not connect to the public HTTPS endpoint")
	}
	return nil, errors.New("cannot connect to the public HTTPS endpoint")
}

func checkAppSourceRedirect(req *http.Request, via []*http.Request) error {
	if req == nil || req.URL == nil || len(via) >= appSourceMaxRedirects {
		return errors.New("distribution redirect was rejected")
	}
	if err := validateAppSourceRedirectURL(req.URL); err != nil {
		return errors.New("distribution redirect was rejected")
	}
	for _, previous := range via {
		if previous != nil && previous.URL != nil && previous.URL.String() == req.URL.String() {
			return errors.New("distribution redirect loop was rejected")
		}
	}
	return nil
}

type appSourceValidatingRoundTripper struct {
	base http.RoundTripper
}

func (r appSourceValidatingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	allowQuery := req != nil && req.Response != nil
	if req == nil || req.URL == nil || validateAppSourceURLParts(req.URL, allowQuery) != nil {
		return nil, errors.New("app source request URL is not permitted")
	}
	return r.base.RoundTrip(req)
}

func newAppSourceHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           DialPublicSource,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       30 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   2,
		MaxConnsPerHost:       4,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{Transport: appSourceValidatingRoundTripper{base: transport}, Timeout: appSourceTimeout, CheckRedirect: checkAppSourceRedirect}
}
