package main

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
		return errors.New("配布URLを解析できません")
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
		return errors.New("公開HTTPS URLだけを使用できます")
	}
	if !allowQuery && (u.RawQuery != "" || u.ForceQuery) {
		return errors.New("保存する配布URLにqueryは指定できません")
	}
	host := u.Hostname()
	if err := validateAppSourceHost(host); err != nil {
		return err
	}
	port := u.Port()
	if port != "" && port != "443" {
		return errors.New("HTTPSのportは443だけを使用できます")
	}
	authority := host
	if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	if port != "" {
		authority += ":443"
	}
	if u.Host != authority {
		return errors.New("URL authorityの表記が曖昧です")
	}
	return nil
}

func validateAppSourceHost(host string) error {
	if host == "" || strings.ContainsAny(host, "%\\\x00\r\n\t ") || host != strings.ToLower(host) || strings.HasSuffix(host, ".") {
		return errors.New("host表記が不正です")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" || !isPublicAppSourceIP(ip) {
			return errors.New("public IP以外には接続できません")
		}
		return nil
	}
	if len(host) > 253 || strings.Contains(host, ":") {
		return errors.New("public DNS hostが不正です")
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return errors.New("単一ラベルのhostには接続できません")
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return errors.New("DNS labelが不正です")
		}
		for _, c := range label {
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return errors.New("ASCII DNS hostだけを使用できます")
			}
		}
	}
	tld := labels[len(labels)-1]
	if len(tld) < 2 || allDigits(tld) {
		return errors.New("public DNS suffixが不正です")
	}
	for _, suffix := range []string{".localhost", ".local", ".localdomain", ".internal", ".lan", ".home", ".test", ".invalid", ".example", ".onion", ".arpa"} {
		if host == strings.TrimPrefix(suffix, ".") || strings.HasSuffix(host, suffix) {
			return errors.New("internalまたは予約済みhostには接続できません")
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

func dialPublicAppSource(ctx context.Context, network, address string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, errors.New("HTTP sourceはTCPだけを使用できます")
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, errors.New("HTTPS destinationが不正です")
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
		return nil, errors.New("public DNS hostを解決できません")
	}
	for _, ip := range ips {
		if !isPublicAppSourceIP(ip) {
			return nil, errors.New("DNS応答にprivateまたは予約済みIPが含まれています")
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
		return nil, errors.New("public HTTPS endpointへの接続に失敗しました")
	}
	return nil, errors.New("public HTTPS endpointに接続できません")
}

func checkAppSourceRedirect(req *http.Request, via []*http.Request) error {
	if req == nil || req.URL == nil || len(via) >= appSourceMaxRedirects {
		return errors.New("配布元redirectを拒否しました")
	}
	if err := validateAppSourceRedirectURL(req.URL); err != nil {
		return errors.New("配布元redirectを拒否しました")
	}
	for _, previous := range via {
		if previous != nil && previous.URL != nil && previous.URL.String() == req.URL.String() {
			return errors.New("配布元redirect loopを拒否しました")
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
		DialContext:           dialPublicAppSource,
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
