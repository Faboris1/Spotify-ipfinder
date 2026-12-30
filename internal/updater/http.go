package updater

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

type lookupNetIPFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)
type dialNetworkFunc func(ctx context.Context, network, addr string) (net.Conn, error)

var (
	allowedAPIRedirectHosts = map[string]struct{}{
		"api.github.com": {},
		"github.com":     {},
	}
	allowedRedirectHosts = map[string]struct{}{
		"github.com":                           {},
		"objects.githubusercontent.com":        {},
		"release-assets.githubusercontent.com": {},
	}
	nonPublicIPv4Prefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("224.0.0.0/4"), netip.MustParsePrefix("240.0.0.0/4"),
	}
)

func checkSafeAPIRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if !strings.EqualFold(req.URL.Scheme, "https") || req.URL.Hostname() == "" || req.URL.User != nil || req.URL.Opaque != "" {
		return errors.New("refusing unsafe release API redirect")
	}
	host := strings.ToLower(req.URL.Hostname())
	if _, ok := allowedAPIRedirectHosts[host]; !ok {
		return fmt.Errorf("refusing release API redirect to untrusted host %q", host)
	}
	req.Header.Del("Authorization")
	req.Header.Del("Proxy-Authorization")
	req.Header.Del("Cookie")
	return nil
}

func checkDownloadRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if !strings.EqualFold(req.URL.Scheme, "https") || req.URL.User != nil || req.URL.Opaque != "" {
		return fmt.Errorf("refusing unsafe download redirect to %q", req.URL.Scheme)
	}
	if _, ok := allowedRedirectHosts[strings.ToLower(req.URL.Hostname())]; !ok {
		return fmt.Errorf("refusing download redirect to untrusted host %q", strings.ToLower(req.URL.Hostname()))
	}
	req.Header.Del("Authorization")
	req.Header.Del("Proxy-Authorization")
	req.Header.Del("Cookie")
	return nil
}

func newSafeClient(timeout time.Duration, checkRedirect func(*http.Request, []*http.Request) error) (*http.Client, *http.Transport) {
	dialer := &net.Dialer{Timeout: apiTimeout, KeepAlive: -1}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           newSafeDialContext(net.DefaultResolver.LookupNetIP, dialer.DialContext),
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   apiTimeout,
		ResponseHeaderTimeout: apiTimeout,
	}
	return &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: checkRedirect}, tr
}

func newSafeDialContext(lookup lookupNetIPFunc, dial dialNetworkFunc) dialNetworkFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
		}
		var targets []netip.Addr
		if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
			if !isPublicIP(ip) {
				return nil, fmt.Errorf("refusing connection to non-public IP %s", ip)
			}
			targets = []netip.Addr{ip}
		} else {
			if targets, err = lookup(ctx, "ip", host); err != nil {
				return nil, err
			}
			if len(targets) == 0 {
				return nil, fmt.Errorf("no IP addresses resolved for %s", host)
			}
			for _, resolved := range targets {
				if !isPublicIP(resolved) {
					return nil, fmt.Errorf("refusing connection to non-public IP %s for %s", resolved, host)
				}
			}
		}
		var lastErr error
		for _, ip := range targets {
			if conn, dialErr := dial(ctx, network, net.JoinHostPort(ip.String(), port)); dialErr == nil {
				return conn, nil
			} else {
				lastErr = dialErr
			}
		}
		return nil, lastErr
	}
}

func isPublicIP(addr netip.Addr) bool {
	if addr.Is4In6() {
		return false
	}
	if addr.Is4() {
		return !slices.ContainsFunc(nonPublicIPv4Prefixes, func(p netip.Prefix) bool { return p.Contains(addr) })
	}
	return addr.Is6() && addr.IsGlobalUnicast() && !addr.IsPrivate() &&
		!addr.IsLoopback() && !addr.IsLinkLocalUnicast() &&
		!addr.IsLinkLocalMulticast() && !addr.IsUnspecified()
}
