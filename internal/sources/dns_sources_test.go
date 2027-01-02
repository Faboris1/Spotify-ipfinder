package sources

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func buildTestDNSResponse(rcode byte, ips []netip.Addr, includeNonA, useCompression bool) []byte {
	query, _ := buildDNSQueryA("api.spotify.com")
	resp := slices.Clone(query)
	resp[2] = 0x81 // QR=1, RD=1
	resp[3] = rcode
	anCount := len(ips)
	if includeNonA {
		anCount++
	}
	binary.BigEndian.PutUint16(resp[6:8], uint16(anCount))
	if includeNonA {
		// CNAME / AAAA record should be skipped cleanly.
		resp = append(resp, 0xc0, 0x0c)
		resp = append(resp, 0x00, 0x1c, 0x00, 0x01, 0x00, 0x00, 0x00, 0x3c, 0x00, 0x10)
		resp = append(resp, make([]byte, 16)...)
	}
	for _, ip := range ips {
		if useCompression {
			resp = append(resp, 0xc0, 0x0c)
		} else {
			resp = append(resp, 3, 'a', 'p', 'i', 0)
		}
		resp = append(resp, 0x00, dnsTypeA, 0x00, dnsClassIN, 0x00, 0x00, 0x00, 0x3c, 0x00, 0x04)
		b := ip.As4()
		resp = append(resp, b[:]...)
	}
	return resp
}

func TestRedactURL(t *testing.T) {
	if got := redactURL("https://user:pass@example.com/path?token=abc#frag"); got != "https://example.com/path" {
		t.Errorf("redactURL = %q; want https://example.com/path", got)
	}
	if got := redactURL("://bad?token=abc"); got != "://bad" {
		t.Errorf("redactURL(bad) = %q; want ://bad", got)
	}
}

func TestBuildAndParseDNSPackets(t *testing.T) {
	q, err := buildDNSQueryA("api.spotify.com.")
	if err != nil {
		t.Fatalf("buildDNSQueryA failed: %v", err)
	}
	if binary.BigEndian.Uint16(q[4:6]) != 1 {
		t.Fatalf("QDCOUNT = %d; want 1", binary.BigEndian.Uint16(q[4:6]))
	}

	for _, bad := range []string{"", " ", ".", "a..b.com", strings.Repeat("a", 64) + ".com", strings.Repeat("a.", 130) + "com"} {
		if _, err := buildDNSQueryA(bad); err == nil {
			t.Errorf("expected error for invalid hostname %q", bad)
		}
	}

	raw := buildTestDNSResponse(0, []netip.Addr{
		netip.MustParseAddr("35.186.224.25"),
		netip.MustParseAddr("127.0.0.1"),
		netip.MustParseAddr("10.0.0.5"),
		netip.MustParseAddr("185.233.200.10"),
	}, true, true)
	got, err := parseDNSResponseA(raw)
	if err != nil {
		t.Fatalf("parseDNSResponseA failed: %v", err)
	}
	want := []netip.Addr{netip.MustParseAddr("35.186.224.25"), netip.MustParseAddr("185.233.200.10")}
	if !slices.Equal(got, want) {
		t.Fatalf("addrs = %v; want %v", got, want)
	}

	// Uncompressed owner name path.
	rawUncomp := buildTestDNSResponse(0, []netip.Addr{netip.MustParseAddr("1.1.1.1")}, false, false)
	if got, err := parseDNSResponseA(rawUncomp); err != nil || len(got) != 1 {
		t.Fatalf("uncompressed parse = (%v, %v)", got, err)
	}

	// Error cases.
	if _, err := parseDNSResponseA(raw[:5]); err == nil {
		t.Error("expected short header error")
	}
	if _, err := parseDNSResponseA(q); err == nil {
		t.Error("expected non-response error")
	}
	if _, err := parseDNSResponseA(buildTestDNSResponse(3, nil, false, false)); err == nil {
		t.Error("expected NXDOMAIN rcode error")
	}
	if _, err := skipDNSName([]byte{0xc0}, 0); err == nil {
		t.Error("expected truncated pointer error")
	}
	if _, err := skipDNSName([]byte{0x40, 0x00}, 0); err == nil {
		t.Error("expected invalid label byte error")
	}
	if _, err := skipDNSName([]byte{0x05, 'a'}, 0); err == nil {
		t.Error("expected truncated label error")
	}
	if _, err := skipDNSName(nil, 0); err == nil {
		t.Error("expected truncated name error")
	}
	if _, err := skipDNSName(slices.Repeat([]byte{0x01, 'a'}, dnsMaxNameSteps+2), 0); err == nil {
		t.Error("expected max label steps error")
	}
	if _, err := skipDNSQuestions(q[:len(q)-2], dnsHeaderSize, 1); err == nil {
		t.Error("expected truncated question error")
	}
	if _, err := readDNSAnswersA(raw[:len(raw)-2], len(q), 5); err == nil {
		t.Error("expected truncated rdata error")
	}
	if _, err := readDNSAnswersA([]byte{0x00, 0x01, 0x02}, 0, 1); err == nil {
		t.Error("expected truncated answer header error")
	}
}

