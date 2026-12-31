// Package netutil provides shared SSRF-safe address validation, dialing, and
// HTTP redirect checks.
package netutil

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

const (
	defaultMaxRedirects = 10
	defaultDialTimeout  = 3 * time.Second
)

// nonPublicIPv6Prefixes lists special-purpose IPv6 ranges that must never be
// dialed as public hosts even when netip.Addr.IsGlobalUnicast reports true.
var nonPublicIPv6Prefixes = []netip.Prefix{
	netip.MustParsePrefix("::ffff:0:0:0/96"), // SIIT IPv4-translated (RFC 2765)
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64 well-known prefix (RFC 6052)
	netip.MustParsePrefix("64:ff9b:1::/48"),  // NAT64 local-use prefix (RFC 8215)
	netip.MustParsePrefix("100::/64"),        // Discard-Only (RFC 6666)
	netip.MustParsePrefix("2001::/32"),       // Teredo tunneling (RFC 4380)
	netip.MustParsePrefix("2001:2::/48"),     // Benchmarking (RFC 5180)
	netip.MustParsePrefix("2001:20::/28"),    // ORCHIDv2 (RFC 7343)
	netip.MustParsePrefix("2001:db8::/32"),   // Documentation (RFC 3849)
	netip.MustParsePrefix("2002::/16"),       // 6to4 (RFC 3056)
	netip.MustParsePrefix("3fff::/20"),       // Documentation (RFC 9637)
}

// LookupNetIPFunc resolves a hostname to IP addresses.
type LookupNetIPFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)

// DialContextFunc establishes a network connection to addr.
type DialContextFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// IsPublicAddr reports whether addr is a globally routable public IP address.
// IPv4 addresses are validated via iputil.IsPublicIPv4. IPv6 addresses must be
// unzoned global unicast addresses outside private, loopback, link-local,
// multicast, unspecified, IPv4-mapped/translated, NAT64, 6to4, Teredo, and
// documentation prefixes.
func IsPublicAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	if addr.Is4In6() {
		return false
	}
	if addr.Is4() {
		return iputil.IsPublicIPv4(addr)
	}
	if !addr.Is6() ||
		!addr.IsGlobalUnicast() ||
		addr.IsPrivate() ||
		addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return false
	}
	for _, prefix := range nonPublicIPv6Prefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

// NewSafeDialContext returns a DialContext function that validates targets as
// public IPs, dials IPv4 addresses before IPv6 so unreachable IPv6 does not
// consume the full request deadline, and bounds each dial attempt by
// perAttempt (when > 0).
//
// Proxy policy: when an HTTP/HTTPS/ALL proxy is configured in the environment,
// dialing that exact proxy host:port is permitted even if it resolves to a
// loopback or private address so HTTP_PROXY/HTTPS_PROXY continue to work.
// All direct (non-proxy) targets must resolve exclusively to public addresses.
func NewSafeDialContext(lookup LookupNetIPFunc, dial DialContextFunc, perAttempt time.Duration) DialContextFunc {
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	if dial == nil {
		timeout := perAttempt
		if timeout <= 0 {
			timeout = defaultDialTimeout
		}
		d := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
		dial = d.DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
		}
		allowPrivate := isConfiguredEnvProxy(host, port)
		targets, err := resolveTargets(ctx, lookup, host, allowPrivate)
		if err != nil {
			return nil, err
		}
		return dialTargets(ctx, dial, network, port, targets, perAttempt)
	}
}

func resolveTargets(ctx context.Context, lookup LookupNetIPFunc, host string, allowPrivate bool) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if !allowPrivate && !IsPublicAddr(ip) {
			return nil, fmt.Errorf("refusing connection to non-public IP %s", ip)
		}
		return []netip.Addr{ip}, nil
	}
	addrs, err := lookup(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no IP addresses resolved for %s", host)
	}
	if !allowPrivate {
		for _, ip := range addrs {
			if !IsPublicAddr(ip) {
				return nil, fmt.Errorf("refusing connection to non-public IP %s for %s", ip, host)
			}
		}
	}
	return orderIPv4First(addrs), nil
}

