package probe

import (
	"context"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Faboris1/zapret-spotify-ipfinder-go/internal/domains"
)

func testCertPool(t *testing.T, srv *httptest.Server) *x509.CertPool {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return pool
}

func serverHostPort(t *testing.T, srv *httptest.Server) (string, string) {
	t.Helper()
	host, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", srv.Listener.Addr().String(), err)
	}
	return host, port
}

func newLocalTLSServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.EnableHTTP2 = false
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func TestSortResults(t *testing.T) {
	results := []IPResult{
		{IP: "2.2.2.2", PassedCount: 10, LatencyFailed: true, Latency: 0},
		{IP: "3.3.3.3", PassedCount: 10, LatencyFailed: false, Latency: 50 * time.Millisecond},
		{IP: "1.1.1.1", PassedCount: 10, LatencyFailed: false, Latency: 50 * time.Millisecond},
		{IP: "4.4.4.4", PassedCount: 10, LatencyFailed: false, Latency: 20 * time.Millisecond},
		{IP: "5.5.5.5", PassedCount: 15, LatencyFailed: true, Latency: 0},
		{IP: "6.6.6.6", PassedCount: 15, LatencyFailed: false, Latency: 100 * time.Millisecond},
		{IP: "7.7.7.7", PassedCount: 10, LatencyFailed: true, Latency: 0},
	}

	SortResults(results)

	want := []string{
		"6.6.6.6", // 15, ok, 100ms
		"5.5.5.5", // 15, failed latency
		"4.4.4.4", // 10, ok, 20ms
		"1.1.1.1", // 10, ok, 50ms, IP asc
		"3.3.3.3", // 10, ok, 50ms, IP asc
		"2.2.2.2", // 10, failed latency, IP asc
		"7.7.7.7", // 10, failed latency, IP asc
	}

	got := make([]string, len(results))
	for i, r := range results {
		got[i] = r.IP
	}
	if !slices.Equal(got, want) {
		t.Errorf("SortResults order = %v; want %v", got, want)
	}
}

func TestNewDefaults(t *testing.T) {
	p := New(Options{})
	if p == nil {
		t.Fatal("New(Options{}) returned nil")
	}
	if p.opts.Concurrency != 32 {
		t.Errorf("Concurrency = %d; want 32", p.opts.Concurrency)
	}
	if p.opts.Timeout != 4*time.Second {
		t.Errorf("Timeout = %v; want 4s", p.opts.Timeout)
	}
	if p.opts.LatencyProbes != 3 {
		t.Errorf("LatencyProbes = %d; want 3", p.opts.LatencyProbes)
	}
	if p.opts.Port != "443" {
		t.Errorf("Port = %q; want 443", p.opts.Port)
	}
}

func TestCheckStage1(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		location  string
		body      string
		wantAlive bool
	}{
		{name: "ok 200", status: http.StatusOK, body: "<html>Spotify</html>", wantAlive: true},
		{name: "non-200 status", status: http.StatusForbidden, body: "forbidden", wantAlive: false},
		{name: "redirect not followed", status: http.StatusFound, location: "https://example.com", wantAlive: false},
		{name: "geoblock body", status: http.StatusOK, body: "Spotify is Not Available In Your Country right now", wantAlive: false},
		{name: "geoblock location /unavailable", status: http.StatusOK, location: "https://open.spotify.com/unavailable", wantAlive: false},
		{name: "geoblock location /geoblock", status: http.StatusOK, location: "https://open.spotify.com/geoblock", wantAlive: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newLocalTLSServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("method = %s; want GET", r.Method)
				}
				if tt.location != "" {
					w.Header().Set("Location", tt.location)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			ip, port := serverHostPort(t, srv)

			// Verify TLS ServerName fails against standard cert for "open.spotify.com" when cert is only for 127.0.0.1.
			// httptest TLS cert has IP SAN 127.0.0.1 and DNS SAN example.com; we verify CheckStage1 performs
			// real TLS cert verification by asserting an untrusted RootCAs rejects it.
			pUntrusted := New(Options{
				Port:    port,
				Timeout: 2 * time.Second,
			})
			aliveUntrusted, err := pUntrusted.CheckStage1(context.Background(), []string{ip})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(aliveUntrusted) != 0 {
				t.Errorf("expected untrusted cert to fail TLS verification, got alive=%v", aliveUntrusted)
			}

			// Now generate a cert for open.spotify.com via custom server helper.
			srvOpen := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("method = %s; want GET", r.Method)
				}
				if tt.location != "" {
					w.Header().Set("Location", tt.location)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			openIP, openPort := serverHostPort(t, srvOpen)
			p := New(Options{
				Port:        openPort,
				Timeout:     2 * time.Second,
				Concurrency: 4,
				RootCAs:     testCertPool(t, srvOpen),
			})

			alive, err := p.CheckStage1(context.Background(), []string{openIP})
			if err != nil {
				t.Fatalf("CheckStage1 error: %v", err)
			}
			gotAlive := len(alive) == 1 && alive[0] == openIP
			if gotAlive != tt.wantAlive {
				t.Errorf("alive = %v (gotAlive=%v); want %v", alive, gotAlive, tt.wantAlive)
			}
		})
	}
}

