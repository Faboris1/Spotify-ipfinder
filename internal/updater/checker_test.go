package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestReleaseCheckerETagNotModified(t *testing.T) {
	hashV24 := sha256Hex([]byte("bin-v2.4.0"))
	hashV25 := sha256Hex([]byte("bin-v2.5.0"))

	var mu sync.Mutex
	curETag := `W/"rel-etag-1"`
	curRel := validReleasePayload("v2.4.0", "sha256:"+hashV24, "", "", 1024)
	curRel.Assets[1].State = "uploaded"
	var gotIfNoneMatch []string
	var statusLog []int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		etag := curETag
		rel := curRel
		inm := r.Header.Get("If-None-Match")
		gotIfNoneMatch = append(gotIfNoneMatch, inm)
		mu.Unlock()

		if etag != "" && inm == etag {
			mu.Lock()
			statusLog = append(statusLog, http.StatusNotModified)
			mu.Unlock()
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		mu.Lock()
		statusLog = append(statusLog, http.StatusOK)
		mu.Unlock()
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rel)
	}))
	defer srv.Close()

	checker := NewReleaseCheckerWithClient(srv.Client(), srv.URL)

	// 1. Initial fetch -> 200 OK, caches ETag.
	asset, avail, err := checker.CheckLatest(context.Background(), "v2.3.1")
	if err != nil || !avail || asset.Tag != "v2.4.0" || asset.SHA256 != hashV24 {
		t.Fatalf("call 1: asset=%+v avail=%v err=%v", asset, avail, err)
	}

	// 2. Second fetch -> sends weak ETag verbatim, gets 304, returns cached asset.
	asset, avail, err = checker.CheckLatest(context.Background(), "v2.3.1")
	if err != nil || !avail || asset.Tag != "v2.4.0" || asset.SHA256 != hashV24 {
		t.Fatalf("call 2 (304): asset=%+v avail=%v err=%v", asset, avail, err)
	}

	// 3. New release published with new ETag -> 200 OK, updates cache.
	mu.Lock()
	curETag = `W/"rel-etag-2"`
	curRel = validReleasePayload("v2.5.0", "sha256:"+hashV25, "", "", 2048)
	curRel.Assets[1].State = "uploaded"
	mu.Unlock()

	asset, avail, err = checker.CheckLatest(context.Background(), "v2.3.1")
	if err != nil || !avail || asset.Tag != "v2.5.0" || asset.SHA256 != hashV25 {
		t.Fatalf("call 3 (updated): asset=%+v avail=%v err=%v", asset, avail, err)
	}

	// 4. Same version against 304 -> avail=false, tag preserved.
	asset, avail, err = checker.CheckLatest(context.Background(), "v2.5.0")
	if err != nil || avail || asset.Tag != "v2.5.0" {
		t.Fatalf("call 4 (304 up-to-date): asset=%+v avail=%v err=%v", asset, avail, err)
	}

	// 5. Server stops sending ETag -> clears cached ETag on next 200.
	mu.Lock()
	curETag = ""
	mu.Unlock()
	if _, _, err := checker.CheckLatest(context.Background(), "v2.5.0"); err != nil {
		t.Fatalf("call 5: %v", err)
	}
	if _, _, err := checker.CheckLatest(context.Background(), "v2.5.0"); err != nil {
		t.Fatalf("call 6: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	wantINM := []string{"", `W/"rel-etag-1"`, `W/"rel-etag-1"`, `W/"rel-etag-2"`, `W/"rel-etag-2"`, ""}
	wantStatus := []int{200, 304, 200, 304, 200, 200}
	if fmt.Sprint(gotIfNoneMatch) != fmt.Sprint(wantINM) {
		t.Fatalf("If-None-Match sequence = %q, want %q", gotIfNoneMatch, wantINM)
	}
	if fmt.Sprint(statusLog) != fmt.Sprint(wantStatus) {
		t.Fatalf("status sequence = %v, want %v", statusLog, wantStatus)
	}
}

func TestReleaseCheckerPendingDoesNotCacheETag(t *testing.T) {
	hash := sha256Hex([]byte("bin-ready"))
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 2 && r.Header.Get("If-None-Match") != "" {
			t.Errorf("expected no If-None-Match after pending release, got %q", r.Header.Get("If-None-Match"))
		}
		w.Header().Set("ETag", `W/"same-etag"`)
		rel := validReleasePayload("v2.4.0", "sha256:"+hash, "", "", 100)
		if n == 1 {
			rel.Assets[1].State = "starter"
		} else {
			rel.Assets[1].State = "uploaded"
		}
		_ = json.NewEncoder(w).Encode(rel)
	}))
	defer srv.Close()

	checker := NewReleaseCheckerWithClient(srv.Client(), srv.URL)
	if _, _, err := checker.CheckLatest(context.Background(), "v2.3.1"); !errors.Is(err, ErrReleaseAssetPending) {
		t.Fatalf("call 1: expected ErrReleaseAssetPending, got %v", err)
	}
	asset, avail, err := checker.CheckLatest(context.Background(), "v2.3.1")
	if err != nil || !avail || asset.Tag != "v2.4.0" {
		t.Fatalf("call 2: asset=%+v avail=%v err=%v", asset, avail, err)
	}
}

