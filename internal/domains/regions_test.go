package domains

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func resetRegionalCache() {
	regionalMu.Lock()
	regionalCache = nil
	regionalExpiry = time.Time{}
	regionalFailUntil = time.Time{}
	regionalMu.Unlock()
}

func TestFetchRegionalDomainsAndCache(t *testing.T) {
	origURL := apResolveURL
	origNow := regionalNow
	t.Cleanup(func() {
		apResolveURL = origURL
		regionalNow = origNow
		resetRegionalCache()
	})
	resetRegionalCache()

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	regionalNow = func() time.Time { return now }

	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{
			"spclient": [
				"gew1-spclient.spotify.com:443",
				"GEW1-SPCLIENT.SPOTIFY.COM:443",
				"guc3-spclient.spotify.com:443",
				"evil.com:443",
				"abc123-spclient.spotify.com:443",
				"gae2-spclient.spotify.com:80",
				"gae2-spclient.spotify.com:443",
				"gew4-spclient.spotify.com:443"
			],
			"dealer": [
				"gew1-dealer.spotify.com:443",
				"guc3-dealer.spotify.com:443",
				"gae2-dealer.spotify.com:443"
			],
			"dealer-g2": [
				"gew1-dealer.g2.spotify.com:443",
				"guc3-dealer.g2.spotify.com:443",
				"gae2-dealer.g2.spotify.com:443"
			]
		}`))
	}))
	defer srv.Close()
	apResolveURL = srv.URL

	got := FetchRegionalDomains(context.Background(), srv.Client())
	if len(got) != maxRegionalHosts {
		t.Fatalf("len = %d; want cap %d (%+v)", len(got), maxRegionalHosts, got)
	}
	wantHosts := []string{
		"gew1-spclient.spotify.com",
		"guc3-spclient.spotify.com",
		"gae2-spclient.spotify.com",
		"gew4-spclient.spotify.com",
		"gew1-dealer.spotify.com",
		"guc3-dealer.spotify.com",
		"gae2-dealer.spotify.com",
		"gew1-dealer.g2.spotify.com",
	}
	for i, want := range wantHosts {
		if got[i].Host != want {
			t.Errorf("[%d] Host = %q; want %q", i, got[i].Host, want)
		}
		if !IsSpotifyHostname(got[i].Host) {
			t.Errorf("IsSpotifyHostname(%q) = false", got[i].Host)
		}
		if !slices.Equal(got[i].ExpectedCodes, []int{401}) || got[i].Method != http.MethodGet {
			t.Errorf("[%d] unexpected check metadata: %+v", i, got[i])
		}
		if strings.Contains(want, "-spclient.") && got[i].Path != spclientProbePath {
			t.Errorf("[%d] spclient path = %q; want %q", i, got[i].Path, spclientProbePath)
		}
		if strings.Contains(want, "-dealer") && got[i].Path != "/" {
			t.Errorf("[%d] dealer path = %q; want /", i, got[i].Path)
		}
	}

	// Mutating returned slice must not poison cache.
	got[0].Host = "mutated.example"
	cached := FetchRegionalDomains(context.Background(), srv.Client())
	if calls != 1 {
		t.Fatalf("expected cache hit (calls=1), got %d", calls)
	}
	if cached[0].Host != "gew1-spclient.spotify.com" {
		t.Fatalf("cache mutated: %+v", cached[0])
	}

	// Advance beyond 1h TTL -> refetch.
	now = now.Add(regionalCacheTTL + time.Second)
	_ = FetchRegionalDomains(context.Background(), srv.Client())
	if calls != 2 {
		t.Fatalf("expected refetch after TTL (calls=2), got %d", calls)
	}
}

func TestFetchRegionalDomainsErrors(t *testing.T) {
	origURL := apResolveURL
	t.Cleanup(func() {
		apResolveURL = origURL
		resetRegionalCache()
	})
	resetRegionalCache()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := FetchRegionalDomains(ctx, http.DefaultClient); got != nil {
		t.Fatalf("canceled = %v; want nil", got)
	}

	statusSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer statusSrv.Close()
	apResolveURL = statusSrv.URL
	if got := FetchRegionalDomains(context.Background(), statusSrv.Client()); got != nil {
		t.Fatalf("503 = %v; want nil", got)
	}

	bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", maxAPResolveBytes+10)))
	}))
	defer bigSrv.Close()
	resetRegionalCache()
	apResolveURL = bigSrv.URL
	if got := FetchRegionalDomains(context.Background(), bigSrv.Client()); got != nil {
		t.Fatalf("oversize = %v; want nil", got)
	}

	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{bad"))
	}))
	defer badJSON.Close()
	resetRegionalCache()
	apResolveURL = badJSON.URL
	if got := FetchRegionalDomains(context.Background(), badJSON.Client()); got != nil {
		t.Fatalf("bad JSON = %v; want nil", got)
	}

	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"spclient":["invalid.example:443"]}`))
	}))
	defer emptySrv.Close()
	resetRegionalCache()
	apResolveURL = emptySrv.URL
	if got := FetchRegionalDomains(context.Background(), emptySrv.Client()); got != nil {
		t.Fatalf("no valid hosts = %v; want nil", got)
	}

	resetRegionalCache()
	apResolveURL = "://bad-url"
	if got := FetchRegionalDomains(context.Background(), nil); got != nil {
		t.Fatalf("bad url with nil client = %v; want nil", got)
	}
}

