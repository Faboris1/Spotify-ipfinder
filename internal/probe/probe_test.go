package probe

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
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

	t.Run("empty and single item", func(t *testing.T) {
		var empty []IPResult
		SortResults(empty)
		if len(empty) != 0 {
			t.Errorf("empty len = %d; want 0", len(empty))
		}
		single := []IPResult{{IP: "1.1.1.1", PassedCount: 1}}
		SortResults(single)
		if single[0].IP != "1.1.1.1" {
			t.Errorf("single = %v; want 1.1.1.1", single)
		}
	})

	t.Run("symmetric latency failure tiebreak", func(t *testing.T) {
		a := []IPResult{
			{IP: "1.1.1.1", PassedCount: 5, LatencyFailed: true},
			{IP: "2.2.2.2", PassedCount: 5, LatencyFailed: false, Latency: 10 * time.Millisecond},
		}
		b := []IPResult{
			{IP: "2.2.2.2", PassedCount: 5, LatencyFailed: false, Latency: 10 * time.Millisecond},
			{IP: "1.1.1.1", PassedCount: 5, LatencyFailed: true},
		}
		SortResults(a)
		SortResults(b)
		if a[0].IP != "2.2.2.2" || b[0].IP != "2.2.2.2" {
			t.Errorf("expected latency-ok IP first in both orders: a=%v b=%v", a, b)
		}
	})
}

func TestStage1CheckMatchesDomainsPackage(t *testing.T) {
	var want domains.DomainCheck
	var found bool
	for _, d := range domains.DefaultDomains(false) {
		if d.Host == "open.spotify.com" {
			want = d
			found = true
			break
		}
	}
	if !found {
		t.Fatal("open.spotify.com missing from domains.DefaultDomains(false)")
	}
	if !reflect.DeepEqual(stage1Check, want) {
		t.Errorf("stage1Check = %+v; want %+v", stage1Check, want)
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
				Port:           openPort,
				Timeout:        2 * time.Second,
				Concurrency:    4,
				RootCAs:        testCertPool(t, srvOpen),
				AllowNonPublic: true,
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

	t.Run("untrusted cert rejected", func(t *testing.T) {
		srv := newLocalTLSServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>Spotify</html>"))
		})
		ip, port := serverHostPort(t, srv)
		pUntrusted := New(Options{
			Port:           port,
			Timeout:        2 * time.Second,
			AllowNonPublic: true,
		})
		aliveUntrusted, err := pUntrusted.CheckStage1(context.Background(), []string{ip})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(aliveUntrusted) != 0 {
			t.Errorf("expected untrusted cert to fail TLS verification, got alive=%v", aliveUntrusted)
		}
	})

	t.Run("geoblock marker past 8KB detected", func(t *testing.T) {
		bigGeoBody := "<html><head>" + strings.Repeat("/*css*/", 2500) + "</head><body>Not available in your country</body></html>"
		srvOpen := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(bigGeoBody))
		})
		openIP, openPort := serverHostPort(t, srvOpen)
		p := New(Options{
			Port:           openPort,
			Timeout:        2 * time.Second,
			RootCAs:        testCertPool(t, srvOpen),
			AllowNonPublic: true,
		})
		alive, err := p.CheckStage1(context.Background(), []string{openIP})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(alive) != 0 {
			t.Errorf("expected >8KB geoblock page to be rejected, got alive=%v", alive)
		}
	})

	t.Run("unrecognized Content-Encoding on geoblock fails probe", func(t *testing.T) {
		for _, enc := range []string{"br", "zstd", "deflate"} {
			t.Run(enc, func(t *testing.T) {
				srvOpen := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("Accept-Encoding") != "gzip" {
						t.Errorf("Accept-Encoding = %q; want gzip", r.Header.Get("Accept-Encoding"))
					}
					w.Header().Set("Content-Encoding", enc)
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte("compressed-bytes"))
				})
				openIP, openPort := serverHostPort(t, srvOpen)
				p := New(Options{
					Port:           openPort,
					Timeout:        2 * time.Second,
					RootCAs:        testCertPool(t, srvOpen),
					AllowNonPublic: true,
				})
				alive, err := p.CheckStage1(context.Background(), []string{openIP})
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if len(alive) != 0 {
					t.Errorf("expected Content-Encoding %q to fail geoblock probe, got alive=%v", enc, alive)
				}
			})
		}
	})

	t.Run("gzip geoblock response decompressed and checked", func(t *testing.T) {
		gzipBytes := func(s string) []byte {
			var buf bytes.Buffer
			gw := gzip.NewWriter(&buf)
			_, _ = gw.Write([]byte(s))
			_ = gw.Close()
			return buf.Bytes()
		}

		t.Run("clean gzip passes", func(t *testing.T) {
			payload := gzipBytes("<html>Spotify OK</html>")
			srvOpen := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Encoding", "gzip")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
			})
			openIP, openPort := serverHostPort(t, srvOpen)
			p := New(Options{Port: openPort, Timeout: 2 * time.Second, RootCAs: testCertPool(t, srvOpen), AllowNonPublic: true})
			alive, err := p.CheckStage1(context.Background(), []string{openIP})
			if err != nil || !slices.Equal(alive, []string{openIP}) {
				t.Errorf("alive=%v err=%v; want [%s]", alive, err, openIP)
			}
		})

		t.Run("geoblocked gzip rejected", func(t *testing.T) {
			payload := gzipBytes("<html>not available in your country</html>")
			srvOpen := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Encoding", "gzip")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
			})
			openIP, openPort := serverHostPort(t, srvOpen)
			p := New(Options{Port: openPort, Timeout: 2 * time.Second, RootCAs: testCertPool(t, srvOpen), AllowNonPublic: true})
			alive, err := p.CheckStage1(context.Background(), []string{openIP})
			if err != nil || len(alive) != 0 {
				t.Errorf("alive=%v err=%v; want empty (geoblocked gzip)", alive, err)
			}
		})
	})

	t.Run("body read error fails probe", func(t *testing.T) {
		srvOpen := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Fatal("server ResponseWriter does not implement http.Hijacker")
			}
			conn, buf, err := hj.Hijack()
			if err != nil {
				t.Fatalf("Hijack: %v", err)
			}
			// Advertise 100 bytes but close immediately after writing 5 bytes.
			_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: " + strconv.Itoa(100) + "\r\nConnection: close\r\n\r\nhello")
			_ = buf.Flush()
			_ = conn.Close()
		})
		openIP, openPort := serverHostPort(t, srvOpen)
		p := New(Options{
			Port:           openPort,
			Timeout:        2 * time.Second,
			RootCAs:        testCertPool(t, srvOpen),
			AllowNonPublic: true,
		})
		alive, err := p.CheckStage1(context.Background(), []string{openIP})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(alive) != 0 {
			t.Errorf("expected body read error to fail probe, got alive=%v", alive)
		}
	})
}