func orderIPv4First(addrs []netip.Addr) []netip.Addr {
	ordered := make([]netip.Addr, 0, len(addrs))
	for _, ip := range addrs {
		if ip.Is4() {
			ordered = append(ordered, ip)
		}
	}
	for _, ip := range addrs {
		if !ip.Is4() {
			ordered = append(ordered, ip)
		}
	}
	return ordered
}

func dialTargets(
	ctx context.Context,
	dial DialContextFunc,
	network, port string,
	targets []netip.Addr,
	perAttempt time.Duration,
) (net.Conn, error) {
	var lastErr error
	for _, ip := range targets {
		if err := ctx.Err(); err != nil {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, err
		}
		conn, dialErr := dialOne(ctx, dial, network, net.JoinHostPort(ip.String(), port), perAttempt)
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}

func dialOne(ctx context.Context, dial DialContextFunc, network, addr string, perAttempt time.Duration) (net.Conn, error) {
	attemptCtx := ctx
	cancel := func() {}
	if perAttempt > 0 {
		attemptCtx, cancel = context.WithTimeout(ctx, perAttempt)
	}
	defer cancel()
	return dial(attemptCtx, network, addr)
}

var proxyEnvKeys = []string{
	"HTTPS_PROXY", "https_proxy",
	"HTTP_PROXY", "http_proxy",
	"ALL_PROXY", "all_proxy",
}

func isConfiguredEnvProxy(host, port string) bool {
	targetHost := strings.ToLower(strings.Trim(host, "[]"))
	for _, key := range proxyEnvKeys {
		raw := strings.TrimSpace(os.Getenv(key))
		if raw == "" {
			continue
		}
		pHost, pPort, ok := parseProxyHostPort(raw)
		if ok && pHost == targetHost && pPort == port {
			return true
		}
	}
	return false
}

func parseProxyHostPort(raw string) (string, string, bool) {
	candidate := raw
	if !strings.Contains(candidate, "://") {
		candidate = "http://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil || u.Hostname() == "" {
		return "", "", false
	}
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		default:
			port = "80"
		}
	}
	return strings.ToLower(u.Hostname()), port, true
}

// CheckRedirect returns an http.Client CheckRedirect callback that requires
// HTTPS, rejects userinfo and opaque URLs, blocks literal non-public IPs,
// enforces allowedHosts when non-nil (nil allows any HTTPS host), caps
// redirect hops at maxRedirects, and strips Authorization, Proxy-Authorization,
// and Cookie headers.
func CheckRedirect(allowedHosts map[string]struct{}, maxRedirects int) func(*http.Request, []*http.Request) error {
	if maxRedirects <= 0 {
		maxRedirects = defaultMaxRedirects
	}
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		if err := validateRedirectURL(req.URL, allowedHosts); err != nil {
			return err
		}
		req.Header.Del("Authorization")
		req.Header.Del("Proxy-Authorization")
		req.Header.Del("Cookie")
		return nil
	}
}

func validateRedirectURL(u *url.URL, allowedHosts map[string]struct{}) error {
	if u == nil {
		return errors.New("refusing redirect with nil URL")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("refusing redirect to non-https scheme %s", u.Scheme)
	}
	if u.Opaque != "" {
		return errors.New("refusing redirect with opaque URL")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("refusing redirect with empty host")
	}
	if u.User != nil {
		return errors.New("refusing redirect with userinfo")
	}
	if addr, err := netip.ParseAddr(host); err == nil && !IsPublicAddr(addr) {
		return fmt.Errorf("refusing redirect to non-public IP %s", addr)
	}
	if allowedHosts != nil && !hostAllowed(host, allowedHosts) {
		return fmt.Errorf("refusing redirect to disallowed host %s", host)
	}
	return nil
}

func hostAllowed(host string, allowed map[string]struct{}) bool {
	if _, ok := allowed[host]; ok {
		return true
	}
	_, ok := allowed[strings.ToLower(host)]
	return ok
}