func TestProxyBypass(t *testing.T) {
	// Point HTTPS_PROXY/HTTP_PROXY to a dead local port. Transport has Proxy: nil so probe must succeed.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")

	srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	ip, port := serverHostPort(t, srv)

	p := New(Options{
		Port:    port,
		Timeout: 2 * time.Second,
		RootCAs: testCertPool(t, srv),
	})
	alive, err := p.CheckStage1(context.Background(), []string{ip})
	if err != nil {
		t.Fatalf("CheckStage1 error: %v", err)
	}
	if !slices.Equal(alive, []string{ip}) {
		t.Errorf("alive = %v; want [%s] (HTTPS_PROXY should be bypassed)", alive, ip)
	}
}

func TestFullCheck(t *testing.T) {
	hosts := []string{
		"open.spotify.com",
		"accounts.spotify.com",
		"api.spotify.com",
		"spotify.com",
		"i.scdn.co",
	}

	var latencyHits atomic.Int64
	srv := newLocalTLSServerWithCert(t, hosts, func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case "open.spotify.com":
			latencyHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("welcome to spotify"))
		case "accounts.spotify.com":
			// Simulate geo-block on /login
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("Sorry, not available in your country"))
		case "api.spotify.com":
			if r.URL.Path == "/v1/me" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case "spotify.com":
			// Redirect must NOT be followed; 301 counts as pass.
			w.Header().Set("Location", "https://open.spotify.com/")
			w.WriteHeader(http.StatusMovedPermanently)
		case "i.scdn.co":
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusMethodNotAllowed)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	ip, port := serverHostPort(t, srv)

	checks := []domains.DomainCheck{
		{Host: "open.spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200}, CheckGeoBlock: true},
		{Host: "accounts.spotify.com", Path: "/login", Method: http.MethodGet, ExpectedCodes: []int{200, 307}, CheckGeoBlock: true},
		{Host: "api.spotify.com", Path: "/v1/me", Method: http.MethodGet, ExpectedCodes: []int{401}},
		{Host: "spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{301, 302, 303, 307, 308}},
		{Host: "i.scdn.co", Path: "/image/x", Method: http.MethodHead, ExpectedCodes: []int{200}},
	}

	p := New(Options{
		Port:          port,
		Timeout:       2 * time.Second,
		Concurrency:   8,
		LatencyProbes: 3,
		RootCAs:       testCertPool(t, srv),
	})

	results, err := p.FullCheck(context.Background(), []string{ip}, checks)
	if err != nil {
		t.Fatalf("FullCheck error: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("len(results) = %d; want 1", len(results))
	}

	res := results[0]
	if res.IP != ip {
		t.Errorf("IP = %q; want %q", res.IP, ip)
	}
	if res.TotalDomains != 5 {
		t.Errorf("TotalDomains = %d; want 5", res.TotalDomains)
	}
	if res.PassedCount != 4 {
		t.Errorf("PassedCount = %d; want 4 (passed=%v failed=%v)", res.PassedCount, res.PassedDomains, res.FailedDomains)
	}
	wantPassed := []string{"open.spotify.com", "api.spotify.com", "spotify.com", "i.scdn.co"}
	if !slices.Equal(res.PassedDomains, wantPassed) {
		t.Errorf("PassedDomains = %v; want %v", res.PassedDomains, wantPassed)
	}
	wantFailed := []string{"accounts.spotify.com"}
	if !slices.Equal(res.FailedDomains, wantFailed) {
		t.Errorf("FailedDomains = %v; want %v", res.FailedDomains, wantFailed)
	}
	if res.LatencyFailed {
		t.Errorf("LatencyFailed = true; want false")
	}
	if res.Latency <= 0 {
		t.Errorf("Latency = %v; want > 0", res.Latency)
	}
	if hits := latencyHits.Load(); hits < 4 {
		t.Errorf("expected at least 4 hits to open.spotify.com (1 domain + 3 latency), got %d", hits)
	}
}

func TestFullCheckAllLatencyProbesFail(t *testing.T) {
	srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com", "api.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "open.spotify.com" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	ip, port := serverHostPort(t, srv)

	checks := []domains.DomainCheck{
		{Host: "api.spotify.com", Path: "/v1/me", Method: http.MethodGet, ExpectedCodes: []int{401}},
	}

	p := New(Options{
		Port:          port,
		Timeout:       2 * time.Second,
		LatencyProbes: 3,
		RootCAs:       testCertPool(t, srv),
	})

	results, err := p.FullCheck(context.Background(), []string{ip}, checks)
	if err != nil {
		t.Fatalf("FullCheck error: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("len(results) = %d; want 1", len(results))
	}
	if !results[0].LatencyFailed {
		t.Error("LatencyFailed = false; want true when all latency probes fail")
	}
	if results[0].Latency != 0 {
		t.Errorf("Latency = %v; want 0 when LatencyFailed is true", results[0].Latency)
	}
	if results[0].PassedCount != 1 {
		t.Errorf("PassedCount = %d; want 1", results[0].PassedCount)
	}
}

func TestContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	p := New(Options{Timeout: time.Second})

	if _, err := p.CheckStage1(ctx, []string{"127.0.0.1"}); err == nil {
		t.Error("CheckStage1 with canceled ctx returned nil error")
	}
	if _, err := p.FullCheck(ctx, []string{"127.0.0.1"}, nil); err == nil {
		t.Error("FullCheck with canceled ctx returned nil error")
	}
}

func TestCheckStage1Empty(t *testing.T) {
	p := New(Options{})
	alive, err := p.CheckStage1(context.Background(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(alive) != 0 {
		t.Errorf("alive = %v; want empty", alive)
	}
}

func TestFullCheckEmpty(t *testing.T) {
	p := New(Options{})
	results, err := p.FullCheck(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("results = %v; want empty", results)
	}
}