func TestProxyBypass(t *testing.T) {
	// Point HTTPS_PROXY/HTTP_PROXY/ALL_PROXY to a dead local port. Transport has Proxy: nil so probe must succeed.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")

	srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	ip, port := serverHostPort(t, srv)

	p := New(Options{
		Port:           port,
		Timeout:        2 * time.Second,
		RootCAs:        testCertPool(t, srv),
		AllowNonPublic: true,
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
		Port:           port,
		Timeout:        2 * time.Second,
		Concurrency:    8,
		LatencyProbes:  3,
		RootCAs:        testCertPool(t, srv),
		AllowNonPublic: true,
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
	if hits := latencyHits.Load(); hits != 4 {
		t.Errorf("expected exactly 4 hits to open.spotify.com (1 domain + 3 latency), got %d", hits)
	}
}

func TestLatencyEvenSamplesAndPartialFailure(t *testing.T) {
	for _, probes := range []int{2, 4} {
		t.Run("even_"+strconv.Itoa(probes), func(t *testing.T) {
			var hits atomic.Int64
			srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
			})
			ip, port := serverHostPort(t, srv)
			p := New(Options{Port: port, Timeout: 2 * time.Second, LatencyProbes: probes, RootCAs: testCertPool(t, srv), AllowNonPublic: true})
			results, err := p.FullCheck(context.Background(), []string{ip}, nil)
			if err != nil {
				t.Fatalf("FullCheck error: %v", err)
			}
			if results[0].LatencyFailed || results[0].Latency <= 0 {
				t.Errorf("unexpected latency result: %+v", results[0])
			}
			if hits.Load() != int64(probes) {
				t.Errorf("hits = %d; want %d", hits.Load(), probes)
			}
		})
	}

	t.Run("partial latency failure keeps successful samples", func(t *testing.T) {
		var seq atomic.Int64
		srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
			if seq.Add(1) == 2 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		})
		ip, port := serverHostPort(t, srv)
		p := New(Options{Port: port, Timeout: 2 * time.Second, LatencyProbes: 3, RootCAs: testCertPool(t, srv), AllowNonPublic: true})
		results, err := p.FullCheck(context.Background(), []string{ip}, nil)
		if err != nil {
			t.Fatalf("FullCheck error: %v", err)
		}
		if results[0].LatencyFailed || results[0].Latency <= 0 {
			t.Errorf("expected partial failure to still yield valid latency, got %+v", results[0])
		}
	})
}

