package netutil

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestIsPublicAddr(t *testing.T) {
	tests := []struct {
		name string
		addr string
		want bool
	}{
		{name: "zero addr", addr: "", want: false},
		{name: "public ipv4", addr: "1.1.1.1", want: true},
		{name: "private ipv4", addr: "10.0.0.1", want: false},
		{name: "loopback ipv4", addr: "127.0.0.1", want: false},
		{name: "metadata ipv4", addr: "169.254.169.254", want: false},
		{name: "cgnat ipv4", addr: "100.64.0.1", want: false},
		{name: "public ipv6", addr: "2606:4700:4700::1111", want: true},
		{name: "google dns ipv6", addr: "2001:4860:4860::8888", want: true},
		{name: "ipv6 loopback", addr: "::1", want: false},
		{name: "ipv6 unspecified", addr: "::", want: false},
		{name: "ipv6 ula", addr: "fc00::1", want: false},
		{name: "ipv6 ula fd", addr: "fd12:3456:789a::1", want: false},
		{name: "ipv6 link-local", addr: "fe80::1", want: false},
		{name: "ipv6 link-local with zone", addr: "fe80::1%eth0", want: false},
		{name: "ipv6 global with zone", addr: "2606:4700:4700::1111%eth0", want: false},
		{name: "ipv6 multicast", addr: "ff02::1", want: false},
		{name: "ipv4-mapped ipv6 public", addr: "::ffff:1.1.1.1", want: false},
		{name: "ipv4-mapped ipv6 loopback", addr: "::ffff:127.0.0.1", want: false},
		{name: "siit ipv4-translated", addr: "::ffff:0:127.0.0.1", want: false},
		{name: "nat64 well-known loopback", addr: "64:ff9b::127.0.0.1", want: false},
		{name: "nat64 well-known metadata", addr: "64:ff9b::169.254.169.254", want: false},
		{name: "nat64 local-use", addr: "64:ff9b:1::127.0.0.1", want: false},
		{name: "discard prefix", addr: "100::1", want: false},
		{name: "teredo", addr: "2001:0000:4136:e378:8000:63bf:3fff:fdd2", want: false},
		{name: "benchmarking", addr: "2001:2::1", want: false},
		{name: "orchidv2", addr: "2001:20::1", want: false},
		{name: "documentation 2001:db8", addr: "2001:db8::1", want: false},
		{name: "6to4", addr: "2002:7f00:0001::1", want: false},
		{name: "documentation 3fff", addr: "3fff::1", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var addr netip.Addr
			if tt.addr != "" {
				var err error
				addr, err = netip.ParseAddr(tt.addr)
				if err != nil {
					t.Fatalf("ParseAddr(%q): %v", tt.addr, err)
				}
			}
			if got := IsPublicAddr(addr); got != tt.want {
				t.Errorf("IsPublicAddr(%q) = %v; want %v", tt.addr, got, tt.want)
			}
		})
	}
}

func TestNewSafeDialContextRejectsNonPublic(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("all_proxy", "")

	called := false
	dialFn := NewSafeDialContext(
		func(_ context.Context, _, host string) ([]netip.Addr, error) {
			if host == "mixed.example" {
				return []netip.Addr{
					netip.MustParseAddr("1.1.1.1"),
					netip.MustParseAddr("64:ff9b::127.0.0.1"),
				}, nil
			}
			if host == "empty.example" {
				return nil, nil
			}
			return nil, errors.New("lookup failed")
		},
		func(_ context.Context, _, _ string) (net.Conn, error) {
			called = true
			return nil, errors.New("should not dial")
		},
		time.Second,
	)

	cases := []string{
		"bad-addr",
		"127.0.0.1:443",
		"[64:ff9b::127.0.0.1]:443",
		"[2002:7f00:1::1]:443",
		"mixed.example:443",
		"empty.example:443",
		"missing.example:443",
	}
	for _, target := range cases {
		if _, err := dialFn(context.Background(), "tcp", target); err == nil {
			t.Errorf("expected error for %s", target)
		}
	}
	if called {
		t.Error("dial function must not be called for blocked targets")
	}
}

func TestNewSafeDialContextIPv4FirstAndPerAttemptTimeout(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")

	var attempted []string
	var sawDeadline bool
	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close(); _ = c2.Close() }()

	dialFn := NewSafeDialContext(
		func(_ context.Context, _, _ string) ([]netip.Addr, error) {
			return []netip.Addr{
				netip.MustParseAddr("2606:4700:4700::1111"),
				netip.MustParseAddr("1.1.1.1"),
				netip.MustParseAddr("1.0.0.1"),
			}, nil
		},
		func(ctx context.Context, _, addr string) (net.Conn, error) {
			attempted = append(attempted, addr)
			dl, ok := ctx.Deadline()
			if ok && time.Until(dl) <= 150*time.Millisecond {
				sawDeadline = true
			}
			if addr == "1.1.1.1:443" {
				return nil, errors.New("v4 first failed")
			}
			return c1, nil
		},
		100*time.Millisecond,
	)

	conn, err := dialFn(context.Background(), "tcp", "example.com:443")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if conn != c1 {
		t.Fatal("expected returned connection c1")
	}
	if !sawDeadline {
		t.Error("expected per-attempt deadline <= 150ms")
	}
	want := []string{"1.1.1.1:443", "1.0.0.1:443"}
	if !slices.Equal(attempted, want) {
		t.Errorf("attempted = %v; want %v", attempted, want)
	}
}

