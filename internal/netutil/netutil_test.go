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
		{name: "orchidv1", addr: "2001:10::1", want: false},
		{name: "orchidv2", addr: "2001:20::1", want: false},
		{name: "drone remote id", addr: "2001:30::1", want: false},
		{name: "drone remote id end", addr: "2001:3f:ffff:ffff:ffff:ffff:ffff:ffff", want: false},
		{name: "after drone remote id", addr: "2001:40::1", want: true},
		{name: "documentation 2001:db8", addr: "2001:db8::1", want: false},
		{name: "6to4", addr: "2002:7f00:0001::1", want: false},
		{name: "documentation 3fff", addr: "3fff::1", want: false},
		{name: "ipv4-compatible loopback", addr: "::127.0.0.1", want: false},
		{name: "deprecated site-local", addr: "fec0::1", want: false},
		{name: "srv6 non-2000", addr: "5f00::1", want: false},
		{name: "below 2000::/3", addr: "1fff::1", want: false},
		{name: "above 2000::/3", addr: "4000::1", want: false},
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

	if _, err := dialFn(context.Background(), "tcp", "127.0.0.1:10809"); err != nil {
		t.Errorf("expected configured HTTPS_PROXY to be allowed, got: %v", err)
	}
	for _, rejected := range []string{"127.0.0.1:8080", "127.0.0.1:1080", "127.0.0.1:9999"} {
		if _, err := dialFn(context.Background(), "tcp", rejected); err == nil {
			t.Errorf("expected %s to be rejected when not HTTPS_PROXY", rejected)
		}
	}

	// Lowercase https_proxy fallback when HTTPS_PROXY is unset.
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "http://127.0.0.1:10810")
	if _, err := dialFn(context.Background(), "tcp", "127.0.0.1:10810"); err != nil {
		t.Errorf("expected lowercase https_proxy fallback to be allowed, got: %v", err)
	}
}