func TestFullCheckConcurrencyBoundAndStage1Canonicalize(t *testing.T) {
	var inFlight, maxInFlight atomic.Int64
	srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com", "api.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		inFlight.Add(-1)
		if r.Host == "api.spotify.com" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	ip, port := serverHostPort(t, srv)
	p := New(Options{
		Port:           port,
		Timeout:        2 * time.Second,
		Concurrency:    2,
		LatencyProbes:  2,
		RootCAs:        testCertPool(t, srv),
		AllowNonPublic: true,
	})

	// CheckStage1 canonicalizes whitespace-padded IP strings.
	alive, err := p.CheckStage1(context.Background(), []string{"  " + ip + "  "})
	if err != nil || !slices.Equal(alive, []string{ip}) {
		t.Fatalf("CheckStage1 canonicalize: alive=%v err=%v want [%s]", alive, err, ip)
	}

	checks := []domains.DomainCheck{
		{Host: "open.spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200}},
		{Host: "api.spotify.com", Path: "/v1/me", Method: http.MethodGet, ExpectedCodes: []int{401}},
	}
	aliasIPs := startLoopbackAliases(t, srv, port, 2)
	res, err := p.FullCheck(context.Background(), aliasIPs, checks)
	if err != nil || len(res) != 2 {
		t.Fatalf("FullCheck: len=%d err=%v", len(res), err)
	}
	if maxInFlight.Load() > 2 {
		t.Errorf("max in-flight probes = %d; want <= Concurrency (2)", maxInFlight.Load())
	}

	// Verify zero-alloc ASCII fold matching handles mixed case and edge cases.
	if !isGeoBlocked("https://open.spotify.com/GeoBlock", nil) {
		t.Error("expected mixed-case Location /GeoBlock detected")
	}
	if !isGeoBlocked("", []byte("prefix NOT AVAILABLE IN YOUR COUNTRY suffix")) {
		t.Error("expected uppercase body marker detected")
	}
	if isGeoBlocked("https://open.spotify.com/ok", []byte("clean spotify body")) {
		t.Error("unexpected geoblock false positive")
	}
}

func TestMidRunCancellation(t *testing.T) {
	t.Run("CheckStage1", func(t *testing.T) {
		started := make(chan struct{})
		var once sync.Once
		srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
			once.Do(func() { close(started) })
			<-r.Context().Done()
		})
		ip, port := serverHostPort(t, srv)
		p := New(Options{Port: port, Timeout: 5 * time.Second, Concurrency: 1, RootCAs: testCertPool(t, srv), AllowNonPublic: true})

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			_, err := p.CheckStage1(ctx, []string{ip, ip})
			done <- err
		}()

		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for probe request")
		}
		cancel()

		select {
		case err := <-done:
			if err != context.Canceled {
				t.Errorf("err = %v; want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for CheckStage1 to exit")
		}
	})

	t.Run("FullCheck", func(t *testing.T) {
		started := make(chan struct{})
		var once sync.Once
		srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
			once.Do(func() { close(started) })
			<-r.Context().Done()
		})
		ip, port := serverHostPort(t, srv)
		p := New(Options{Port: port, Timeout: 5 * time.Second, Concurrency: 1, LatencyProbes: 2, RootCAs: testCertPool(t, srv), AllowNonPublic: true})

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			_, err := p.FullCheck(ctx, []string{ip}, []domains.DomainCheck{stage1Check, stage1Check})
			done <- err
		}()

		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for probe request")
		}
		cancel()

		select {
		case err := <-done:
			if err != context.Canceled {
				t.Errorf("err = %v; want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for FullCheck to exit")
		}
	})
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
		Port:           port,
		Timeout:        2 * time.Second,
		LatencyProbes:  3,
		RootCAs:        testCertPool(t, srv),
		AllowNonPublic: true,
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