func TestReleaseCheckerConcurrentSafe(t *testing.T) {
	hash := sha256Hex([]byte("concurrent-bin"))
	rel := validReleasePayload("v2.4.0", "sha256:"+hash, "", "", 128)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"etag-conc"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"etag-conc"`)
		_ = json.NewEncoder(w).Encode(rel)
	}))
	defer srv.Close()

	checker := NewReleaseCheckerWithClient(srv.Client(), srv.URL)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			asset, avail, err := checker.CheckLatest(context.Background(), "v2.3.1")
			if err != nil || !avail || asset.Tag != "v2.4.0" {
				t.Errorf("concurrent CheckLatest: asset=%+v avail=%v err=%v", asset, avail, err)
			}
		}()
	}
	wg.Wait()
}

func TestRateLimitErrorParsingAndBodyDrain(t *testing.T) {
	t.Run("429 with numeric Retry-After", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"secondary rate limit"}`))
		}))
		defer srv.Close()

		_, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.3.1")
		var rlErr *RateLimitError
		if !errors.As(err, &rlErr) {
			t.Fatalf("expected *RateLimitError, got %T (%v)", err, err)
		}
		if rlErr.StatusCode != http.StatusTooManyRequests || rlErr.RetryAfter != 120*time.Second || rlErr.ResetAt.IsZero() {
			t.Fatalf("unexpected RateLimitError: %+v", rlErr)
		}
	})

	t.Run("403 with X-RateLimit-Remaining 0 and X-RateLimit-Reset", func(t *testing.T) {
		resetTime := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(resetTime.Unix(), 10))
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
		}))
		defer srv.Close()

		_, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.3.1")
		var rlErr *RateLimitError
		if !errors.As(err, &rlErr) {
			t.Fatalf("expected *RateLimitError, got %T (%v)", err, err)
		}
		if rlErr.StatusCode != http.StatusForbidden || !rlErr.ResetAt.Equal(resetTime.UTC()) || rlErr.RetryAfter <= 0 {
			t.Fatalf("unexpected RateLimitError: %+v (want ResetAt=%v)", rlErr, resetTime.UTC())
		}
	})

	t.Run("403 with HTTP-date Retry-After", func(t *testing.T) {
		target := time.Now().UTC().Add(15 * time.Minute).Truncate(time.Second)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", target.Format(http.TimeFormat))
			w.WriteHeader(http.StatusForbidden)
		}))
		defer srv.Close()

		_, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.3.1")
		var rlErr *RateLimitError
		if !errors.As(err, &rlErr) {
			t.Fatalf("expected *RateLimitError, got %T (%v)", err, err)
		}
		if !rlErr.ResetAt.Equal(target) || rlErr.RetryAfter <= 0 {
			t.Fatalf("unexpected RateLimitError: %+v", rlErr)
		}
	})

	t.Run("403 without rate limit headers is not RateLimitError", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("forbidden"))
		}))
		defer srv.Close()

		_, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.3.1")
		var rlErr *RateLimitError
		if err == nil || errors.As(err, &rlErr) {
			t.Fatalf("expected non-RateLimitError for plain 403, got %T (%v)", err, err)
		}
	})

	t.Run("403 secondary rate limit in body returns RateLimitError", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", "55")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"You have exceeded a secondary rate limit."}`))
		}))
		defer srv.Close()

		_, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.3.1")
		var rlErr *RateLimitError
		if !errors.As(err, &rlErr) || rlErr.StatusCode != http.StatusForbidden {
			t.Fatalf("expected *RateLimitError(403) for secondary rate limit body, got %T (%v)", err, err)
		}
	})
}