func TestNewSafeDialContextBoundsLookupAndCapsDialAttempts(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")

	var lookupSawDeadline bool
	var dialCount int
	addrs := make([]netip.Addr, maxDialAttempts+4)
	for i := range addrs {
		addrs[i] = netip.AddrFrom4([4]byte{1, 1, 1, byte(i + 1)})
	}
	dialFn := NewSafeDialContext(
		func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
			if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= 150*time.Millisecond {
				lookupSawDeadline = true
			}
			return addrs, nil
		},
		func(_ context.Context, _, _ string) (net.Conn, error) {
			dialCount++
			return nil, errors.New("dial failed")
		},
		100*time.Millisecond,
	)

	if _, err := dialFn(context.Background(), "tcp", "many.example:443"); err == nil {
		t.Fatal("expected dial failure")
	}
	if !lookupSawDeadline {
		t.Error("expected DNS lookup bounded by perAttempt deadline")
	}
	if dialCount != maxDialAttempts {
		t.Errorf("dialCount = %d; want cap %d", dialCount, maxDialAttempts)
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
	if err := cb(makeReq("https://api.github.com:443/next"), []*http.Request{{}}); err != nil {
		t.Fatalf("unexpected error for allowed redirect with explicit port 443: %v", err)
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
		"https://api.github.com:8443/a",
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
	for _, localURL := range []string{
		"https://localhost/api",
		"https://LOCALHOST:7890/api",
		"https://localhost./api",
		"https://sub.localhost/api",
		"https://sub.localhost.:7890/api",
	} {
		if err := anyCB(makeReq(localURL), nil); err == nil || !strings.Contains(err.Error(), "local host") {
			t.Errorf("expected local host redirect block for %s, got: %v", localURL, err)
		}
	}
}

func TestNewStrictDirectDialContextNeverExemptsProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://localhost:7890")
	t.Setenv("https_proxy", "")

	called := false
	dialFn := NewStrictDirectDialContext(
		func(_ context.Context, _, _ string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
		func(_ context.Context, _, _ string) (net.Conn, error) {
			called = true
			return nil, errors.New("should not dial")
		},
		time.Second,
	)

	for _, target := range []string{"localhost:7890", "127.0.0.1:7890"} {
		if _, err := dialFn(context.Background(), "tcp4", target); err == nil {
			t.Errorf("expected strict direct dial to reject %s even with HTTPS_PROXY set", target)
		}
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7890")
	if _, err := dialFn(context.Background(), "tcp4", "127.0.0.1:7890"); err == nil {
		t.Error("expected strict direct dial to reject literal loopback proxy")
	}
	if called {
		t.Error("dial must never be called by strict direct dial for non-public targets")
	}
}

func TestResolveTargetsHonorsNetworkAndDialTargetsCtxErr(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")

	var gotNetworks []string
	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close(); _ = c2.Close() }()

	dialFn := NewStrictDirectDialContext(
		func(_ context.Context, network, _ string) ([]netip.Addr, error) {
			gotNetworks = append(gotNetworks, network)
			return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
		},
		func(_ context.Context, _, _ string) (net.Conn, error) {
			return c1, nil
		},
		time.Second,
	)
	for _, netw := range []string{"tcp4", "tcp6", "tcp"} {
		if _, err := dialFn(context.Background(), netw, "example.com:443"); err != nil {
			t.Fatalf("dial %s failed: %v", netw, err)
		}
	}
	wantNetworks := []string{"ip4", "ip6", "ip"}
	if !slices.Equal(gotNetworks, wantNetworks) {
		t.Fatalf("lookup networks = %v; want %v", gotNetworks, wantNetworks)
	}

	// Context cancellation after a failed dial attempt must return ctx.Err(), not stale dial error.
	ctx, cancel := context.WithCancel(context.Background())
	staleErr := errors.New("stale dial failure")
	dialCancel := NewStrictDirectDialContext(
		func(_ context.Context, _, _ string) ([]netip.Addr, error) {
			return []netip.Addr{
				netip.MustParseAddr("1.1.1.1"),
				netip.MustParseAddr("1.0.0.1"),
			}, nil
		},
		func(_ context.Context, _, _ string) (net.Conn, error) {
			cancel()
			return nil, staleErr
		},
		time.Second,
	)
	if _, err := dialCancel(ctx, "tcp4", "example.com:443"); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v; want context.Canceled (must not mask with stale %v)", err, staleErr)
	}
}

func TestOrderIPv4FirstFastPath(t *testing.T) {
	v4a := netip.MustParseAddr("1.1.1.1")
	v4b := netip.MustParseAddr("8.8.8.8")
	v6a := netip.MustParseAddr("2606:4700::1")
	v6b := netip.MustParseAddr("2001:4860:4860::8888")

	same := [][]netip.Addr{
		nil,
		{v4a},
		{v4a, v4b},
		{v6a, v6b},
		{v4a, v6a, v6b},
	}
	for _, in := range same {
		out := orderIPv4First(in)
		if len(out) != len(in) || (len(in) > 0 && &out[0] != &in[0]) {
			t.Errorf("expected same backing slice for %v, got %v", in, out)
		}
	}
	mixed := []netip.Addr{v6a, v4a, v6b, v4b}
	got := orderIPv4First(mixed)
	want := []netip.Addr{v4a, v4b, v6a, v6b}
	if !slices.Equal(got, want) {
		t.Errorf("orderIPv4First(%v) = %v; want %v", mixed, got, want)
	}
}

func TestNewSafeDialContextDefaults(t *testing.T) {
	dialFn := NewSafeDialContext(nil, nil, 0)
	// Loopback must fail before dialing network.
	if _, err := dialFn(context.Background(), "tcp", "127.0.0.1:443"); err == nil {
		t.Error("expected loopback rejection with default lookup/dial")
	}
}