func resetSmartBreakers() {
	smartBreakerMu.Lock()
	clear(smartBreakers)
	smartBreakerMu.Unlock()
}

func TestFetchSmartCandidates(t *testing.T) {
	origSmart := smartDNSURLs
	origPool := dnsPoolHosts
	origDirect := directDNSURLs
	origLookup := defaultLookup4
	origNow := smartDNSNow
	t.Cleanup(func() {
		smartDNSURLs = origSmart
		dnsPoolHosts = origPool
		directDNSURLs = origDirect
		defaultLookup4 = origLookup
		smartDNSNow = origNow
		resetSmartBreakers()
	})
	resetSmartBreakers()

	directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != dohJSONContentType {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(dohJSONResponse{
			Status: 0,
			Answer: []dohJSONAnswer{
				{Type: 1, Data: "35.186.224.25"},
				{Type: 1, Data: "127.0.0.1"},
				{Type: 28, Data: "::1"},
			},
		})
	}))
	defer directSrv.Close()

	directFail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer directFail.Close()

	smartOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != dohWireContentType {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		dnsParam := r.URL.Query().Get("dns")
		wire, err := base64.RawURLEncoding.DecodeString(dnsParam)
		if err != nil || len(wire) < dnsHeaderSize {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// Return direct baseline IP (must be excluded!) + smart proxy IP + private IP.
		resp := buildTestDNSResponse(0, []netip.Addr{
			netip.MustParseAddr("35.186.224.25"),
			netip.MustParseAddr("185.233.200.10"),
			netip.MustParseAddr("192.168.1.1"),
		}, false, true)
		w.Header().Set("Content-Type", dohWireContentType)
		_, _ = w.Write(resp)
	}))
	defer smartOK.Close()

	smartOversize := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(make([]byte, maxDoHBodyBytes+10))
	}))
	defer smartOversize.Close()

	directDNSURLs = []string{directSrv.URL, directFail.URL}
	smartDNSURLs = []string{smartOK.URL, smartOversize.URL}
	dnsPoolHosts = []string{"ok.pool.test", "fail.pool.test"}
	defaultLookup4 = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host == "ok.pool.test" {
			return []netip.Addr{
				netip.MustParseAddr("185.233.200.10"),
				netip.MustParseAddr("45.129.180.5"),
				netip.MustParseAddr("10.0.0.1"),
			}, nil
		}
		return nil, errors.New("dns blocked")
	}

	ips, warns := FetchSmartCandidates(context.Background(), smartOK.Client())
	wantIPs := []string{"185.233.200.10", "45.129.180.5"}
	if !slices.Equal(ips, wantIPs) {
		t.Fatalf("ips = %v; want %v", ips, wantIPs)
	}
	if len(warns) != 4 {
		t.Fatalf("warns = %v; want 4 partial warnings (2 direct + 1 collapsed smart oversize + 1 pool)", warns)
	}

	// Pre-canceled context exits immediately.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	gotIPs, gotWarns := FetchSmartCandidates(ctx, smartOK.Client())
	if len(gotIPs) != 0 || len(gotWarns) != 1 {
		t.Fatalf("canceled = (%v, %v)", gotIPs, gotWarns)
	}

	// Nil client (strict HTTPS-only) rejects http:// test endpoints without dialing
	// and falls back to mocked system DNS for baseline filtering.
	resetSmartBreakers()
	directDNSURLs = []string{"http://example.invalid/resolve"}
	smartDNSURLs = []string{"http://example.invalid/dns-query"}
	dnsPoolHosts = nil
	var fallbackHosts []string
	var fallbackMu sync.Mutex
	defaultLookup4 = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		fallbackMu.Lock()
		fallbackHosts = append(fallbackHosts, host)
		fallbackMu.Unlock()
		return []netip.Addr{netip.MustParseAddr("35.186.224.25")}, nil
	}
	strictIPs, strictWarns := FetchSmartCandidates(context.Background(), nil)
	if len(strictIPs) != 0 || len(strictWarns) != 3 {
		t.Fatalf("strict = (%v, %v)", strictIPs, strictWarns)
	}
	fallbackMu.Lock()
	gotFallback := slices.Clone(fallbackHosts)
	fallbackMu.Unlock()
	if !slices.Contains(gotFallback, spotifyAPIHost) || !slices.Contains(gotFallback, spotifyOpenHost) {
		t.Fatalf("expected strict mode system baseline fallback for both hosts, got %v", gotFallback)
	}
}