func TestFetchLatestAssetDraftPrereleaseAndAssetState(t *testing.T) {
	hash := sha256Hex([]byte("bin"))

	t.Run("draft release ignored as unavailable", func(t *testing.T) {
		rel := validReleasePayload("v2.4.0", "sha256:"+hash, "", "", 100)
		rel.Draft = true
		srv := newReleaseServer(t, http.StatusOK, rel)
		_, avail, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.3.1")
		if err != nil || avail {
			t.Fatalf("expected avail=false err=nil for draft, got avail=%v err=%v", avail, err)
		}
	})

	t.Run("prerelease ignored as unavailable", func(t *testing.T) {
		rel := validReleasePayload("v2.4.0", "sha256:"+hash, "", "", 100)
		rel.Prerelease = true
		srv := newReleaseServer(t, http.StatusOK, rel)
		_, avail, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.3.1")
		if err != nil || avail {
			t.Fatalf("expected avail=false err=nil for prerelease, got avail=%v err=%v", avail, err)
		}
	})

	t.Run("asset state starter returns ErrReleaseAssetPending", func(t *testing.T) {
		rel := validReleasePayload("v2.4.0", "sha256:"+hash, "", "", 100)
		rel.Assets[1].State = "starter"
		srv := newReleaseServer(t, http.StatusOK, rel)
		_, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.3.1")
		if !errors.Is(err, ErrReleaseAssetPending) {
			t.Fatalf("expected ErrReleaseAssetPending for state=starter, got %v", err)
		}
	})

	t.Run("missing asset returns ErrReleaseAssetPending", func(t *testing.T) {
		rel := releaseResponse{
			TagName: "v2.4.0",
			HTMLURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.4.0",
			Assets:  []releaseAsset{{Name: "other.zip"}},
		}
		srv := newReleaseServer(t, http.StatusOK, rel)
		_, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.3.1")
		if !errors.Is(err, ErrReleaseAssetPending) {
			t.Fatalf("expected ErrReleaseAssetPending for missing exe, got %v", err)
		}
	})

	t.Run("missing sha256 returns ErrReleaseAssetPending", func(t *testing.T) {
		rel := validReleasePayload("v2.4.0", "", "notes without hash", "", 100)
		srv := newReleaseServer(t, http.StatusOK, rel)
		_, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.3.1")
		if !errors.Is(err, ErrReleaseAssetPending) || !strings.Contains(err.Error(), "missing SHA-256") {
			t.Fatalf("expected ErrReleaseAssetPending wrapping missing SHA-256, got %v", err)
		}
	})

	t.Run("conflicting sha256 is NOT ErrReleaseAssetPending", func(t *testing.T) {
		other := sha256Hex([]byte("other"))
		rel := validReleasePayload("v2.4.0", "sha256:"+hash, ExpectedAssetName+" "+other, "", 100)
		srv := newReleaseServer(t, http.StatusOK, rel)
		_, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.3.1")
		if err == nil || errors.Is(err, ErrReleaseAssetPending) {
			t.Fatalf("expected hard integrity error (not pending), got %v", err)
		}
	})
}