func TestNewSafeDialContextCanceledContext(t *testing.T) {
	dialFn := NewSafeDialContext(
		func(_ context.Context, _, _ string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
		},
		func(_ context.Context, _, _ string) (net.Conn, error) {
			return nil, errors.New("should not dial")
		},
		time.Second,
	)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := dialFn(ctx, "tcp", "example.com:443"); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v; want context.Canceled", err)
	}
}

func TestNewSafeDialContextAllowsConfiguredEnvProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:10809")
	t.Setenv("HTTP_PROXY", "127.0.0.1:8080")
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1")

	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close(); _ = c2.Close() }()

	dialFn := NewSafeDialContext(
		nil,
		func(_ context.Context, _, addr string) (net.Conn, error) {
			return c1, nil
		},
		time.Second,
	)

	for _, allowed := range []string{"127.0.0.1:10809", "127.0.0.1:8080", "127.0.0.1:1080"} {
		if _, err := dialFn(context.Background(), "tcp", allowed); err != nil {
			t.Errorf("expected configured proxy %s to be allowed, got: %v", allowed, err)
		}
	}
	if _, err := dialFn(context.Background(), "tcp", "127.0.0.1:9999"); err == nil {
		t.Error("expected non-proxy loopback port 9999 to be rejected")
	}
}

func TestParseProxyHostPortDefaultPorts(t *testing.T) {
	tests := []struct {
		raw  string
		host string
		port string
		ok   bool
	}{
		{raw: "https://Proxy.Local", host: "proxy.local", port: "443", ok: true},
		{raw: "http://proxy.local", host: "proxy.local", port: "80", ok: true},
		{raw: "socks5://proxy.local", host: "proxy.local", port: "1080", ok: true},
		{raw: "http://[::1]:8888", host: "::1", port: "8888", ok: true},
		{raw: "://bad", ok: false},
	}
	for _, tt := range tests {
		h, p, ok := parseProxyHostPort(tt.raw)
		if ok != tt.ok || h != tt.host || p != tt.port {
			t.Errorf("parseProxyHostPort(%q) = (%q, %q, %v); want (%q, %q, %v)", tt.raw, h, p, ok, tt.host, tt.port, tt.ok)
		}
	}
}

func TestCheckRedirect(t *testing.T) {
	allowed := map[string]struct{}{
		"api.github.com": {},
	}
	cb := CheckRedirect(allowed, 2)

	makeReq := func(raw string) *http.Request {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", raw, err)
		}
		req := &http.Request{URL: u, Header: make(http.Header)}
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Proxy-Authorization", "Basic secret")
		req.Header.Set("Cookie", "sid=123")
		return req
	}

	req := makeReq("https://API.GITHUB.COM/next")
	if err := cb(req, []*http.Request{{}}); err != nil {
		t.Fatalf("unexpected error for allowed redirect: %v", err)
	}
	for _, h := range []string{"Authorization", "Proxy-Authorization", "Cookie"} {
		if got := req.Header.Get(h); got != "" {
			t.Errorf("expected header %s stripped, got %q", h, got)
		}
	}

	// Reject too many redirects
	if err := cb(makeReq("https://api.github.com/a"), []*http.Request{{}, {}}); err == nil {
		t.Error("expected max redirects error")
	}

	// Reject bad URLs
	bad := []string{
		"http://api.github.com/a",
		"https://user:pass@api.github.com/a",
		"https:///no-host",
		"https://evil.example/a",
		"https://127.0.0.1/a",
		"https://[64:ff9b::127.0.0.1]/a",
	}
	for _, raw := range bad {
		if err := cb(makeReq(raw), nil); err == nil {
			t.Errorf("expected redirect rejection for %s", raw)
		}
	}

	// Opaque URL
	opaqueReq := &http.Request{
		URL:    &url.URL{Scheme: "https", Opaque: "opaque", Host: "api.github.com"},
		Header: make(http.Header),
	}
	if err := cb(opaqueReq, nil); err == nil {
		t.Error("expected opaque URL rejection")
	}

	// Nil URL
	if err := cb(&http.Request{Header: make(http.Header)}, nil); err == nil {
		t.Error("expected nil URL rejection")
	}

	// nil allowedHosts allows any public HTTPS host
	anyCB := CheckRedirect(nil, 0)
	anyReq := makeReq("https://example.org/resource")
	if err := anyCB(anyReq, nil); err != nil {
		t.Fatalf("expected any public https host allowed with nil map, got: %v", err)
	}
	if got := anyReq.Header.Get("Authorization"); got != "" {
		t.Errorf("expected Authorization stripped, got %q", got)
	}
	if err := anyCB(makeReq("https://127.0.0.1/a"), nil); err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Errorf("expected non-public error, got: %v", err)
	}
}

func TestNewSafeDialContextDefaults(t *testing.T) {
	dialFn := NewSafeDialContext(nil, nil, 0)
	// Loopback must fail before dialing network.
	if _, err := dialFn(context.Background(), "tcp", "127.0.0.1:443"); err == nil {
		t.Error("expected loopback rejection with default lookup/dial")
	}
}