func TestFetchSmartCandidatesConcurrentAndBaselineOpenAndFallback(t *testing.T) {
	origSmart := smartDNSURLs
	origPool := dnsPoolHosts
	origDirect := directDNSURLs
	origLookup := defaultLookup4
	t.Cleanup(func() {
		smartDNSURLs = origSmart
		dnsPoolHosts = origPool
		directDNSURLs = origDirect
		defaultLookup4 = origLookup
	})

	// Barrier proves baseline, smart, and pool stages run concurrently.
	barrier := make(chan struct{})
	var arrived sync.WaitGroup
	arrived.Add(3)
	go func() {
		arrived.Wait()
		close(barrier)
	}()

	directFail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") == spotifyAPIHost {
			arrived.Done()
			<-barrier
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer directFail.Close()

	smartSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wire, _ := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("dns"))
		if strings.Contains(string(wire), "api") {
			arrived.Done()
			<-barrier
		}
		// 35.186.224.25 is a real public IP returned by system fallback for open.spotify.com and must be excluded.
		resp := buildTestDNSResponse(0, []netip.Addr{
			netip.MustParseAddr("35.186.224.25"),
			netip.MustParseAddr("185.233.200.11"),
		}, false, true)
		w.Header().Set("Content-Type", dohWireContentType)
		_, _ = w.Write(resp)
	}))
	defer smartSrv.Close()

	directDNSURLs = []string{directFail.URL}
	smartDNSURLs = []string{smartSrv.URL}
	dnsPoolHosts = []string{"pool.test"}
	defaultLookup4 = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		switch host {
		case "pool.test":
			arrived.Done()
			<-barrier
			return []netip.Addr{netip.MustParseAddr("45.129.180.6")}, nil
		case spotifyOpenHost:
			return []netip.Addr{netip.MustParseAddr("35.186.224.25")}, nil
		default:
			return nil, errors.New("no direct")
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ips, _ := FetchSmartCandidates(ctx, smartSrv.Client())
	want := []string{"185.233.200.11", "45.129.180.6"}
	if !slices.Equal(ips, want) {
		t.Fatalf("ips = %v; want %v", ips, want)
	}
}

func TestDoHJSONErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(dohJSONResponse{Status: 2})
	}))
	defer srv.Close()

	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{not-json"))
	}))
	defer badJSON.Close()

	if _, err := queryDoHJSON(context.Background(), srv.Client(), srv.URL, "api.spotify.com", false); err == nil {
		t.Error("expected DNS status error")
	}
	if _, err := queryDoHJSON(context.Background(), badJSON.Client(), badJSON.URL, "api.spotify.com", false); err == nil {
		t.Error("expected JSON parse error")
	}
	if _, err := queryDoHJSON(context.Background(), srv.Client(), "://bad", "misc.scdn.co", false); err == nil {
		t.Error("expected invalid URL error")
	}
	if _, err := appendQueryParam("://bad", "dns", "abc"); err == nil {
		t.Error("expected appendQueryParam invalid URL error")
	}
	if _, err := queryDoHWire(context.Background(), srv.Client(), srv.URL, "a..b", false); err == nil {
		t.Error("expected buildDNSQueryA error")
	}
}