func TestFetchLatestAssetHostPinningAndCallerTimeout(t *testing.T) {
	t.Run("client nil pins host to api.github.com", func(t *testing.T) {
		for _, bad := range []string{
			"https://evil.example/repos/Faboris1/Spotify-ipfinder/releases/latest",
			"https://api.github.com:8443/repos/Faboris1/Spotify-ipfinder/releases/latest",
			"https://github.com/Faboris1/Spotify-ipfinder/releases/latest",
		} {
			if _, _, err := FetchLatestAsset(context.Background(), nil, bad, "v2.3.1"); err == nil {
				t.Errorf("expected error for non-pinned apiURL %q with nil client", bad)
			}
		}
	})

	t.Run("enforces apiTimeout when caller client has Timeout 0", func(t *testing.T) {
		var hasDeadline bool
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			_, hasDeadline = r.Context().Deadline()
			return nil, errors.New("stop")
		})
		client := &http.Client{Transport: rt, Timeout: 0}
		_, _, _ = FetchLatestAsset(context.Background(), client, "https://api.github.com/test", "v2.3.1")
		if !hasDeadline {
			t.Fatal("expected deadline enforced when client.Timeout == 0")
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestExportedSemver(t *testing.T) {
	maj, minV, pat, pre, ok := ParseSemver("v2.3.1-rc.2+meta")
	if !ok || maj != 2 || minV != 3 || pat != 1 || pre != "rc.2" {
		t.Fatalf("ParseSemver unexpected: %d.%d.%d-%q ok=%v", maj, minV, pat, pre, ok)
	}
	if _, _, _, _, ok := ParseSemver("invalid"); ok {
		t.Fatal("expected ParseSemver to reject invalid version")
	}
	if CompareSemver("v2.3.0", "v2.3.1") != -1 || CompareSemver("v2.3.1", "2.3.1") != 0 || CompareSemver("v2.4.0", "v2.3.1") != 1 {
		t.Fatal("CompareSemver mismatch")
	}
}

func TestReleaseCheckerEdgeCasesAndReparseGuards(t *testing.T) {
	t.Run("default NewReleaseChecker cancels cleanly and rejects bad apiURL", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c := NewReleaseChecker()
		if _, _, err := c.CheckLatest(ctx, "v2.3.1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		bad := NewReleaseCheckerWithClient(nil, "https://evil.example/latest")
		if _, _, err := bad.CheckLatest(context.Background(), "v2.3.1"); err == nil {
			t.Fatal("expected error for non-pinned apiURL")
		}
		def := NewReleaseCheckerWithClient(nil, "")
		if _, _, err := def.CheckLatest(ctx, "v2.3.1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled for empty apiURL checker, got %v", err)
		}
	})

	t.Run("unexpected 304 without cached release returns error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotModified)
		}))
		defer srv.Close()
		c := NewReleaseCheckerWithClient(srv.Client(), srv.URL)
		if _, _, err := c.CheckLatest(context.Background(), "v2.3.1"); err == nil || !strings.Contains(err.Error(), "304") {
			t.Fatalf("expected unexpected 304 error, got %v", err)
		}
	})

	t.Run("RateLimitError formatting variants", func(t *testing.T) {
		var nilErr *RateLimitError
		if !strings.Contains(nilErr.Error(), "rate limited") {
			t.Fatalf("unexpected nil error text: %q", nilErr.Error())
		}
		resetOnly := &RateLimitError{StatusCode: 403, ResetAt: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)}
		if !strings.Contains(resetOnly.Error(), "resets at") {
			t.Fatalf("unexpected resetOnly text: %q", resetOnly.Error())
		}
		statusOnly := &RateLimitError{StatusCode: 429}
		if !strings.Contains(statusOnly.Error(), "429") {
			t.Fatalf("unexpected statusOnly text: %q", statusOnly.Error())
		}
		retryOnly := &RateLimitError{StatusCode: 429, RetryAfter: 30 * time.Second}
		if !strings.Contains(retryOnly.Error(), "retry after") {
			t.Fatalf("unexpected retryOnly text: %q", retryOnly.Error())
		}
		if parseRateLimitError(nil, nil, time.Now()) != nil {
			t.Fatal("expected nil for nil response")
		}
	})

	t.Run("reparse point guards in apply and download", func(t *testing.T) {
		origRP := isReparsePoint
		origAnc := checkNoSymAncest
		t.Cleanup(func() {
			isReparsePoint = origRP
			checkNoSymAncest = origAnc
		})

		dir := t.TempDir()
		target := dir + `\Spotify-ipfinder.exe`
		isReparsePoint = func(string) (bool, error) { return true, nil }
		if _, err := openRegularFileNoSymlink(target); err == nil {
			t.Fatal("expected openRegularFileNoSymlink to reject reparse point")
		}
		if err := removeRegularIfExists(target + ".old"); err == nil {
			t.Fatal("expected removeRegularIfExists to reject reparse point")
		}
		CleanupOldBinary(target)
		if _, err := DownloadAndVerify(context.Background(), nil, ReleaseAsset{SHA256: strings.Repeat("a", 64)}, dir, nil); err == nil {
			t.Fatal("expected DownloadAndVerify to reject reparse point dir")
		}

		isReparsePoint = origRP
		checkNoSymAncest = func(string) error { return errors.New("reparse ancestor") }
		if err := validateTargetExe(target); err == nil {
			t.Fatal("expected validateTargetExe to reject unsafe ancestor")
		}
		if _, err := DownloadAndVerify(context.Background(), nil, ReleaseAsset{SHA256: strings.Repeat("a", 64)}, dir, nil); err == nil {
			t.Fatal("expected DownloadAndVerify to reject unsafe symlink ancestor")
		}
	})
}

