package sources

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDefaultURLs(t *testing.T) {
	want := []string{
		"https://raw.githubusercontent.com/ImMALWARE/dns.malw.link/master/hosts",
		"https://raw.githubusercontent.com/Internet-Helper/GeoHideDNS/main/hosts/hosts",
		"https://raw.githubusercontent.com/Internet-Helper/GeoHideDNS/main/hosts/eu/hosts",
		"https://raw.githubusercontent.com/Internet-Helper/GeoHideDNS/main/hosts/us/hosts",
		"https://raw.githubusercontent.com/StressOzz/Zapret-Manager/main/files/GeoHide_hosts_EU",
		"https://raw.githubusercontent.com/StressOzz/Zapret-Manager/main/files/GeoHide_hosts_RU",
		"https://raw.githubusercontent.com/StressOzz/Zapret-Manager/main/files/GeoHide_hosts_US",
	}

	got := DefaultURLs()
	if !slices.Equal(got, want) {
		t.Errorf("DefaultURLs() = %v; want %v", got, want)
	}

	got[0] = "mutated"
	if DefaultURLs()[0] == "mutated" {
		t.Error("mutating DefaultURLs() affected subsequent call")
	}
}

func TestFetchOnlineIPs(t *testing.T) {
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`
# Spotify list
1.1.1.1 open.spotify.com
8.8.8.8	i.scdn.co
9.9.9.9 audio-ak.spotifycdn.com
4.4.4.4 example.com # open.spotify.com in comment must be ignored
127.0.0.1 api.spotify.com
10.0.0.2 SPOTIFY.COM
::1 open.spotify.com
# 2.2.2.2 open.spotify.com
`))
	}))
	defer srv1.Close()

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("8.8.8.8 api.spotify.com\n35.186.224.25\tOPEN.SPOTIFY.COM # inline\n"))
	}))
	defer srv2.Close()

	srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srvErr.Close()

	t.Run("merges deduplicates filters comments and returns partial warnings", func(t *testing.T) {
		urls := []string{srv1.URL, srvErr.URL, srv2.URL}
		ips, warnings := FetchOnlineIPs(context.Background(), urls, srv1.Client(), 2)

		wantIPs := []string{"1.1.1.1", "8.8.8.8", "9.9.9.9", "35.186.224.25"}
		if !slices.Equal(ips, wantIPs) {
			t.Errorf("ips = %v; want %v", ips, wantIPs)
		}
		if len(warnings) != 1 {
			t.Fatalf("warnings len = %d (%v); want 1", len(warnings), warnings)
		}
		if !strings.Contains(warnings[0], "500") || !strings.Contains(warnings[0], srvErr.URL) {
			t.Errorf("warning = %q; want status 500 and URL %q", warnings[0], srvErr.URL)
		}
	})

	t.Run("strips leading UTF-8 BOM on line 1", func(t *testing.T) {
		bomSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("\xef\xbb\xbf1.1.1.1 open.spotify.com\n8.8.8.8 i.scdn.co\n"))
		}))
		defer bomSrv.Close()

		ips, warnings := FetchOnlineIPs(context.Background(), []string{bomSrv.URL}, bomSrv.Client(), 1)
		if len(warnings) != 0 {
			t.Errorf("unexpected warnings: %v", warnings)
		}
		want := []string{"1.1.1.1", "8.8.8.8"}
		if !slices.Equal(ips, want) {
			t.Errorf("ips = %v; want %v", ips, want)
		}
	})

	t.Run("domain boundary keyword matching", func(t *testing.T) {
		kwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(strings.Join([]string{
				"1.1.1.1 open.spotify.com",
				"1.0.0.1 scdn.co",
				"8.8.8.8 audio-ak.spotifycdn.com",
				"8.8.4.4 audio.spotifycdn.net",
				"4.4.4.4 evilspotify.com",
				"9.9.9.1 evilscdn.co",
				"9.9.9.9 spotify.com.evil.com",
				"35.186.224.25 evilspotifycdn.com",
				"1.2.3.4 spotifycdn-evil.com",
				"2.3.4.5 spotifycdn.evil.com",
				"3.4.5.6 foo.spotifycdn.evil.org",
			}, "\n") + "\n"))
		}))
		defer kwSrv.Close()

		ips, warnings := FetchOnlineIPs(context.Background(), []string{kwSrv.URL}, kwSrv.Client(), 1)
		if len(warnings) != 0 {
			t.Errorf("unexpected warnings: %v", warnings)
		}
		want := []string{"1.1.1.1", "1.0.0.1", "8.8.8.8", "8.8.4.4"}
		if !slices.Equal(ips, want) {
			t.Errorf("ips = %v; want %v", ips, want)
		}
	})

	t.Run("caps response body size at 5MB with truncation warning and drops half line", func(t *testing.T) {
		bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			first := "1.0.0.1 open.spotify.com\n"
			_, _ = w.Write([]byte(first))
			// Pad to leave 12 bytes before 5MB, then write a line that crosses the cap.
			// If half-line is not dropped, "8.8.8.8" would appear truncated or malformed.
			padUnit := "# padding\n"
			remaining := maxResponseBodyBytes - len(first) - 12
			for remaining >= len(padUnit) {
				_, _ = w.Write([]byte(padUnit))
				remaining -= len(padUnit)
			}
			if remaining > 0 {
				_, _ = w.Write([]byte(strings.Repeat("#", remaining-1) + "\n"))
			}
			_, _ = w.Write([]byte("8.8.8.81 open.spotify.com\n42.42.42.42 open.spotify.com\n"))
		}))
		defer bigSrv.Close()

		ips, warnings := FetchOnlineIPs(context.Background(), []string{bigSrv.URL}, bigSrv.Client(), 1)
		if len(warnings) != 1 {
			t.Fatalf("warnings = %v; want 1 truncation warning", warnings)
		}
		if !strings.Contains(strings.ToLower(warnings[0]), "truncat") || !strings.Contains(warnings[0], bigSrv.URL) {
			t.Errorf("warning = %q; want truncation message mentioning %q", warnings[0], bigSrv.URL)
		}
		if !slices.Equal(ips, []string{"1.0.0.1"}) {
			t.Errorf("ips = %v; want [1.0.0.1] (half-line crossing 5MB must be dropped)", ips)
		}
	})

	t.Run("drains non-2xx response body before returning", func(t *testing.T) {
		body := &trackingBody{data: []byte(strings.Repeat("err", 200))}
		client := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Body:       body,
					Header:     make(http.Header),
				}, nil
			}),
		}

		ips, warnings := FetchOnlineIPs(context.Background(), []string{"https://example.test/500"}, client, 1)
		if len(ips) != 0 {
			t.Errorf("ips = %v; want empty", ips)
		}
		if len(warnings) != 1 || !strings.Contains(warnings[0], "500") {
			t.Errorf("warnings = %v; want 1 warning containing 500", warnings)
		}
		if body.readBytes != len(body.data) {
			t.Errorf("non-2xx body readBytes = %d; want %d (drained)", body.readBytes, len(body.data))
		}
		if !body.closed {
			t.Error("non-2xx body was not closed")
		}
	})

	t.Run("pre-canceled context returns immediately with single warning", func(t *testing.T) {
		var calls int
		client := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
			}),
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		urls := DefaultURLs()
		ips, warnings := FetchOnlineIPs(ctx, urls, client, 4)
		if calls != 0 {
			t.Errorf("expected 0 requests on pre-canceled ctx, got %d", calls)
		}
		if len(ips) != 0 {
			t.Errorf("ips = %v; want empty", ips)
		}
		if len(warnings) != 1 || !strings.Contains(warnings[0], context.Canceled.Error()) {
			t.Errorf("warnings = %v; want 1 warning containing %q", warnings, context.Canceled.Error())
		}
	})

	t.Run("respects context cancellation deterministically", func(t *testing.T) {
		started := make(chan struct{})
		var once sync.Once
		slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			once.Do(func() { close(started) })
			<-r.Context().Done()
		}))
		defer slowSrv.Close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		type fetchResult struct {
			ips      []string
			warnings []string
		}
		done := make(chan fetchResult, 1)
		go func() {
			ips, warnings := FetchOnlineIPs(ctx, []string{slowSrv.URL, slowSrv.URL}, slowSrv.Client(), 1)
			done <- fetchResult{ips: ips, warnings: warnings}
		}()

		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for request to reach server")
		}
		cancel()

		var res fetchResult
		select {
		case res = <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for FetchOnlineIPs to exit after cancel")
		}
		if len(res.ips) != 0 {
			t.Errorf("expected no ips on cancelled ctx, got %v", res.ips)
		}
		if len(res.warnings) != 1 {
			t.Errorf("expected 1 collapsed warning on cancelled ctx, got %v", res.warnings)
		}
	})

	t.Run("default client blocks https to http redirect downgrade and non-public IP redirects", func(t *testing.T) {
		c := newDefaultClient()
		if c.CheckRedirect == nil {
			t.Fatal("newDefaultClient().CheckRedirect is nil")
		}
		if tr, ok := c.Transport.(*http.Transport); !ok || tr.Proxy == nil || tr.TLSClientConfig == nil || tr.TLSClientConfig.MinVersion < 0x0303 {
			t.Fatalf("unexpected default transport config: %#v", c.Transport)
		}

		prevReq, _ := http.NewRequest(http.MethodGet, "https://example.com/hosts", nil)
		downgradeReq, _ := http.NewRequest(http.MethodGet, "http://example.com/hosts", nil)
		if err := c.CheckRedirect(downgradeReq, []*http.Request{prevReq}); err == nil {
			t.Error("expected https -> http redirect downgrade to be rejected")
		}

		privateReq, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1/hosts", nil)
		if err := c.CheckRedirect(privateReq, []*http.Request{prevReq}); err == nil {
			t.Error("expected redirect to 127.0.0.1 to be rejected")
		}

		mappedReq, _ := http.NewRequest(http.MethodGet, "https://[::1]/hosts", nil)
		if err := c.CheckRedirect(mappedReq, []*http.Request{prevReq}); err == nil {
			t.Error("expected redirect to [::1] to be rejected")
		}

		publicReq, _ := http.NewRequest(http.MethodGet, "https://raw.githubusercontent.com/other/hosts", nil)
		if err := c.CheckRedirect(publicReq, []*http.Request{prevReq}); err != nil {
			t.Errorf("unexpected error for safe https redirect: %v", err)
		}

		// Also reject non-https redirect even without prior https request, userinfo, and empty host.
		httpPrev, _ := http.NewRequest(http.MethodGet, "http://example.com/start", nil)
		if err := c.CheckRedirect(downgradeReq, []*http.Request{httpPrev}); err == nil {
			t.Error("expected http -> http redirect to be rejected")
		}
		userReq, _ := http.NewRequest(http.MethodGet, "https://user:pass@example.com/hosts", nil)
		if err := c.CheckRedirect(userReq, []*http.Request{prevReq}); err == nil {
			t.Error("expected redirect with userinfo to be rejected")
		}
		emptyHostReq, _ := http.NewRequest(http.MethodGet, "https:///hosts", nil)
		if err := c.CheckRedirect(emptyHostReq, []*http.Request{prevReq}); err == nil {
			t.Error("expected redirect with empty host to be rejected")
		}
		tooMany := make([]*http.Request, maxRedirects)
		if err := c.CheckRedirect(publicReq, tooMany); err == nil {
			t.Error("expected redirect count limit error")
		}
	})

	t.Run("caps urls at 32 validates strict urls and sanitizes warnings", func(t *testing.T) {
		var calls atomic.Int64
		client := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			}),
		}
		many := make([]string, maxSourceURLs+5)
		for i := range many {
			many[i] = "https://example.test/list"
		}
		_, warnings := FetchOnlineIPs(context.Background(), many, client, 4)
		if got := calls.Load(); got != maxSourceURLs {
			t.Errorf("calls = %d; want %d", got, maxSourceURLs)
		}
		if len(warnings) != 1 || !strings.Contains(warnings[0], "truncated") {
			t.Errorf("warnings = %v; want truncation warning", warnings)
		}

		// Default strict client rejects http, userinfo, and empty host without dialing.
		_, strictWarns := FetchOnlineIPs(context.Background(), []string{
			"http://example.com/a",
			"https://user:pass@example.com/b",
			"https:///c",
		}, nil, 2)
		if len(strictWarns) != 3 {
			t.Errorf("strictWarns len = %d (%v); want 3", len(strictWarns), strictWarns)
		}

		// Sanitize ANSI CSI and C0/C1 control chars from warning text.
		dirty := "bad\x1b[31mRED\x07\x7f\u0085\u009b32mOK\nEND"
		clean := sanitizeWarning(dirty)
		if clean != "badREDOKEND" {
			t.Errorf("sanitizeWarning = %q; want %q", clean, "badREDOKEND")
		}
	})

	t.Run("safeDialContext blocks non-public IPs and dials validated literals", func(t *testing.T) {
		var dialed []string
		stubDial := func(_ context.Context, _, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			c1, c2 := net.Pipe()
			_ = c2.Close()
			return c1, nil
		}

		// Reject private IPv4 and non-global IPv6 literals.
		for _, host := range []string{"127.0.0.1:443", "10.0.0.1:443", "[::1]:443", "[fc00::1]:443", "[fe80::1]:443", "[::ffff:8.8.8.8]:443"} {
			dc := newSafeDialContext(func(_ context.Context, _, _ string) ([]netip.Addr, error) {
				t.Fatal("lookup must not be called for IP literal")
				return nil, nil
			}, stubDial)
			if conn, err := dc(context.Background(), "tcp", host); err == nil {
				_ = conn.Close()
				t.Errorf("expected %s to be rejected", host)
			}
		}

		// Reject DNS response containing any non-public IP (prevents DNS rebinding/mixed records).
		dcMixed := newSafeDialContext(func(_ context.Context, _, _ string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("127.0.0.1")}, nil
		}, stubDial)
		if conn, err := dcMixed(context.Background(), "tcp", "evil.example:443"); err == nil {
			_ = conn.Close()
			t.Error("expected mixed public+private DNS result to be rejected")
		}

		// Reject empty DNS result.
		dcEmpty := newSafeDialContext(func(_ context.Context, _, _ string) ([]netip.Addr, error) {
			return nil, nil
		}, stubDial)
		if conn, err := dcEmpty(context.Background(), "tcp", "empty.example:443"); err == nil {
			_ = conn.Close()
			t.Error("expected empty DNS result to be rejected")
		}

		// Dial validated public IPv4 literal directly instead of hostname.
		dialed = nil
		dcOK := newSafeDialContext(func(_ context.Context, _, _ string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("2606:2800:220:1:248:1893:25c8:1946")}, nil
		}, stubDial)
		conn, err := dcOK(context.Background(), "tcp", "example.com:443")
		if err != nil {
			t.Fatalf("unexpected dial error: %v", err)
		}
		_ = conn.Close()
		if !slices.Equal(dialed, []string{"93.184.216.34:443"}) {
			t.Errorf("dialed = %v; want [93.184.216.34:443]", dialed)
		}

		// Invalid addr format.
		if _, err := dcOK(context.Background(), "tcp", "no-port"); err == nil {
			t.Error("expected invalid dial addr error")
		}
	})

	t.Run("respects caller client timeout when non-zero", func(t *testing.T) {
		var remaining time.Duration
		client := &http.Client{
			Timeout: 30 * time.Second,
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if dl, ok := req.Context().Deadline(); ok {
					remaining = time.Until(dl)
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("1.1.1.1 open.spotify.com\n")),
					Header:     make(http.Header),
				}, nil
			}),
		}

		ips, warnings := FetchOnlineIPs(context.Background(), []string{"https://example.test/hosts"}, client, 1)
		if len(warnings) != 0 || !slices.Equal(ips, []string{"1.1.1.1"}) {
			t.Fatalf("ips=%v warnings=%v; want [1.1.1.1] with no warnings", ips, warnings)
		}
		if remaining > 0 && remaining < 20*time.Second {
			t.Errorf("request context deadline capped caller timeout: remaining=%v", remaining)
		}
	})

	t.Run("empty urls and nil client", func(t *testing.T) {
		ips, warnings := FetchOnlineIPs(context.Background(), nil, nil, 0)
		if len(ips) != 0 || len(warnings) != 0 {
			t.Errorf("got ips=%v warnings=%v; want empty", ips, warnings)
		}
	})

	t.Run("unreachable url with nil client produces warning", func(t *testing.T) {
		ips, warnings := FetchOnlineIPs(context.Background(), []string{"://bad-url"}, nil, 1)
		if len(ips) != 0 {
			t.Errorf("got ips=%v; want empty", ips)
		}
		if len(warnings) != 1 {
			t.Errorf("got warnings=%v; want 1 warning", warnings)
		}
	})

	t.Run("body read error produces warning instead of truncated data", func(t *testing.T) {
		readErr := errors.New("connection reset mid-body")
		client := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       &failingBody{prefix: []byte("1.1.1.1 open.spotify.com\n"), err: readErr},
					Header:     make(http.Header),
				}, nil
			}),
		}

		ips, warnings := FetchOnlineIPs(context.Background(), []string{"https://example.test/hosts"}, client, 1)
		if len(ips) != 0 {
			t.Errorf("got ips=%v; want empty when body read fails", ips)
		}
		if len(warnings) != 1 {
			t.Fatalf("got warnings=%v; want 1 warning", warnings)
		}
		if !strings.Contains(warnings[0], "read response body") || !strings.Contains(warnings[0], readErr.Error()) {
			t.Errorf("warning = %q; want mention of 'read response body' and %q", warnings[0], readErr.Error())
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type failingBody struct {
	prefix []byte
	sent   bool
	err    error
}

func (b *failingBody) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		n := copy(p, b.prefix)
		return n, nil
	}
	return 0, b.err
}

func (b *failingBody) Close() error {
	return nil
}

var _ io.ReadCloser = (*failingBody)(nil)

type trackingBody struct {
	data      []byte
	offset    int
	readBytes int
	closed    bool
}

func (b *trackingBody) Read(p []byte) (int, error) {
	if b.offset >= len(b.data) {
		return 0, io.EOF
	}
	n := copy(p, b.data[b.offset:])
	b.offset += n
	b.readBytes += n
	return n, nil
}

func (b *trackingBody) Close() error {
	b.closed = true
	return nil
}

var _ io.ReadCloser = (*trackingBody)(nil)