func TestSmartDNSCircuitBreakerAndCancelCollapse(t *testing.T) {
	origSmart := smartDNSURLs
	origPool := dnsPoolHosts
	origDirect := directDNSURLs
	origLookup := defaultLookup4
	origNow := smartDNSNow
	t.Cleanup(func() {
		smartDNSURLs = origSmart
		dnsPoolHosts = origPool
		directDNSURLs = origDirect
		defaultLookup4 = origLookup
		smartDNSNow = origNow
		resetSmartBreakers()
	})
	resetSmartBreakers()

	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	smartDNSNow = func() time.Time { return now }

	if !slices.Contains(smartDNSURLs, "https://dns.astracat.ru/dns-query") {
		t.Fatal("dns.astracat.ru must remain in smartDNSURLs")
	}

	var failHits int
	var failMu sync.Mutex
	failMode := true
	flakySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		failMu.Lock()
		failHits++
		f := failMode
		failMu.Unlock()
		if f {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		resp := buildTestDNSResponse(0, []netip.Addr{netip.MustParseAddr("185.233.200.99")}, false, true)
		w.Header().Set("Content-Type", dohWireContentType)
		_, _ = w.Write(resp)
	}))
	defer flakySrv.Close()

	directDNSURLs = nil
	dnsPoolHosts = nil
	defaultLookup4 = func(context.Context, string, string) ([]netip.Addr, error) { return nil, nil }
	smartDNSURLs = []string{flakySrv.URL}

	// Step 1..4: exponential backoff 5m -> 15m -> 30m -> 60m -> 60m.
	wantCooldowns := []time.Duration{5 * time.Minute, 15 * time.Minute, 30 * time.Minute, 60 * time.Minute, 60 * time.Minute}
	for step, cd := range wantCooldowns {
		failMu.Lock()
		beforeHits := failHits
		failMu.Unlock()

		_, warns := FetchSmartCandidates(context.Background(), flakySrv.Client())
		if len(warns) != 1 || !strings.Contains(warns[0], "cooldown "+formatCooldown(cd)) {
			t.Fatalf("step %d: warns = %v; want 1 warning with cooldown %s", step, warns, formatCooldown(cd))
		}
		failMu.Lock()
		afterHits := failHits
		failMu.Unlock()
		if afterHits != beforeHits+2 {
			t.Fatalf("step %d: expected 2 host attempts, got %d", step, afterHits-beforeHits)
		}

		// During cooldown: 0 HTTP requests, 0 warnings.
		now = now.Add(cd - time.Second)
		_, skipWarns := FetchSmartCandidates(context.Background(), flakySrv.Client())
		if len(skipWarns) != 0 {
			t.Fatalf("step %d during cooldown: expected 0 warnings, got %v", step, skipWarns)
		}
		failMu.Lock()
		duringHits := failHits
		failMu.Unlock()
		if duringHits != afterHits {
			t.Fatalf("step %d during cooldown: expected 0 requests, got %d", step, duringHits-afterHits)
		}
		now = now.Add(2 * time.Second)
	}

	// Half-open probe succeeds -> resets breaker.
	failMu.Lock()
	failMode = false
	failMu.Unlock()
	ips, warns := FetchSmartCandidates(context.Background(), flakySrv.Client())
	if len(warns) != 0 || !slices.Equal(ips, []string{"185.233.200.99"}) {
		t.Fatalf("recovery: ips=%v warns=%v", ips, warns)
	}

	// Subsequent failure starts back at 5m.
	failMu.Lock()
	failMode = true
	failMu.Unlock()
	_, warns = FetchSmartCandidates(context.Background(), flakySrv.Client())
	if len(warns) != 1 || !strings.Contains(warns[0], "cooldown 5m") {
		t.Fatalf("post-reset failure: warns=%v; want cooldown 5m", warns)
	}

	// Mid-flight cancellation collapses all warnings into 1 and does not trip breaker.
	resetSmartBreakers()
	started := make(chan struct{})
	var once sync.Once
	hangSrv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-r.Context().Done()
	}))
	defer hangSrv.Close()
	directDNSURLs = []string{hangSrv.URL}
	smartDNSURLs = []string{hangSrv.URL}
	dnsPoolHosts = []string{"hang.pool.test"}
	defaultLookup4 = func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan []string, 1)
	go func() {
		_, w := FetchSmartCandidates(ctx, hangSrv.Client())
		done <- w
	}()
	<-started
	cancel()
	cancelWarns := <-done
	if len(cancelWarns) != 1 || !strings.Contains(cancelWarns[0], context.Canceled.Error()) {
		t.Fatalf("cancelWarns = %v; want 1 collapsed cancellation warning", cancelWarns)
	}
	if isSmartEndpointOpen(hangSrv.URL, now) {
		t.Fatal("cancellation must not trip circuit breaker")
	}
}