func TestReleaseCheckerTwoStageHeadAndCaching(t *testing.T) {
	hashV24 := sha256Hex([]byte("bin-v2.4.0"))
	hashV25 := sha256Hex([]byte("bin-v2.5.0"))

	var mu sync.Mutex
	headStatus := http.StatusFound
	headLocation := "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.3.7"
	apiRel := validReleasePayload("v2.4.0", "sha256:"+hashV24, "", "", 1024)
	apiETag := `W/"etag-24"`
	apiLastMod := "Wed, 01 Jan 2026 10:00:00 GMT"
	var headCalls, apiCalls atomic.Int32
	var gotINM, gotIMS []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		st := headStatus
		loc := headLocation
		rel := apiRel
		etag := apiETag
		lm := apiLastMod
		mu.Unlock()

		if r.URL.Path == "/latest" {
			if r.Method != http.MethodHead {
				t.Errorf("stage 1 method = %s; want HEAD", r.Method)
			}
			headCalls.Add(1)
			if loc != "" {
				w.Header().Set("Location", loc)
			}
			w.WriteHeader(st)
			return
		}
		apiCalls.Add(1)
		mu.Lock()
		gotINM = append(gotINM, r.Header.Get("If-None-Match"))
		gotIMS = append(gotIMS, r.Header.Get("If-Modified-Since"))
		mu.Unlock()
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		if lm != "" {
			w.Header().Set("Last-Modified", lm)
		}
		_ = json.NewEncoder(w).Encode(rel)
	}))
	defer srv.Close()

	checker := newReleaseCheckerWithRedirect(srv.Client(), srv.URL+"/latest", srv.URL+"/api")
	defer checker.Close()

	// 1. Up-to-date via absolute 302 Location -> 0 API hits!
	asset, avail, err := checker.CheckLatest(context.Background(), "v2.3.7")
	if err != nil || avail || asset.Tag != "v2.3.7" || asset.ReleaseURL != "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.3.7" {
		t.Fatalf("up-to-date 302: asset=%+v avail=%v err=%v", asset, avail, err)
	}
	if apiCalls.Load() != 0 || headCalls.Load() != 1 {
		t.Fatalf("expected 1 HEAD and 0 API calls, got head=%d api=%d", headCalls.Load(), apiCalls.Load())
	}

	// 2. Relative 301 Location when up-to-date -> 0 API hits!
	mu.Lock()
	headStatus = http.StatusMovedPermanently
	headLocation = "/Faboris1/Spotify-ipfinder/releases/tag/v2.3.7"
	mu.Unlock()
	asset, avail, err = checker.CheckLatest(context.Background(), "v2.3.7")
	if err != nil || avail || asset.Tag != "v2.3.7" || asset.ReleaseURL != "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.3.7" {
		t.Fatalf("up-to-date relative 301: asset=%+v avail=%v err=%v", asset, avail, err)
	}
	if apiCalls.Load() != 0 {
		t.Fatalf("expected 0 API calls on relative 301, got %d", apiCalls.Load())
	}

	// 3. Newer uncached tag v2.4.0 -> HEAD + Stage 2 API (1 API hit), caches verified asset.
	mu.Lock()
	headStatus = http.StatusFound
	headLocation = "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.4.0"
	mu.Unlock()
	asset, avail, err = checker.CheckLatest(context.Background(), "v2.3.7")
	if err != nil || !avail || asset.Tag != "v2.4.0" || asset.SHA256 != hashV24 {
		t.Fatalf("uncached v2.4.0: asset=%+v avail=%v err=%v", asset, avail, err)
	}
	if apiCalls.Load() != 1 {
		t.Fatalf("expected 1 API call for uncached v2.4.0, got %d", apiCalls.Load())
	}

	// 4. Repeat check for cached newer tag v2.4.0 -> HEAD only, 0 additional API hits!
	asset, avail, err = checker.CheckLatest(context.Background(), "v2.3.7")
	if err != nil || !avail || asset.Tag != "v2.4.0" || asset.SHA256 != hashV24 {
		t.Fatalf("cached v2.4.0: asset=%+v avail=%v err=%v", asset, avail, err)
	}
	if apiCalls.Load() != 1 {
		t.Fatalf("expected 0 extra API calls for cached v2.4.0, got total %d", apiCalls.Load())
	}

	// 5. Newer tag v2.5.0 published -> Stage 2 sends verbatim If-None-Match & If-Modified-Since.
	mu.Lock()
	headLocation = "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.5.0"
	apiRel = validReleasePayload("v2.5.0", "sha256:"+hashV25, "", "", 2048)
	apiETag = `W/"etag-25"`
	mu.Unlock()
	asset, avail, err = checker.CheckLatest(context.Background(), "v2.3.7")
	if err != nil || !avail || asset.Tag != "v2.5.0" || asset.SHA256 != hashV25 {
		t.Fatalf("new v2.5.0: asset=%+v avail=%v err=%v", asset, avail, err)
	}
	if apiCalls.Load() != 2 {
		t.Fatalf("expected 2 total API calls, got %d", apiCalls.Load())
	}
	mu.Lock()
	if gotINM[1] != `W/"etag-24"` || gotIMS[1] != apiLastMod {
		t.Fatalf("conditional headers = (INM=%q, IMS=%q), want (%q, %q)", gotINM[1], gotIMS[1], `W/"etag-24"`, apiLastMod)
	}
	mu.Unlock()

	// 6. Invalid/malicious Stage-1 Location falls back safely to Stage 2.
	for _, badLoc := range []string{
		"https://evil.example/Faboris1/Spotify-ipfinder/releases/tag/v9.9.9",
		"http://github.com/Faboris1/Spotify-ipfinder/releases/tag/v9.9.9",
		"//evil.example/Faboris1/Spotify-ipfinder/releases/tag/v9.9.9",
		"/Faboris1/Spotify-ipfinder/releases/tag/v9.9.9/extra",
		"/Faboris1/Spotify-ipfinder/releases/tag/../v9.9.9",
		"/Faboris1/Spotify-ipfinder/releases/tag/not-semver",
		"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v9.9.9\r\nX-Injected: 1",
		"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v9.9.9?foo=bar",
	} {
		if _, _, ok := parseLatestTagLocation(badLoc); ok {
			t.Errorf("parseLatestTagLocation(%q) = ok; want false", badLoc)
		}
	}

	mu.Lock()
	headStatus = http.StatusServiceUnavailable
	headLocation = ""
	mu.Unlock()
	if _, _, err := checker.CheckLatest(context.Background(), "v2.3.7"); err != nil {
		t.Fatalf("HEAD 503 fallback failed: %v", err)
	}
	if apiCalls.Load() != 3 {
		t.Fatalf("expected fallback to Stage 2 on HEAD 503 (apiCalls=3), got %d", apiCalls.Load())
	}
}