func TestHasPassedDomain(t *testing.T) {
	r := IPResult{
		PassedDomains: []string{"open.spotify.com", "Misc.SCDN.co"},
	}
	tests := []struct {
		host string
		want bool
	}{
		{"open.spotify.com", true},
		{"OPEN.SPOTIFY.COM", true},
		{"misc.scdn.co", true},
		{"accounts.spotify.com", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := r.HasPassedDomain(tt.host); got != tt.want {
			t.Errorf("HasPassedDomain(%q) = %v; want %v", tt.host, got, tt.want)
		}
	}
	var empty IPResult
	if empty.HasPassedDomain("open.spotify.com") {
		t.Error("empty IPResult.HasPassedDomain returned true; want false")
	}
}

func TestProgressCallbacks(t *testing.T) {
	var hitCount atomic.Int64
	srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com", "api.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "open.spotify.com" {
			// Alternate 200 and 500 during Stage 1 checks to verify alive count increments accurately.
			if r.URL.Path == "/" && hitCount.Add(1)%2 == 0 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	_, port := serverHostPort(t, srv)

	var s1Calls, s1LastDone, s1LastTotal, s1LastAlive atomic.Int64
	var s2Calls, s2LastDone, s2LastTotal atomic.Int64

	p := New(Options{
		Port:           port,
		Timeout:        2 * time.Second,
		Concurrency:    1,
		LatencyProbes:  1,
		RootCAs:        testCertPool(t, srv),
		AllowNonPublic: true,
		OnStage1Progress: func(done, total, alive int) {
			s1Calls.Add(1)
			s1LastDone.Store(int64(done))
			s1LastTotal.Store(int64(total))
			s1LastAlive.Store(int64(alive))
		},
		OnStage2Progress: func(done, total int) {
			s2Calls.Add(1)
			s2LastDone.Store(int64(done))
			s2LastTotal.Store(int64(total))
		},
	})

	ips := startLoopbackAliases(t, srv, port, 4)
	alive, err := p.CheckStage1(context.Background(), ips)
	if err != nil {
		t.Fatalf("CheckStage1 error: %v", err)
	}
	if s1Calls.Load() != int64(len(ips)) {
		t.Errorf("stage1 calls = %d; want %d", s1Calls.Load(), len(ips))
	}
	if s1LastDone.Load() != int64(len(ips)) || s1LastTotal.Load() != int64(len(ips)) {
		t.Errorf("stage1 done/total = %d/%d; want %d/%d", s1LastDone.Load(), s1LastTotal.Load(), len(ips), len(ips))
	}
	if s1LastAlive.Load() != int64(len(alive)) {
		t.Errorf("stage1 alive = %d; want %d", s1LastAlive.Load(), len(alive))
	}

	checks := []domains.DomainCheck{
		{Host: "open.spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200}},
		{Host: "api.spotify.com", Path: "/v1/me", Method: http.MethodGet, ExpectedCodes: []int{401}},
	}
	if _, err := p.FullCheck(context.Background(), alive, checks); err != nil {
		t.Fatalf("FullCheck error: %v", err)
	}
	wantS2 := int64(len(alive) * (len(checks) + p.opts.LatencyProbes))
	if s2Calls.Load() != wantS2 {
		t.Errorf("stage2 calls = %d; want %d", s2Calls.Load(), wantS2)
	}
	if s2LastDone.Load() != wantS2 || s2LastTotal.Load() != wantS2 {
		t.Errorf("stage2 done/total = %d/%d; want %d/%d", s2LastDone.Load(), s2LastTotal.Load(), wantS2, wantS2)
	}
}

func startLoopbackAliases(t *testing.T, primary *httptest.Server, port string, count int) []string {
	t.Helper()
	ips := []string{"127.0.0.1"}
	for i := 2; i <= count; i++ {
		aliasIP := "127.0.0." + string(rune('0'+i))
		ln, err := net.Listen("tcp4", aliasIP+":"+port)
		if err != nil {
			t.Fatalf("listen %s:%s: %v", aliasIP, port, err)
		}
		s := httptest.NewUnstartedServer(primary.Config.Handler)
		s.Listener = ln
		s.TLS = primary.TLS
		s.StartTLS()
		t.Cleanup(s.Close)
		ips = append(ips, aliasIP)
	}
	return ips
}

func TestProbeDomainMeasuresTCPConnectRTT(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(250 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)

	ip, port := serverHostPort(t, srv)
	p := New(Options{
		Port:           port,
		Timeout:        2 * time.Second,
		RootCAs:        testCertPool(t, srv),
		AllowNonPublic: true,
	})
	check := domains.DomainCheck{
		Host:          "example.com",
		Path:          "/",
		Method:        http.MethodGet,
		ExpectedCodes: []int{http.StatusOK},
	}

	ok, elapsed := p.probeDomain(context.Background(), ip, check)
	if !ok {
		t.Fatalf("probeDomain returned ok=false; want true")
	}
	if elapsed <= 0 || elapsed >= 150*time.Millisecond {
		t.Errorf("probeDomain elapsed = %v; want (0, 150ms) measuring TCP connect RTT, not 250ms HTTP sleep", elapsed)
	}
}

func TestRejectsNonPublicAndMalformedIPs(t *testing.T) {
	var hits atomic.Int64
	srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	ip, port := serverHostPort(t, srv)
	p := New(Options{
		Port:        port,
		Timeout:     time.Second,
		Concurrency: 2,
		RootCAs:     testCertPool(t, srv),
	})

	bad := []string{ip, "10.0.0.1", "169.254.169.254", "::1", "not-an-ip"}
	var s1Done, s2Done atomic.Int64
	p.opts.OnStage1Progress = func(_, _, _ int) { s1Done.Add(1) }
	p.opts.OnStage2Progress = func(_, _ int) { s2Done.Add(1) }

	alive, err := p.CheckStage1(context.Background(), bad)
	if err != nil {
		t.Fatalf("CheckStage1 error: %v", err)
	}
	if len(alive) != 0 {
		t.Errorf("CheckStage1 allowed non-public/invalid IPs: %v", alive)
	}
	if s1Done.Load() != int64(len(bad)) {
		t.Errorf("stage1 progress = %d; want %d", s1Done.Load(), len(bad))
	}

	checks := []domains.DomainCheck{{Host: "open.spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200}}}
	res, err := p.FullCheck(context.Background(), bad, checks)
	if err != nil {
		t.Fatalf("FullCheck error: %v", err)
	}
	if len(res) != len(bad) {
		t.Fatalf("FullCheck len = %d; want %d", len(res), len(bad))
	}
	for _, r := range res {
		if r.PassedCount != 0 || !r.LatencyFailed || len(r.FailedDomains) != 1 {
			t.Errorf("expected failed result for %q, got %+v", r.IP, r)
		}
	}
	if s2Done.Load() != int64(len(bad)*(len(checks)+p.opts.LatencyProbes)) {
		t.Errorf("stage2 progress = %d; want %d", s2Done.Load(), len(bad)*(len(checks)+p.opts.LatencyProbes))
	}
	if hits.Load() != 0 {
		t.Errorf("server received %d hits; want 0 when AllowNonPublic is false", hits.Load())
	}
}

func TestGeoBlockEmptyGzipAndLocationShortCircuit(t *testing.T) {
	t.Run("307 empty gzip body passes", func(t *testing.T) {
		srv := newLocalTLSServerWithCert(t, []string{"accounts.spotify.com"}, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Location", "https://accounts.spotify.com/en/login")
			w.WriteHeader(http.StatusTemporaryRedirect)
		})
		ip, port := serverHostPort(t, srv)
		p := New(Options{Port: port, Timeout: 2 * time.Second, RootCAs: testCertPool(t, srv), AllowNonPublic: true})
		check := domains.DomainCheck{Host: "accounts.spotify.com", Path: "/login", Method: http.MethodGet, ExpectedCodes: []int{200, 307}, CheckGeoBlock: true}
		if ok, _ := p.probeDomain(context.Background(), ip, check); !ok {
			t.Fatal("expected 307 with empty gzip body to pass")
		}
	})

	t.Run("geoblock location short-circuits before invalid gzip body", func(t *testing.T) {
		srv := newLocalTLSServerWithCert(t, []string{"accounts.spotify.com"}, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Location", "https://accounts.spotify.com/unavailable")
			w.WriteHeader(http.StatusTemporaryRedirect)
			_, _ = w.Write([]byte("not-gzip"))
		})
		ip, port := serverHostPort(t, srv)
		p := New(Options{Port: port, Timeout: 2 * time.Second, RootCAs: testCertPool(t, srv), AllowNonPublic: true})
		check := domains.DomainCheck{Host: "accounts.spotify.com", Path: "/login", Method: http.MethodGet, ExpectedCodes: []int{200, 307}, CheckGeoBlock: true}
		if ok, _ := p.probeDomain(context.Background(), ip, check); ok {
			t.Fatal("expected geoblocked Location to fail probe")
		}
	})

	t.Run("oversized compressed gzip stream capped", func(t *testing.T) {
		// Write >128KB of valid gzip data (random-ish or incompressible? Use large repeated headers/frames:
		// a gzip stream whose compressed length exceeds maxGeoBlockBodyBytes*2 fails with unexpected EOF).
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		// Write pseudo-random bytes so compressed size exceeds 128KB.
		payload := make([]byte, maxGeoBlockBodyBytes*3)
		for i := range payload {
			payload[i] = byte((i*31 + 17) ^ (i >> 3))
		}
		_, _ = gw.Write(payload)
		_ = gw.Close()
		compressed := buf.Bytes()
		if len(compressed) <= maxGeoBlockBodyBytes*2 {
			// Ensure compressed payload actually exceeds the cap by padding with a second gzip member.
			pad := make([]byte, maxGeoBlockBodyBytes*2)
			for i := range pad {
				pad[i] = byte((i*73 + i>>5) ^ (i * 13))
			}
			var buf2 bytes.Buffer
			gw2, _ := gzip.NewWriterLevel(&buf2, gzip.NoCompression)
			_, _ = gw2.Write(pad)
			_ = gw2.Close()
			compressed = append(compressed, buf2.Bytes()...)
		}
		resp := &http.Response{
			Header: http.Header{"Content-Encoding": []string{"gzip"}},
			Body:   io.NopCloser(bytes.NewReader(compressed)),
		}
		defer func() { _ = resp.Body.Close() }()
		if _, err := readGeoBlockBodyInto(resp, make([]byte, maxGeoBlockBodyBytes)); err != nil && err != io.ErrUnexpectedEOF {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestMeasurePings(t *testing.T) {
	t.Run("empty input returns nil", func(t *testing.T) {
		p := New(Options{})
		if got := p.MeasurePings(context.Background(), nil); got != nil {
			t.Fatalf("MeasurePings(nil) = %v; want nil", got)
		}
	})

	t.Run("healthy deduplicated and skips non-public", func(t *testing.T) {
		var hits atomic.Int64
		srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>Spotify</html>"))
		})
		ip, port := serverHostPort(t, srv)
		p := New(Options{
			Port:           port,
			Timeout:        2 * time.Second,
			Concurrency:    4,
			RootCAs:        testCertPool(t, srv),
			AllowNonPublic: true,
		})
		got := p.MeasurePings(context.Background(), []string{ip, ip, "invalid", " " + ip + " "})
		if len(got) != 1 || got[ip] <= 0 {
			t.Fatalf("MeasurePings = %v; want single positive entry for %s", got, ip)
		}
		if hits.Load() != 1 {
			t.Fatalf("hits = %d; want 1 after deduplication", hits.Load())
		}
	})

	t.Run("skips disallowed non-public IPs", func(t *testing.T) {
		var hits atomic.Int64
		srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
		})
		ip, port := serverHostPort(t, srv)
		p := New(Options{
			Port:        port,
			Timeout:     time.Second,
			Concurrency: 2,
			RootCAs:     testCertPool(t, srv),
		})
		got := p.MeasurePings(context.Background(), []string{ip, "10.0.0.1", "169.254.169.254", "::1", "not-an-ip"})
		if got != nil {
			t.Fatalf("MeasurePings = %v; want nil for disallowed/invalid IPs", got)
		}
		if hits.Load() != 0 {
			t.Fatalf("hits = %d; want 0", hits.Load())
		}
	})

	t.Run("omits 500 and geoblocked responses", func(t *testing.T) {
		cases := []struct {
			name   string
			status int
			body   string
		}{
			{"500", http.StatusInternalServerError, "err"},
			{"geoblock", http.StatusOK, "not available in your country"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				})
				ip, port := serverHostPort(t, srv)
				p := New(Options{
					Port:           port,
					Timeout:        2 * time.Second,
					Concurrency:    2,
					RootCAs:        testCertPool(t, srv),
					AllowNonPublic: true,
				})
				if got := p.MeasurePings(context.Background(), []string{ip}); got != nil {
					t.Fatalf("MeasurePings(%s) = %v; want nil", tc.name, got)
				}
			})
		}
	})

	t.Run("context cancelled returns nil before results", func(t *testing.T) {
		srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		})
		ip, port := serverHostPort(t, srv)
		p := New(Options{
			Port:           port,
			Timeout:        5 * time.Second,
			Concurrency:    2,
			RootCAs:        testCertPool(t, srv),
			AllowNonPublic: true,
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if got := p.MeasurePings(ctx, []string{ip}); got != nil {
			t.Fatalf("MeasurePings(canceled) = %v; want nil", got)
		}
	})

	t.Run("mid-run cancellation returns nil when no probes succeeded", func(t *testing.T) {
		started := make(chan struct{})
		var once sync.Once
		srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
			once.Do(func() { close(started) })
			<-r.Context().Done()
		})
		ip, port := serverHostPort(t, srv)
		p := New(Options{
			Port:           port,
			Timeout:        5 * time.Second,
			Concurrency:    1,
			RootCAs:        testCertPool(t, srv),
			AllowNonPublic: true,
		})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan map[string]time.Duration, 1)
		go func() {
			done <- p.MeasurePings(ctx, []string{ip})
		}()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for probe")
		}
		cancel()
		select {
		case got := <-done:
			if got != nil {
				t.Fatalf("MeasurePings(mid-cancel) = %v; want nil", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for MeasurePings exit")
		}
	})
}

