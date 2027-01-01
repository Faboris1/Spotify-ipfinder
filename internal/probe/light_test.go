package probe

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
)

func lightTestHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Host {
	case "open.spotify.com":
		_, _ = w.Write([]byte("welcome"))
	case "api.spotify.com":
		w.WriteHeader(http.StatusUnauthorized)
	case "accounts.spotify.com":
		w.WriteHeader(http.StatusTemporaryRedirect)
	case "misc.scdn.co":
		w.WriteHeader(http.StatusOK)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

var lightHosts = []string{"open.spotify.com", "api.spotify.com", "accounts.spotify.com", "misc.scdn.co"}

func TestLightCheckWithIP(t *testing.T) {
	srv := newLocalTLSServerWithCert(t, lightHosts, lightTestHandler)
	ip, port := serverHostPort(t, srv)
	p := New(Options{Port: port, Timeout: 2 * time.Second, RootCAs: testCertPool(t, srv), AllowNonPublic: true})

	ok, lat := p.LightCheck(context.Background(), ip, domains.LightCheckDomains())
	if !ok {
		t.Fatal("LightCheck = false; want true")
	}
	if lat <= 0 {
		t.Errorf("latency = %v; want > 0", lat)
	}
}

func TestLightCheckOneFails(t *testing.T) {
	srv := newLocalTLSServerWithCert(t, lightHosts, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "api.spotify.com" {
			w.WriteHeader(http.StatusOK)
			return
		}
		lightTestHandler(w, r)
	})
	ip, port := serverHostPort(t, srv)
	p := New(Options{Port: port, Timeout: 2 * time.Second, RootCAs: testCertPool(t, srv), AllowNonPublic: true})

	ok, lat := p.LightCheck(context.Background(), ip, domains.LightCheckDomains())
	if ok {
		t.Error("LightCheck = true; want false when api.spotify.com returns 200")
	}
	if lat <= 0 {
		t.Errorf("latency = %v; want positive RTT despite failure", lat)
	}
}

func TestLightCheckGeoBlocked(t *testing.T) {
	srv := newLocalTLSServerWithCert(t, lightHosts, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "open.spotify.com" {
			_, _ = w.Write([]byte("not available in your country"))
			return
		}
		lightTestHandler(w, r)
	})
	ip, port := serverHostPort(t, srv)
	p := New(Options{Port: port, Timeout: 2 * time.Second, RootCAs: testCertPool(t, srv), AllowNonPublic: true})

	if ok, _ := p.LightCheck(context.Background(), ip, domains.LightCheckDomains()); ok {
		t.Error("LightCheck = true; want false for geo-blocked open.spotify.com")
	}
}

func TestLightCheckLatencyFallsBackToFirstPositive(t *testing.T) {
	srv := newLocalTLSServerWithCert(t, lightHosts, lightTestHandler)
	ip, port := serverHostPort(t, srv)
	p := New(Options{Port: port, Timeout: 2 * time.Second, RootCAs: testCertPool(t, srv), AllowNonPublic: true})

	checks := []domains.DomainCheck{
		{Host: "api.spotify.com", Path: "/v1/me", Method: http.MethodGet, ExpectedCodes: []int{401}},
		{Host: "misc.scdn.co", Path: "/", Method: http.MethodHead, ExpectedCodes: []int{200}},
	}
	ok, lat := p.LightCheck(context.Background(), ip, checks)
	if !ok || lat <= 0 {
		t.Errorf("LightCheck = (%v, %v); want (true, >0)", ok, lat)
	}
}

func TestLightCheckSystemDNS(t *testing.T) {
	srv := newLocalTLSServerWithCert(t, []string{"localhost"}, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	_, port := serverHostPort(t, srv)
	checks := []domains.DomainCheck{{Host: "localhost", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200}}}

	pAllowed := New(Options{Port: port, Timeout: 2 * time.Second, RootCAs: testCertPool(t, srv), AllowNonPublic: true})
	ok, lat := pAllowed.LightCheck(context.Background(), "", checks)
	if !ok || lat <= 0 {
		t.Errorf("LightCheck(ip=\"\", AllowNonPublic=true) = (%v, %v); want (true, >0)", ok, lat)
	}

	pStrict := New(Options{Port: port, Timeout: 2 * time.Second, RootCAs: testCertPool(t, srv)})
	if ok, _ := pStrict.LightCheck(context.Background(), "", checks); ok {
		t.Error("LightCheck(ip=\"\", AllowNonPublic=false) = true; want false for loopback")
	}
	if ok, _ := pStrict.LightCheck(context.Background(), "", []domains.DomainCheck{{Host: "127.0.0.1", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200}}}); ok {
		t.Error("LightCheck(ip=\"\", literal loopback) = true; want false")
	}
}