func TestFetchRegionalDomainsNegativeCache(t *testing.T) {
	origURL := apResolveURL
	origNow := regionalNow
	t.Cleanup(func() {
		apResolveURL = origURL
		regionalNow = origNow
		resetRegionalCache()
	})
	resetRegionalCache()

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	regionalNow = func() time.Time { return now }

	failMode := true
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if failMode {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"spclient":["gew1-spclient.spotify.com:443"]}`))
	}))
	defer srv.Close()
	apResolveURL = srv.URL

	// Pre-canceled context must NOT trigger negative cooldown.
	ctxCanceled, cancel := context.WithCancel(context.Background())
	cancel()
	if got := FetchRegionalDomains(ctxCanceled, srv.Client()); got != nil {
		t.Fatalf("canceled = %v; want nil", got)
	}

	// Failure enters 5-minute negative cache.
	if got := FetchRegionalDomains(context.Background(), srv.Client()); got != nil {
		t.Fatalf("first failure = %v; want nil", got)
	}
	if calls != 1 {
		t.Fatalf("calls = %d; want 1", calls)
	}

	// Within 5m cooldown -> 0 HTTP requests.
	now = now.Add(regionalNegCacheTTL - time.Second)
	failMode = false
	if got := FetchRegionalDomains(context.Background(), srv.Client()); got != nil {
		t.Fatalf("during cooldown = %v; want nil", got)
	}
	if calls != 1 {
		t.Fatalf("expected cooldown to skip fetch (calls=1), got %d", calls)
	}

	// After 5m cooldown -> retries and caches positive result.
	now = now.Add(2 * time.Second)
	got := FetchRegionalDomains(context.Background(), srv.Client())
	if calls != 2 || len(got) != 1 || got[0].Host != "gew1-spclient.spotify.com" {
		t.Fatalf("after cooldown: calls=%d got=%+v", calls, got)
	}
}

func TestMergeRegionalChecks(t *testing.T) {
	base := []DomainCheck{
		{Host: "gew1-spclient.spotify.com", Path: spclientProbePath, Method: http.MethodGet, ExpectedCodes: []int{401}},
		{Host: "api.spotify.com", Path: "/v1/me", Method: http.MethodGet, ExpectedCodes: []int{401}},
	}
	regional := []DomainCheck{
		{Host: "GEW1-SPCLIENT.SPOTIFY.COM", Path: spclientProbePath, Method: http.MethodGet, ExpectedCodes: []int{401}},
		{Host: "", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{401}},
		{Host: "guc3-dealer.g2.spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{401}},
	}

	merged := MergeRegionalChecks(base, regional)
	if len(merged) != 3 {
		t.Fatalf("len = %d; want 3 (%+v)", len(merged), merged)
	}
	if merged[0].Host != "gew1-spclient.spotify.com" || merged[1].Host != "api.spotify.com" || merged[2].Host != "guc3-dealer.g2.spotify.com" {
		t.Fatalf("unexpected order: %+v", merged)
	}
	merged[2].ExpectedCodes[0] = 999
	if regional[2].ExpectedCodes[0] != 401 {
		t.Error("mutating merged result mutated regional input")
	}

	// Empty regional returns a cloned copy of base.
	emptyMerged := MergeRegionalChecks(base, nil)
	if len(emptyMerged) != len(base) {
		t.Fatalf("empty merge len = %d; want %d", len(emptyMerged), len(base))
	}
	emptyMerged[0].ExpectedCodes[0] = 555
	if base[0].ExpectedCodes[0] != 401 {
		t.Error("mutating empty-merge result mutated base input")
	}

	// Surrounding whitespace in r.Host is trimmed before deduplication and output.
	trimmed := MergeRegionalChecks(base, []DomainCheck{
		{Host: "  api.spotify.com  ", Path: "/v1/me", Method: http.MethodGet, ExpectedCodes: []int{401}},
		{Host: "  gae2-spclient.spotify.com  ", Path: spclientProbePath, Method: http.MethodGet, ExpectedCodes: []int{401}},
	})
	if len(trimmed) != 3 || trimmed[2].Host != "gae2-spclient.spotify.com" {
		t.Fatalf("unexpected trimmed merge: %+v", trimmed)
	}
}

func TestFetchRegionalDomainsSingleflight(t *testing.T) {
	origURL := apResolveURL
	t.Cleanup(func() {
		apResolveURL = origURL
		resetRegionalCache()
	})
	resetRegionalCache()

	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		_, _ = w.Write([]byte(`{"spclient":["gew1-spclient.spotify.com:443"]}`))
	}))
	defer srv.Close()
	apResolveURL = srv.URL

	var wg sync.WaitGroup
	results := make([][]DomainCheck, 3)
	wg.Add(1)
	go func() {
		defer wg.Done()
		results[0] = FetchRegionalDomains(context.Background(), srv.Client())
	}()
	<-started

	// Follower with canceled ctx returns nil without aborting owner.
	canceledCtx, cancel := context.WithCancel(context.Background())
	wg.Add(1)
	go func() {
		defer wg.Done()
		cancel()
		results[1] = FetchRegionalDomains(canceledCtx, srv.Client())
	}()

	// Follower waiting for owner gets the same singleflight result.
	wg.Add(1)
	go func() {
		defer wg.Done()
		results[2] = FetchRegionalDomains(context.Background(), srv.Client())
	}()
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 singleflight HTTP call, got %d", got)
	}
	if len(results[0]) != 1 || len(results[2]) != 1 || results[0][0].Host != "gew1-spclient.spotify.com" {
		t.Fatalf("unexpected singleflight results: %+v", results)
	}
}

func TestSafeAPResolveClientGuards(t *testing.T) {
	c := newSafeAPResolveClient()
	if c.CheckRedirect == nil {
		t.Fatal("CheckRedirect is nil")
	}
	prev, _ := http.NewRequest(http.MethodGet, "https://apresolve.spotify.com/", nil)
	for _, bad := range []string{
		"http://apresolve.spotify.com/",
		"https://user:pass@apresolve.spotify.com/",
		"https:///empty",
		"https://evil.example/",
		"https://apresolve.spotify.com:8443/",
		"https://127.0.0.1/",
		"https://[::1]/",
		"https://[64:ff9b::127.0.0.1]/",
	} {
		req, _ := http.NewRequest(http.MethodGet, bad, nil)
		if err := c.CheckRedirect(req, []*http.Request{prev}); err == nil {
			t.Errorf("expected redirect %s to be rejected", bad)
		}
	}
	okReq, _ := http.NewRequest(http.MethodGet, "https://apresolve.spotify.com/next", nil)
	okReq.Header.Set("Authorization", "Bearer secret")
	okReq.Header.Set("Cookie", "sid=1")
	if err := c.CheckRedirect(okReq, []*http.Request{prev}); err != nil {
		t.Errorf("unexpected error for safe redirect: %v", err)
	}
	if okReq.Header.Get("Authorization") != "" || okReq.Header.Get("Cookie") != "" {
		t.Error("expected sensitive headers stripped on redirect")
	}
	if err := c.CheckRedirect(okReq, make([]*http.Request, maxSafeRedirects)); err == nil {
		t.Error("expected max redirects error")
	}
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr.DialContext == nil {
		t.Fatal("expected *http.Transport with DialContext")
	}
	if _, err := tr.DialContext(context.Background(), "tcp", "127.0.0.1:443"); err == nil {
		t.Error("expected loopback dial rejected")
	}
}