func TestStage1ProgressMonotonic(t *testing.T) {
	const workers = 32
	const perWorker = 20
	const total = workers * perWorker

	var prevDone, prevAlive int
	var calls int
	p := New(Options{
		OnStage1Progress: func(done, gotTotal, alive int) {
			calls++
			if gotTotal != total {
				t.Errorf("total = %d; want %d", gotTotal, total)
			}
			if done != prevDone+1 {
				t.Errorf("done jumped from %d to %d", prevDone, done)
			}
			if alive < prevAlive || alive > done {
				t.Errorf("invalid progress snapshot: done=%d alive=%d prevAlive=%d", done, alive, prevAlive)
			}
			prevDone = done
			prevAlive = alive
		},
	})
	var progress stage1Progress
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range perWorker {
				p.reportStage1(&progress, total, (id+i)%2 == 0)
			}
		}(w)
	}
	wg.Wait()
	if calls != total || prevDone != total || prevAlive != total/2 {
		t.Fatalf("final state: calls=%d done=%d alive=%d; want %d/%d/%d", calls, prevDone, prevAlive, total, total, total/2)
	}
}

func TestCheckStage1AndFullCheckDeduplicateIPs(t *testing.T) {
	var s1Hits, s2Hits atomic.Int64
	srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, _ *http.Request) {
		s1Hits.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	ip, port := serverHostPort(t, srv)
	p := New(Options{
		Port:           port,
		Timeout:        2 * time.Second,
		Concurrency:    2,
		LatencyProbes:  1,
		RootCAs:        testCertPool(t, srv),
		AllowNonPublic: true,
		OnStage2Progress: func(_, _ int) {
			s2Hits.Add(1)
		},
	})
	dups := []string{ip, " " + ip + " ", ip}
	alive, err := p.CheckStage1(context.Background(), dups)
	if err != nil {
		t.Fatalf("CheckStage1: %v", err)
	}
	if len(alive) != 1 || s1Hits.Load() != 1 {
		t.Fatalf("alive=%v hits=%d; want 1 deduplicated IP and 1 hit", alive, s1Hits.Load())
	}
	checks := []domains.DomainCheck{{Host: "open.spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200}}}
	res, err := p.FullCheck(context.Background(), dups, checks)
	if err != nil {
		t.Fatalf("FullCheck: %v", err)
	}
	if len(res) != 1 || s2Hits.Load() != 2 {
		t.Fatalf("res=%d s2Hits=%d; want 1 result and 2 probes", len(res), s2Hits.Load())
	}
}

func TestMeasurePingsMidRunCancelAfterSuccess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var hits atomic.Int64
	srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusOK)
			cancel()
			return
		}
		<-r.Context().Done()
	})
	_, port := serverHostPort(t, srv)
	ips := startLoopbackAliases(t, srv, port, 2)
	p := New(Options{Port: port, Timeout: 2 * time.Second, Concurrency: 1, RootCAs: testCertPool(t, srv), AllowNonPublic: true})
	if got := p.MeasurePings(ctx, ips); got != nil {
		t.Fatalf("MeasurePings = %v; want nil after mid-run cancel", got)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d; want 1", hits.Load())
	}
}