func TestLightCheckWithOverrides(t *testing.T) {
	primarySrv := newLocalTLSServerWithCert(t, lightHosts, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "misc.scdn.co" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		lightTestHandler(w, r)
	})
	primaryIP, primaryPort := serverHostPort(t, primarySrv)
	pool := testCertPool(t, primarySrv)

	p := New(Options{Port: primaryPort, Timeout: 2 * time.Second, RootCAs: pool, AllowNonPublic: true})
	if ok, _ := p.LightCheckWithOverrides(context.Background(), primaryIP, domains.LightCheckDomains(), nil); ok {
		t.Fatal("expected primary IP without override to fail misc.scdn.co")
	}
	if ok, _ := p.LightCheckWithOverrides(context.Background(), primaryIP, domains.LightCheckDomains(), map[string]string{"misc.scdn.co": ""}); ok {
		t.Fatal("expected empty override to fall back to primary IP")
	}

	// Verify override actually directs misc.scdn.co to the override IP while other checks use primary.
	ln, err := net.Listen("tcp4", "127.0.0.2:"+primaryPort)
	if err == nil {
		coverSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		coverSrv.Listener = ln
		coverSrv.TLS = primarySrv.TLS
		coverSrv.StartTLS()
		t.Cleanup(coverSrv.Close)

		ok, lat := p.LightCheckWithOverrides(context.Background(), primaryIP, domains.LightCheckDomains(), map[string]string{"misc.scdn.co": "127.0.0.2"})
		if !ok || lat <= 0 {
			t.Fatalf("LightCheckWithOverrides with cover override = (%v, %v); want (true, >0)", ok, lat)
		}
	} else {
		checks := []domains.DomainCheck{{Host: "api.spotify.com", Path: "/v1/me", Method: http.MethodGet, ExpectedCodes: []int{401}}}
		ok, lat := p.LightCheckWithOverrides(context.Background(), "198.51.100.1", checks, map[string]string{"api.spotify.com": primaryIP})
		if !ok || lat <= 0 {
			t.Fatalf("LightCheckWithOverrides single override = (%v, %v); want (true, >0)", ok, lat)
		}
	}

	pStrict := New(Options{Port: primaryPort, Timeout: 2 * time.Second, RootCAs: pool})
	if ok, _ := pStrict.LightCheckWithOverrides(context.Background(), "", []domains.DomainCheck{{Host: "misc.scdn.co", Path: "/", Method: http.MethodHead, ExpectedCodes: []int{200}}}, map[string]string{"MISC.SCDN.CO": "127.0.0.1"}); ok {
		t.Fatal("expected non-public override to be rejected when AllowNonPublic is false")
	}
}

func TestLookupOverrideIP(t *testing.T) {
	ov := map[string]string{
		"misc.scdn.co": "1.1.1.1",
		"Empty.Host":   "   ",
	}
	if got := lookupOverrideIP(nil, "misc.scdn.co", "9.9.9.9"); got != "9.9.9.9" {
		t.Errorf("nil map = %q; want 9.9.9.9", got)
	}
	if got := lookupOverrideIP(ov, "misc.scdn.co", "9.9.9.9"); got != "1.1.1.1" {
		t.Errorf("exact match = %q; want 1.1.1.1", got)
	}
	if got := lookupOverrideIP(ov, "MISC.SCDN.CO", "9.9.9.9"); got != "1.1.1.1" {
		t.Errorf("case-insensitive match = %q; want 1.1.1.1", got)
	}
	if got := lookupOverrideIP(ov, "empty.host", "9.9.9.9"); got != "9.9.9.9" {
		t.Errorf("whitespace override = %q; want 9.9.9.9", got)
	}
	if got := lookupOverrideIP(ov, "api.spotify.com", "9.9.9.9"); got != "9.9.9.9" {
		t.Errorf("missing host = %q; want 9.9.9.9", got)
	}
}

