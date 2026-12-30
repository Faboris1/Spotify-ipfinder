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
	"testing"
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

func TestDefaultDoHListsAreCopies(t *testing.T) {
	smart := DefaultSmartDNSURLs()
	if !slices.Equal(smart, []string{"https://dns.comss.one/dns-query", "https://dns.astracat.ru/dns-query"}) {
		t.Fatalf("DefaultSmartDNSURLs = %v", smart)
	}
	smart[0] = "x"
	if DefaultSmartDNSURLs()[0] == "x" {
		t.Error("mutating DefaultSmartDNSURLs affected default")
	}

	pools := DefaultDNSPoolHosts()
	if !slices.Equal(pools, []string{"eu.geohide.ru", "us.geohide.ru", "geohide.ru"}) {
		t.Fatalf("DefaultDNSPoolHosts = %v", pools)
	}
	pools[0] = "x"
	if DefaultDNSPoolHosts()[0] == "x" {
		t.Error("mutating DefaultDNSPoolHosts affected default")
	}

	direct := DefaultDirectDNSURLs()
	if !slices.Equal(direct, []string{"https://dns.google/resolve", "https://cloudflare-dns.com/dns-query"}) {
		t.Fatalf("DefaultDirectDNSURLs = %v", direct)
	}
	direct[0] = "x"
	if DefaultDirectDNSURLs()[0] == "x" {
		t.Error("mutating DefaultDirectDNSURLs affected default")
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

func TestFetchSmartCandidates(t *testing.T) {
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
		t.Fatalf("warns = %v; want 4 partial warnings (1 direct + 2 smart oversize + 1 pool)", warns)
	}

	// Pre-canceled context exits immediately.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	gotIPs, gotWarns := FetchSmartCandidates(ctx, smartOK.Client())
	if len(gotIPs) != 0 || len(gotWarns) != 1 {
		t.Fatalf("canceled = (%v, %v)", gotIPs, gotWarns)
	}

	// Nil client (strict HTTPS-only) rejects http:// test endpoints without dialing.
	directDNSURLs = []string{"http://example.invalid/resolve"}
	smartDNSURLs = []string{"http://example.invalid/dns-query"}
	dnsPoolHosts = nil
	strictIPs, strictWarns := FetchSmartCandidates(context.Background(), nil)
	if len(strictIPs) != 0 || len(strictWarns) != 3 {
		t.Fatalf("strict = (%v, %v)", strictIPs, strictWarns)
	}
}

func TestFetchDirectCoverIPsAndJSONErrors(t *testing.T) {
	origDirect := directDNSURLs
	origLookup := defaultLookup4
	t.Cleanup(func() {
		directDNSURLs = origDirect
		defaultLookup4 = origLookup
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(dohJSONResponse{
			Status: 0,
			Answer: []dohJSONAnswer{{Type: 1, Data: "104.199.65.124"}},
		})
	}))
	defer srv.Close()

	badStatus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(dohJSONResponse{Status: 2})
	}))
	defer badStatus.Close()

	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{not-json"))
	}))
	defer badJSON.Close()

	directDNSURLs = []string{srv.URL, badStatus.URL, badJSON.URL}
	defaultLookup4 = func(_ context.Context, _, _ string) ([]netip.Addr, error) {
		return []netip.Addr{
			netip.MustParseAddr("104.199.65.124"),
			netip.MustParseAddr("185.199.108.133"),
			netip.MustParseAddr("127.0.0.1"),
		}, nil
	}

	got := FetchDirectCoverIPs(context.Background(), srv.Client(), "misc.scdn.co.")
	want := []string{"104.199.65.124", "185.199.108.133"}
	if !slices.Equal(got, want) {
		t.Fatalf("FetchDirectCoverIPs = %v; want %v", got, want)
	}

	if empty := FetchDirectCoverIPs(context.Background(), srv.Client(), ""); len(empty) != 0 {
		t.Errorf("empty domain = %v", empty)
	}
	if bad := FetchDirectCoverIPs(context.Background(), srv.Client(), "a..b"); len(bad) != 0 {
		t.Errorf("bad domain = %v", bad)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if c := FetchDirectCoverIPs(ctx, srv.Client(), "misc.scdn.co"); len(c) != 0 {
		t.Errorf("canceled = %v", c)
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