func TestReleaseCheckerProactiveRateLimitAndSingleflight(t *testing.T) {
	hash := sha256Hex([]byte("sf-bin"))

	t.Run("proactive backoff on 200 with X-RateLimit-Remaining 0", func(t *testing.T) {
		now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		resetAt := now.Add(20 * time.Minute)
		var apiCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiCalls.Add(1)
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(resetAt.Unix(), 10))
			_ = json.NewEncoder(w).Encode(validReleasePayload("v2.4.0", "sha256:"+hash, "", "", 100))
		}))
		defer srv.Close()

		c := NewReleaseCheckerWithClient(srv.Client(), srv.URL)
		c.now = func() time.Time { return now }

		// First call succeeds (200 OK) and records proactive backoff window.
		asset, avail, err := c.CheckLatest(context.Background(), "v2.3.0")
		if err != nil || !avail || asset.Tag != "v2.4.0" {
			t.Fatalf("call 1: asset=%+v avail=%v err=%v", asset, avail, err)
		}
		// Second call before resetAt backs off proactively with 0 extra HTTP requests.
		_, _, err = c.CheckLatest(context.Background(), "v2.3.0")
		var rlErr *RateLimitError
		if !errors.As(err, &rlErr) || !rlErr.ResetAt.Equal(resetAt) || apiCalls.Load() != 1 {
			t.Fatalf("call 2: err=%v rlErr=%+v apiCalls=%d", err, rlErr, apiCalls.Load())
		}
		// After resetAt -> allowed to query API again.
		now = resetAt.Add(time.Second)
		if _, _, err := c.CheckLatest(context.Background(), "v2.3.0"); err != nil || apiCalls.Load() != 2 {
			t.Fatalf("call 3 after reset: err=%v apiCalls=%d", err, apiCalls.Load())
		}
	})

	t.Run("singleflight coalesces concurrent callers and respects per-caller ctx", func(t *testing.T) {
		release := make(chan struct{})
		entered := make(chan struct{}, 1)
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			select {
			case entered <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			_ = json.NewEncoder(w).Encode(validReleasePayload("v2.4.0", "sha256:"+hash, "", "", 100))
		}))
		defer srv.Close()

		c := NewReleaseCheckerWithClient(srv.Client(), srv.URL)
		var wg sync.WaitGroup
		shortCtx, shortCancel := context.WithCancel(context.Background())
		defer shortCancel()

		var shortErr error
		shortDone := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(shortDone)
			_, _, shortErr = c.CheckLatest(shortCtx, "v2.3.0")
		}()

		<-entered
		const followers = 5
		errs := make([]error, followers)
		for i := range followers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				asset, avail, err := c.CheckLatest(context.Background(), "v2.3.0")
				if err != nil {
					errs[idx] = err
					return
				}
				if !avail || asset.Tag != "v2.4.0" {
					errs[idx] = fmt.Errorf("unexpected result: %+v avail=%v", asset, avail)
				}
			}(i)
		}

		// Deterministically wait until all waiters joined the single flight.
		deadline := time.Now().Add(2 * time.Second)
		for {
			c.mu.Lock()
			w := 0
			if c.flight != nil {
				w = c.flight.waiters
			}
			c.mu.Unlock()
			if w == 1+followers {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %d waiters, got %d", 1+followers, w)
			}
			time.Sleep(time.Millisecond)
		}

		// Cancel shortCtx and wait for short caller to exit (releaseWaiter done) before releasing HTTP.
		shortCancel()
		<-shortDone
		close(release)
		wg.Wait()

		if !errors.Is(shortErr, context.Canceled) {
			t.Fatalf("short caller err = %v; want context.Canceled", shortErr)
		}
		for i, e := range errs {
			if e != nil {
				t.Errorf("follower %d err = %v", i, e)
			}
		}
		if calls.Load() != 1 {
			t.Fatalf("singleflight calls = %d; want 1", calls.Load())
		}
	})

	t.Run("persistent safe transport created and Close is safe", func(t *testing.T) {
		var nilChecker *ReleaseChecker
		nilChecker.Close()

		c := NewReleaseChecker()
		c.Close()
		client, _, _, err := c.resolveClientAndURLs()
		if err != nil || client == nil {
			t.Fatalf("resolveClientAndURLs: client=%v err=%v", client, err)
		}
		tr, ok := client.Transport.(*http.Transport)
		if !ok || tr.IdleConnTimeout != 90*time.Second || tr.MaxIdleConnsPerHost != 4 {
			t.Fatalf("unexpected persistent transport config: %#v", client.Transport)
		}
		client2, _, _, err := c.resolveClientAndURLs()
		if err != nil || client2 != client {
			t.Fatal("expected persistent client to be reused across checks")
		}
		c.Close()
	})
}