func TestLightCheckEdgeCases(t *testing.T) {
	p := New(Options{Port: "1", Timeout: 500 * time.Millisecond})

	if ok, lat := p.LightCheck(context.Background(), "127.0.0.1", nil); ok || lat != 0 {
		t.Errorf("empty checks = (%v, %v); want (false, 0)", ok, lat)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ok, lat := p.LightCheck(ctx, "127.0.0.1", domains.LightCheckDomains()); ok || lat != 0 {
		t.Errorf("cancelled = (%v, %v); want (false, 0)", ok, lat)
	}

	if ok, lat := p.LightCheck(context.Background(), "127.0.0.1", domains.LightCheckDomains()); ok || lat != 0 {
		t.Errorf("connection refused = (%v, %v); want (false, 0)", ok, lat)
	}
}

func TestLightCheckCancelledMidFlight(t *testing.T) {
	release := make(chan struct{})
	srv := newLocalTLSServerWithCert(t, lightHosts, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	t.Cleanup(func() { close(release) })
	ip, port := serverHostPort(t, srv)
	p := New(Options{Port: port, Timeout: 5 * time.Second, RootCAs: testCertPool(t, srv), AllowNonPublic: true})

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if ok, _ := p.LightCheck(ctx, ip, domains.LightCheckDomains()); ok {
		t.Error("LightCheck = true; want false after cancellation")
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("LightCheck took %v; want prompt cancellation", time.Since(start))
	}
}

func TestCheckSingleIP(t *testing.T) {
	srv := newLocalTLSServerWithCert(t, lightHosts, lightTestHandler)
	ip, port := serverHostPort(t, srv)
	p := New(Options{Port: port, Timeout: 2 * time.Second, RootCAs: testCertPool(t, srv), AllowNonPublic: true})

	checks := domains.LightCheckDomains()
	res, err := p.CheckSingleIP(context.Background(), ip, checks)
	if err != nil {
		t.Fatalf("CheckSingleIP error: %v", err)
	}
	if res.IP != ip || res.TotalDomains != len(checks) || res.PassedCount != len(checks) {
		t.Errorf("result = %+v; want all %d checks passed for %s", res, len(checks), ip)
	}
	if res.LatencyFailed || res.Latency <= 0 {
		t.Errorf("latency = %v failed=%v; want positive median", res.Latency, res.LatencyFailed)
	}
	if len(res.FailedDomains) != 0 {
		t.Errorf("FailedDomains = %v; want none", res.FailedDomains)
	}
}

func TestCheckSingleIPPartialFailure(t *testing.T) {
	srv := newLocalTLSServerWithCert(t, lightHosts, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "misc.scdn.co" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		lightTestHandler(w, r)
	})
	ip, port := serverHostPort(t, srv)
	p := New(Options{Port: port, Timeout: 2 * time.Second, RootCAs: testCertPool(t, srv), AllowNonPublic: true})

	res, err := p.CheckSingleIP(context.Background(), ip, domains.LightCheckDomains())
	if err != nil {
		t.Fatalf("CheckSingleIP error: %v", err)
	}
	if res.PassedCount != 3 || len(res.FailedDomains) != 1 || res.FailedDomains[0] != "misc.scdn.co" {
		t.Errorf("result = %+v; want 3 passed and misc.scdn.co failed", res)
	}
}

func TestCheckSingleIPErrors(t *testing.T) {
	p := New(Options{Timeout: 500 * time.Millisecond})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.CheckSingleIP(ctx, "127.0.0.1", domains.LightCheckDomains()); err == nil {
		t.Error("cancelled context: error = nil; want context error")
	}
	if _, err := p.CheckSingleIP(context.Background(), "", domains.LightCheckDomains()); err == nil {
		t.Error("empty ip: error = nil; want error")
	}
	for _, bad := range []string{"127.0.0.1", "10.0.0.1", "::1", "not-an-ip"} {
		if _, err := p.CheckSingleIP(context.Background(), bad, domains.LightCheckDomains()); err == nil {
			t.Errorf("CheckSingleIP(%q): error = nil; want disallowed ip error", bad)
		}
		if ok, lat := p.LightCheck(context.Background(), bad, domains.LightCheckDomains()); ok || lat != 0 {
			t.Errorf("LightCheck(%q) = (%v, %v); want (false, 0)", bad, ok, lat)
		}
	}
}

func TestCheckSingleIPCancelledMidFlight(t *testing.T) {
	srv := newLocalTLSServerWithCert(t, lightHosts, func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	ip, port := serverHostPort(t, srv)
	p := New(Options{Port: port, Timeout: 5 * time.Second, RootCAs: testCertPool(t, srv), AllowNonPublic: true})

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := p.CheckSingleIP(ctx, ip, domains.LightCheckDomains()); err == nil {
		t.Error("error = nil; want context error after mid-flight cancellation")
	}
}

func TestInternetAvailable(t *testing.T) {
	ok200 := newLocalTLSServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	fail500 := newLocalTLSServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	redirect := newLocalTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://127.0.0.1:1/never")
		w.WriteHeader(http.StatusFound)
	})
	pool := testCertPool(t, ok200)
	p := New(Options{Timeout: 2 * time.Second, RootCAs: pool, AllowNonPublic: true})
	dead := "https://127.0.0.1:1/"

	tests := []struct {
		name string
		urls []string
		want bool
	}{
		{"nil urls", nil, false},
		{"all dead", []string{dead, dead}, false},
		{"invalid url", []string{"://bad url"}, false},
		{"ok 200", []string{ok200.URL}, true},
		{"status 500 counts as online", []string{fail500.URL}, true},
		{"redirect not followed", []string{redirect.URL}, true},
		{"one live among dead", []string{dead, "://bad", ok200.URL}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := p.InternetAvailable(context.Background(), tt.urls); got != tt.want {
				t.Errorf("InternetAvailable = %v; want %v", got, tt.want)
			}
		})
	}

	t.Run("default strict SSRF dialer rejects loopback", func(t *testing.T) {
		pStrict := New(Options{Timeout: 2 * time.Second, RootCAs: pool})
		if pStrict.InternetAvailable(context.Background(), []string{ok200.URL}) {
			t.Error("InternetAvailable = true for loopback with AllowNonPublic=false; want false")
		}
	})
}