func TestSystemBaselineFallbackSkipsOSHostsPinnedIPs(t *testing.T) {
	origPinned := systemHostsPinnedIPs
	origLookup := defaultLookup4
	t.Cleanup(func() {
		systemHostsPinnedIPs = origPinned
		defaultLookup4 = origLookup
	})

	const hostsContent = "\xef\xbb\xbf# managed\n" +
		"185.233.200.10 api.spotify.com open.spotify.com. # proxy\n" +
		"127.0.0.1 api.spotify.com\n" +
		"9.9.9.9 example.com # api.spotify.com in comment\n"
	pinned := parsePinnedHostsIPs(strings.NewReader(hostsContent), []string{spotifyAPIHost, spotifyOpenHost})
	if _, ok := pinned["185.233.200.10"]; !ok || len(pinned) != 1 {
		t.Fatalf("parsePinnedHostsIPs = %v; want only 185.233.200.10", pinned)
	}

	systemHostsPinnedIPs = func([]string) map[string]struct{} { return pinned }
	defaultLookup4 = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host == spotifyAPIHost {
			return []netip.Addr{netip.MustParseAddr("185.233.200.10")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("35.186.224.25")}, nil
	}
	baseline := make(map[string]struct{})
	addSystemBaselineFallback(context.Background(), []string{spotifyAPIHost, spotifyOpenHost}, baseline)
	if _, poisoned := baseline["185.233.200.10"]; poisoned {
		t.Fatalf("baseline poisoned with OS hosts-pinned proxy IP: %v", baseline)
	}
	if _, ok := baseline["35.186.224.25"]; !ok {
		t.Fatalf("baseline missing non-pinned direct IP: %v", baseline)
	}
}

func TestSmartBreakerConcurrentNoDoubleIncrement(t *testing.T) {
	resetSmartBreakers()
	t.Cleanup(resetSmartBreakers)
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	const ep = "https://smart.concurrent.test/dns-query"

	epochA, openA := snapshotSmartEndpoint(ep, now)
	epochB, openB := snapshotSmartEndpoint(ep, now)
	if openA || openB || epochA != epochB {
		t.Fatalf("unexpected initial state: (%d,%v) (%d,%v)", epochA, openA, epochB, openB)
	}
	cdA := recordSmartEndpointFailure(ep, epochA, now)
	cdB := recordSmartEndpointFailure(ep, epochB, now)
	if cdA != 5*time.Minute || cdB != 5*time.Minute {
		t.Fatalf("cooldowns = (%v, %v); want both 5m without double increment", cdA, cdB)
	}
	smartBreakerMu.Lock()
	failures := smartBreakers[ep].failures
	smartBreakerMu.Unlock()
	if failures != 1 {
		t.Fatalf("failures = %d; want 1", failures)
	}
	// Stale failure after recovery must not reopen the breaker.
	epochC, _ := snapshotSmartEndpoint(ep, now.Add(6*time.Minute))
	recordSmartEndpointSuccess(ep)
	_ = recordSmartEndpointFailure(ep, epochC, now.Add(6*time.Minute))
	if isSmartEndpointOpen(ep, now.Add(6*time.Minute)) {
		t.Fatal("stale failure reopened recovered breaker")
	}
}

func TestDoHWireRejectsTruncatedAndBadContentType(t *testing.T) {
	raw := buildTestDNSResponse(0, []netip.Addr{netip.MustParseAddr("185.233.200.10")}, false, true)
	raw[2] |= dnsFlagTruncated
	if _, err := parseDNSResponseA(raw); err == nil {
		t.Fatal("expected truncated DNS response error")
	}

	badCT := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html>portal</html>"))
	}))
	defer badCT.Close()
	if _, err := doDoHGet(context.Background(), badCT.Client(), badCT.URL, dohWireContentType); err == nil {
		t.Fatal("expected error for non-dns-message Content-Type")
	}

	okCT := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/dns-message; charset=binary")
		_, _ = w.Write([]byte("ok"))
	}))
	defer okCT.Close()
	if body, err := doDoHGet(context.Background(), okCT.Client(), okCT.URL, dohWireContentType); err != nil || string(body) != "ok" {
		t.Fatalf("valid media type with param: body=%q err=%v", body, err)
	}
}

func TestFilterSmartResultsUsesStoredHostsPerEndpoint(t *testing.T) {
	ips, warns := filterSmartResults(false, smartDoHRawResult{endpoints: []string{"https://ep"}}, nil)
	if len(ips) != 0 || len(warns) != 0 {
		t.Fatalf("zero hostsPerEndpoint = (%v, %v); want empty", ips, warns)
	}
}
