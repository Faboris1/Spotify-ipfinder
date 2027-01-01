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
	maxDialAttempts     = 8
)

var ipv6GlobalUnicastRange = netip.MustParsePrefix("2000::/3")

// nonPublicIPv6Prefixes lists special-purpose prefixes inside 2000::/3 that
// must never be dialed as public hosts.
var nonPublicIPv6Prefixes = []netip.Prefix{
	netip.MustParsePrefix("2001::/32"),     // Teredo tunneling (RFC 4380)
	netip.MustParsePrefix("2001:2::/48"),   // Benchmarking (RFC 5180)
	netip.MustParsePrefix("2001:10::/28"),  // ORCHIDv1 (RFC 4843)
	netip.MustParsePrefix("2001:20::/28"),  // ORCHIDv2 (RFC 7343)
	netip.MustParsePrefix("2001:db8::/32"), // Documentation (RFC 3849)
	netip.MustParsePrefix("2002::/16"),     // 6to4 (RFC 3056)
	netip.MustParsePrefix("3fff::/20"),     // Documentation (RFC 9637)
}

// LookupNetIPFunc resolves a hostname to IP addresses.
type LookupNetIPFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)

// DialContextFunc establishes a network connection to addr.
type DialContextFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// IsPublicAddr reports whether addr is a globally routable public IP address.
// IPv4 addresses are validated via iputil.IsPublicIPv4. IPv6 addresses must be
// unzoned addresses within 2000::/3 outside Teredo, benchmarking, ORCHID, 6to4,
// and documentation prefixes.
func IsPublicAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" || addr.Is4In6() {
		return false
	}
	if addr.Is4() {
		return iputil.IsPublicIPv4(addr)
	}
	if !addr.Is6() || !ipv6GlobalUnicastRange.Contains(addr) {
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
// consume the full request deadline, bounds DNS lookup and each dial attempt by
// perAttempt (when > 0), and caps dialed IP attempts.
//
// Proxy policy: when HTTPS_PROXY/https_proxy is configured in the environment,
// dialing that exact proxy host:port is permitted even if it resolves to a
// loopback or private address so HTTPS proxies continue to work.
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
		targets, err := resolveTargets(ctx, lookup, host, allowPrivate, perAttempt)
		if err != nil {
			return nil, err
		}
		return dialTargets(ctx, dial, network, port, targets, perAttempt)
	}
}

func resolveTargets(ctx context.Context, lookup LookupNetIPFunc, host string, allowPrivate bool, perAttempt time.Duration) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if !allowPrivate && !IsPublicAddr(ip) {
			return nil, fmt.Errorf("refusing connection to non-public IP %s", ip)
		}
		return []netip.Addr{ip}, nil
	}
	lookupCtx := ctx
	cancel := func() {}
	if perAttempt > 0 {
		lookupCtx, cancel = context.WithTimeout(ctx, perAttempt)
	}
	defer cancel()
	addrs, err := lookup(lookupCtx, "ip", host)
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
	if len(targets) > maxDialAttempts {
		targets = targets[:maxDialAttempts]
	}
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

func isConfiguredEnvProxy(host, port string) bool {
	raw := strings.TrimSpace(os.Getenv("HTTPS_PROXY"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("https_proxy"))
	}
	if raw == "" {
		return false
	}
	targetHost := strings.ToLower(strings.Trim(host, "[]"))
	pHost, pPort, ok := parseProxyHostPort(raw)
	return ok && pHost == targetHost && pPort == port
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
	if allowedHosts != nil {
		if port := u.Port(); port != "" && port != "443" {
			return fmt.Errorf("refusing redirect to disallowed port %s", port)
		}
		if !hostAllowed(host, allowedHosts) {
			return fmt.Errorf("refusing redirect to disallowed host %s", host)
		}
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