func TestIsValidProbeURL(t *testing.T) {
	valid := []string{"https://example.com/", "http://example.com:8080/ok"}
	for _, u := range valid {
		if !isValidProbeURL(u) {
			t.Errorf("isValidProbeURL(%q) = false; want true", u)
		}
	}
	invalid := []string{
		"",
		"ftp://example.com/",
		"file:///etc/hosts",
		"https://user:pass@example.com/",
		"https:///nohost",
		"https://example.com/\x00bad",
		"https:opaque",
	}
	for _, u := range invalid {
		if isValidProbeURL(u) {
			t.Errorf("isValidProbeURL(%q) = true; want false", u)
		}
	}
}

func TestGzipReaderPoolReuse(t *testing.T) {
	var gz bytes.Buffer
	gw := gzip.NewWriter(&gz)
	_, _ = gw.Write([]byte("hello pooled gzip"))
	_ = gw.Close()
	buf := make([]byte, maxGeoBlockBodyBytes)

	// Valid gzip.
	n, err := readGeoBlockBodyInto(&http.Response{
		Header: http.Header{"Content-Encoding": []string{"gzip"}},
		Body:   io.NopCloser(bytes.NewReader(gz.Bytes())),
	}, buf)
	if err != nil || string(buf[:n]) != "hello pooled gzip" {
		t.Fatalf("valid gzip: n=%d err=%v body=%q", n, err, buf[:n])
	}
	// Empty gzip body.
	n, err = readGeoBlockBodyInto(&http.Response{
		Header: http.Header{"Content-Encoding": []string{"gzip"}},
		Body:   io.NopCloser(bytes.NewReader(nil)),
	}, buf)
	if err != nil || n != 0 {
		t.Fatalf("empty gzip: n=%d err=%v", n, err)
	}
	// Corrupt gzip body.
	if _, err := readGeoBlockBodyInto(&http.Response{
		Header: http.Header{"Content-Encoding": []string{"gzip"}},
		Body:   io.NopCloser(bytes.NewReader([]byte("not gzip"))),
	}, buf); err == nil {
		t.Fatal("expected error for corrupt gzip")
	}
	// Valid gzip again after empty & corrupt.
	n, err = readGeoBlockBodyInto(&http.Response{
		Header: http.Header{"Content-Encoding": []string{"gzip"}},
		Body:   io.NopCloser(bytes.NewReader(gz.Bytes())),
	}, buf)
	if err != nil || string(buf[:n]) != "hello pooled gzip" {
		t.Fatalf("post-error gzip: n=%d err=%v body=%q", n, err, buf[:n])
	}
}

func TestTCPTrackerMeasuresOnlySuccessfulDial(t *testing.T) {
	srv := newLocalTLSServerWithCert(t, []string{"open.spotify.com"}, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	ip, port := serverHostPort(t, srv)
	dialer := &net.Dialer{Timeout: time.Second, KeepAlive: -1}
	var tracker tcpRTTTracker
	// Simulate slow DNS lookup before dialing.
	fallbackStart := time.Now().Add(-500 * time.Millisecond)
	conn, err := tracker.dial(context.Background(), dialer, net.JoinHostPort(ip, port))
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	_ = conn.Close()
	if got := tracker.elapsed(fallbackStart); got <= 0 || got >= 100*time.Millisecond {
		t.Fatalf("elapsed = %v; want pure TCP connect RTT << 500ms", got)
	}
}
