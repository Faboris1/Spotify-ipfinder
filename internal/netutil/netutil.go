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
	"sync/atomic"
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
	netip.MustParsePrefix("2001:30::/28"),  // Drone Remote ID (RFC 9374)
	netip.MustParsePrefix("2001:db8::/32"), // Documentation (RFC 3849)
	netip.MustParsePrefix("2002::/16"),     // 6to4 (RFC 3056)
	netip.MustParsePrefix("3fff::/20"),     // Documentation (RFC 9637)
}

type envProxyCacheEntry struct {
	upper string
	lower string
	host  string
	port  string
	ok    bool
}

var envProxyCache atomic.Pointer[envProxyCacheEntry]

// LookupNetIPFunc resolves a hostname to IP addresses.
type LookupNetIPFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)

// DialContextFunc establishes a network connection to addr.
type DialContextFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// IsPublicAddr reports whether addr is a globally routable public IP address.
// IPv4 addresses are validated via iputil.IsPublicIPv4. IPv6 addresses must be
// unzoned addresses within 2000::/3 outside Teredo, benchmarking, ORCHID,
// Drone Remote ID, 6to4, and documentation prefixes.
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
// For transports with Proxy: nil, prefer NewStrictDirectDialContext.
func NewSafeDialContext(lookup LookupNetIPFunc, dial DialContextFunc, perAttempt time.Duration) DialContextFunc {
	return newDialContext(lookup, dial, perAttempt, true)
}

// NewStrictDirectDialContext returns a DialContext function for transports with
// Proxy: nil (direct connections). Unlike NewSafeDialContext, it NEVER exempts
// HTTPS_PROXY/https_proxy host:port from public-IP validation.
func NewStrictDirectDialContext(lookup LookupNetIPFunc, dial DialContextFunc, perAttempt time.Duration) DialContextFunc {
	return newDialContext(lookup, dial, perAttempt, false)
}

func newDialContext(lookup LookupNetIPFunc, dial DialContextFunc, perAttempt time.Duration, allowEnvProxy bool) DialContextFunc {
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
		allowPrivate := allowEnvProxy && isConfiguredEnvProxy(host, port)
		targets, err := resolveTargets(ctx, lookup, network, host, allowPrivate, perAttempt)
		if err != nil {
			return nil, err
		}
		return dialTargets(ctx, dial, network, port, targets, perAttempt)
	}
}

func lookupNetwork(network string) string {
	switch network {
	case "tcp4", "udp4", "ip4":
		return "ip4"
	case "tcp6", "udp6", "ip6":
		return "ip6"
	default:
		return "ip"
	}
}

func resolveTargets(
	ctx context.Context,
	lookup LookupNetIPFunc,
	network, host string,
	allowPrivate bool,
	perAttempt time.Duration,
) ([]netip.Addr, error) {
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
	addrs, err := lookup(lookupCtx, lookupNetwork(network), host)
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
	if len(addrs) <= 1 {
		return addrs
	}
	sawV6 := false
	needsReorder := false
	for _, ip := range addrs {
		if ip.Is4() {
			if sawV6 {
				needsReorder = true
				break
			}
		} else {
			sawV6 = true
		}
	}
	if !needsReorder {
		return addrs
	}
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
			return nil, err
		}
		conn, dialErr := dialOne(ctx, dial, network, net.JoinHostPort(ip.String(), port), perAttempt)
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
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
	upper := os.Getenv("HTTPS_PROXY")
	lower := os.Getenv("https_proxy")
	if upper == "" && lower == "" {
		return false
	}
	entry := envProxyCache.Load()
	if entry == nil || entry.upper != upper || entry.lower != lower {
		raw := strings.TrimSpace(upper)
		if raw == "" {
			raw = strings.TrimSpace(lower)
		}
		pHost, pPort, ok := parseProxyHostPort(raw)
		entry = &envProxyCacheEntry{
			upper: upper,
			lower: lower,
			host:  pHost,
			port:  pPort,
			ok:    ok,
		}
		envProxyCache.Store(entry)
	}
	if !entry.ok || entry.port != port {
		return false
	}
	return asciiEqualLower(strings.Trim(host, "[]"), entry.host)
}

func asciiEqualLower(s, lower string) bool {
	if len(s) != len(lower) {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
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
// blocks localhost / *.localhost and enforces allowedHosts (nil allows any
// public non-local HTTPS host), caps redirect hops at maxRedirects, and strips
// Authorization, Proxy-Authorization, and Cookie headers.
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
	if allowedHosts == nil {
		if isLocalhostName(host) {
			return fmt.Errorf("refusing redirect to local host %s", host)
		}
		return nil
	}
	if port := u.Port(); port != "" && port != "443" {
		return fmt.Errorf("refusing redirect to disallowed port %s", port)
	}
	if !hostAllowed(host, allowedHosts) {
		return fmt.Errorf("refusing redirect to disallowed host %s", host)
	}
	return nil
}

func isLocalhostName(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	return h == "localhost" || strings.HasSuffix(h, ".localhost")
}

func hostAllowed(host string, allowed map[string]struct{}) bool {
	if _, ok := allowed[host]; ok {
		return true
	}
	_, ok := allowed[strings.ToLower(host)]
	return ok
}