func TestReleaseCheckerRegressionsH03H04M10(t *testing.T) {
	hash := sha256Hex([]byte("reg-bin"))

	t.Run("H03 403 and 429 RateLimitError set backoff window", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			status int
			header map[string]string
			wantAt time.Duration
		}{
			{
				name:   "429 Retry-After",
				status: http.StatusTooManyRequests,
				header: map[string]string{"Retry-After": "90"},
				wantAt: 90 * time.Second,
			},
			{
				name:   "403 X-RateLimit-Remaining 0",
				status: http.StatusForbidden,
				header: map[string]string{"X-RateLimit-Remaining": "0"},
				wantAt: defaultProactiveRateLimitBackoff,
			},
			{
				name:   "429 fallback backoff without headers",
				status: http.StatusTooManyRequests,
				wantAt: defaultProactiveRateLimitBackoff,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
				var calls atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					n := calls.Add(1)
					if n == 1 {
						for k, v := range tc.header {
							w.Header().Set(k, v)
						}
						w.WriteHeader(tc.status)
						return
					}
					_ = json.NewEncoder(w).Encode(validReleasePayload("v2.4.0", "sha256:"+hash, "", "", 100))
				}))
				defer srv.Close()

				c := NewReleaseCheckerWithClient(srv.Client(), srv.URL)
				c.now = func() time.Time { return now }

				_, _, err := c.CheckLatest(context.Background(), "v2.3.0")
				var rlErr *RateLimitError
				if !errors.As(err, &rlErr) || calls.Load() != 1 {
					t.Fatalf("call 1: err=%v calls=%d", err, calls.Load())
				}
				// Subsequent call before backoff expiry must be blocked proactively (0 extra HTTP calls).
				_, _, err = c.CheckLatest(context.Background(), "v2.3.0")
				if !errors.As(err, &rlErr) || calls.Load() != 1 {
					t.Fatalf("call 2: expected proactive backoff with 1 call, err=%v calls=%d", err, calls.Load())
				}
				if !rlErr.ResetAt.Equal(now.Add(tc.wantAt)) {
					t.Fatalf("ResetAt=%v want=%v", rlErr.ResetAt, now.Add(tc.wantAt))
				}
				// After backoff expiry, request succeeds.
				now = now.Add(tc.wantAt + time.Second)
				asset, avail, err := c.CheckLatest(context.Background(), "v2.3.0")
				if err != nil || !avail || asset.Tag != "v2.4.0" || calls.Load() != 2 {
					t.Fatalf("call 3: asset=%+v avail=%v err=%v calls=%d", asset, avail, err, calls.Load())
				}
			})
		}
	})

	t.Run("H04 last waiter cancel removes flight immediately so new caller succeeds", func(t *testing.T) {
		firstEntered := make(chan struct{})
		releaseFirst := make(chan struct{})
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				close(firstEntered)
				<-releaseFirst
				return
			}
			_ = json.NewEncoder(w).Encode(validReleasePayload("v2.4.0", "sha256:"+hash, "", "", 100))
		}))
		defer srv.Close()
		defer close(releaseFirst)

		c := NewReleaseCheckerWithClient(srv.Client(), srv.URL)
		ctx1, cancel1 := context.WithCancel(context.Background())
		err1Ch := make(chan error, 1)
		go func() {
			_, _, err := c.CheckLatest(ctx1, "v2.3.0")
			err1Ch <- err
		}()
		<-firstEntered
		cancel1()
		if err := <-err1Ch; !errors.Is(err, context.Canceled) {
			t.Fatalf("caller 1 err = %v; want context.Canceled", err)
		}
		// While call 1's HTTP handler is still blocked, caller 2 must start a NEW flight and succeed.
		asset, avail, err := c.CheckLatest(context.Background(), "v2.3.0")
		if err != nil || !avail || asset.Tag != "v2.4.0" {
			t.Fatalf("caller 2: asset=%+v avail=%v err=%v", asset, avail, err)
		}
		if calls.Load() != 2 {
			t.Fatalf("expected 2 distinct upstream calls, got %d", calls.Load())
		}
	})

	t.Run("M10 coalesces distinct versions and evaluates CompareSemver per caller", func(t *testing.T) {
		entered := make(chan struct{}, 2)
		release := make(chan struct{})
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			entered <- struct{}{}
			<-release
			w.Header().Set("ETag", `"v24"`)
			_ = json.NewEncoder(w).Encode(validReleasePayload("v2.4.0", "sha256:"+hash, "", "", 100))
		}))
		defer srv.Close()

		c := NewReleaseCheckerWithClient(srv.Client(), srv.URL)
		var wg sync.WaitGroup
		var a1, a2 ReleaseAsset
		var av1, av2 bool
		var e1, e2 error

		wg.Add(2)
		go func() {
			defer wg.Done()
			a1, av1, e1 = c.CheckLatest(context.Background(), "v2.3.0")
		}()
		<-entered
		go func() {
			defer wg.Done()
			a2, av2, e2 = c.CheckLatest(context.Background(), "v2.4.0")
		}()

		deadline := time.Now().Add(2 * time.Second)
		for {
			c.mu.Lock()
			w := 0
			if c.flight != nil {
				w = c.flight.waiters
			}
			c.mu.Unlock()
			if w == 2 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for 2 coalesced waiters, got %d", w)
			}
			time.Sleep(time.Millisecond)
		}
		close(release)
		wg.Wait()

		if calls.Load() != 1 {
			t.Fatalf("calls = %d; want 1", calls.Load())
		}
		if e1 != nil || !av1 || a1.Tag != "v2.4.0" {
			t.Fatalf("caller v2.3.0: asset=%+v avail=%v err=%v", a1, av1, e1)
		}
		if e2 != nil || av2 || a2.Tag != "v2.4.0" {
			t.Fatalf("caller v2.4.0: asset=%+v avail=%v err=%v", a2, av2, e2)
		}
	})

	t.Run("M10 updateRateLimitWindow is monotonic", func(t *testing.T) {
		c := NewReleaseChecker()
		t1 := time.Date(2026, 12, 31, 13, 0, 0, 0, time.UTC)
		tEarlier := t1.Add(-5 * time.Minute)
		tLater := t1.Add(10 * time.Minute)

		c.updateRateLimitWindow(t1)
		c.updateRateLimitWindow(time.Time{})
		c.updateRateLimitWindow(tEarlier)
		if !c.apiRateLimitUntil.Equal(t1) {
			t.Fatalf("window regressed: got %v, want %v", c.apiRateLimitUntil, t1)
		}
		c.updateRateLimitWindow(tLater)
		if !c.apiRateLimitUntil.Equal(tLater) {
			t.Fatalf("window did not advance: got %v, want %v", c.apiRateLimitUntil, tLater)
		}
	})

	t.Run("M10 stage1 up-to-date coalesced with older caller falls back to stage2", func(t *testing.T) {
		headEntered := make(chan struct{}, 1)
		releaseHead := make(chan struct{})
		var apiCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/latest" {
				select {
				case headEntered <- struct{}{}:
				default:
				}
				<-releaseHead
				w.Header().Set("Location", "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.4.0")
				w.WriteHeader(http.StatusFound)
				return
			}
			apiCalls.Add(1)
			_ = json.NewEncoder(w).Encode(validReleasePayload("v2.4.0", "sha256:"+hash, "", "", 100))
		}))
		defer srv.Close()

		c := newReleaseCheckerWithRedirect(srv.Client(), srv.URL+"/latest", srv.URL+"/api")
		var wg sync.WaitGroup
		var avCur, avOld bool
		var errCur, errOld error
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, avCur, errCur = c.CheckLatest(context.Background(), "v2.4.0")
		}()
		<-headEntered
		go func() {
			defer wg.Done()
			_, avOld, errOld = c.CheckLatest(context.Background(), "v2.3.0")
		}()
		deadline := time.Now().Add(2 * time.Second)
		for {
			c.mu.Lock()
			w := 0
			if c.flight != nil {
				w = c.flight.waiters
			}
			c.mu.Unlock()
			if w == 2 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for 2 waiters, got %d", w)
			}
			time.Sleep(time.Millisecond)
		}
		close(releaseHead)
		wg.Wait()
		if errCur != nil || avCur {
			t.Fatalf("current caller: avail=%v err=%v", avCur, errCur)
		}
		if errOld != nil || !avOld || apiCalls.Load() != 1 {
			t.Fatalf("older caller: avail=%v err=%v apiCalls=%d", avOld, errOld, apiCalls.Load())
		}
	})
}