func TestLightCheckConcurrencyBounded(t *testing.T) {
	var inFlight, maxInFlight int
	var mu = make(chan struct{}, 1)
	srv := newLocalTLSServerWithCert(t, lightHosts, func(w http.ResponseWriter, r *http.Request) {
		mu <- struct{}{}
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		<-mu
		time.Sleep(20 * time.Millisecond)
		mu <- struct{}{}
		inFlight--
		<-mu
		lightTestHandler(w, r)
	})
	ip, port := serverHostPort(t, srv)
	p := New(Options{Port: port, Timeout: 2 * time.Second, Concurrency: 1, RootCAs: testCertPool(t, srv), AllowNonPublic: true})
	ok, _ := p.LightCheckWithOverrides(context.Background(), ip, domains.LightCheckDomains(), nil)
	if !ok {
		t.Fatal("expected LightCheckWithOverrides to pass")
	}
	if maxInFlight > 1 {
		t.Errorf("LightCheckWithOverrides maxInFlight = %d; want <= 1", maxInFlight)
	}
}

func TestInternetAvailableCancelled(t *testing.T) {
	p := New(Options{Timeout: time.Second})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if p.InternetAvailable(ctx, []string{"https://127.0.0.1:1/"}) {
		t.Error("InternetAvailable = true with cancelled context; want false")
	}
}

func TestInternetAvailableReturnsEarlyAndCapsTimeout(t *testing.T) {
	fast := newLocalTLSServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	slow := newLocalTLSServer(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	p := New(Options{Timeout: 30 * time.Second, RootCAs: testCertPool(t, fast), AllowNonPublic: true})

	start := time.Now()
	if !p.InternetAvailable(context.Background(), []string{slow.URL, fast.URL}) {
		t.Fatal("InternetAvailable = false; want true from fast server")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %v; want early return once one URL answers", d)
	}

	// Mid-flight parent cancellation returns promptly via select on ctx.Done().
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start = time.Now()
	if p.InternetAvailable(ctx, []string{slow.URL}) {
		t.Fatal("InternetAvailable = true on canceled ctx; want false")
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v after ctx cancel; want prompt exit", d)
	}

	start = time.Now()
	if p.InternetAvailable(context.Background(), []string{slow.URL}) {
		t.Fatal("InternetAvailable = true for hanging server; want false")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v; want probe timeout capped at ~3s", d)
	}
}
