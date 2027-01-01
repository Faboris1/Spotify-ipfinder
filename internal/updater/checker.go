package updater

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultProactiveRateLimitBackoff = 15 * time.Minute

// ErrReleaseAssetPending indicates a newer stable GitHub release exists, but
// its Windows executable asset or SHA-256 checksum is not ready yet.
var ErrReleaseAssetPending = errors.New("release asset not yet uploaded or missing SHA-256")

// RateLimitError reports a GitHub API rate-limit response (HTTP 403/429) or
// proactive backoff after X-RateLimit-Remaining reaches 0.
type RateLimitError struct {
	StatusCode int
	ResetAt    time.Time
	RetryAfter time.Duration
}

// Error implements the error interface.
func (e *RateLimitError) Error() string {
	if e == nil {
		return "release API rate limited"
	}
	if e.RetryAfter > 0 {
		return fmt.Sprintf("release API rate limited (status %d, retry after %s)", e.StatusCode, e.RetryAfter.Round(time.Second))
	}
	if !e.ResetAt.IsZero() {
		return fmt.Sprintf("release API rate limited (status %d, resets at %s)", e.StatusCode, e.ResetAt.UTC().Format(time.RFC3339))
	}
	return fmt.Sprintf("release API rate limited (status %d)", e.StatusCode)
}

func parseRateLimitError(resp *http.Response, body []byte, now time.Time) *RateLimitError {
	if resp == nil {
		return nil
	}
	retryRaw := strings.TrimSpace(resp.Header.Get("Retry-After"))
	remRaw := strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining"))
	resetRaw := strings.TrimSpace(resp.Header.Get("X-RateLimit-Reset"))

	secondaryBody := resp.StatusCode == http.StatusForbidden &&
		len(body) > 0 && strings.Contains(strings.ToLower(string(body)), "rate limit")
	isRateLimit := resp.StatusCode == http.StatusTooManyRequests ||
		(resp.StatusCode == http.StatusForbidden && (remRaw == "0" || retryRaw != "" || secondaryBody))
	if !isRateLimit {
		return nil
	}
	rl := &RateLimitError{StatusCode: resp.StatusCode}
	applyRetryAfterHeader(rl, retryRaw, now)
	if rl.ResetAt.IsZero() {
		applyRateLimitResetHeader(rl, resetRaw, now)
	}
	return rl
}

func applyRetryAfterHeader(rl *RateLimitError, retryRaw string, now time.Time) {
	if retryRaw == "" {
		return
	}
	if secs, err := strconv.Atoi(retryRaw); err == nil && secs >= 0 {
		rl.RetryAfter = time.Duration(secs) * time.Second
		rl.ResetAt = now.UTC().Add(rl.RetryAfter)
	} else if t, err := http.ParseTime(retryRaw); err == nil {
		rl.ResetAt = t.UTC()
		if d := t.Sub(now); d > 0 {
			rl.RetryAfter = d
		}
	}
}

func applyRateLimitResetHeader(rl *RateLimitError, resetRaw string, now time.Time) {
	if resetRaw == "" {
		return
	}
	if unixSec, err := strconv.ParseInt(resetRaw, 10, 64); err == nil && unixSec > 0 {
		rl.ResetAt = time.Unix(unixSec, 0).UTC()
		if d := rl.ResetAt.Sub(now); d > 0 {
			rl.RetryAfter = d
		}
	}
}

func parseExhaustedResetAt(resp *http.Response, now time.Time) time.Time {
	if resp == nil || strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining")) != "0" {
		return time.Time{}
	}
	resetRaw := strings.TrimSpace(resp.Header.Get("X-RateLimit-Reset"))
	if unixSec, err := strconv.ParseInt(resetRaw, 10, 64); err == nil && unixSec > 0 {
		if resetAt := time.Unix(unixSec, 0).UTC(); resetAt.After(now) {
			return resetAt
		}
	}
	return now.UTC().Add(defaultProactiveRateLimitBackoff)
}

type checkFlight struct {
	version string
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	asset   ReleaseAsset
	avail   bool
	err     error
}

// ReleaseChecker performs thread-safe, singleflight two-stage GitHub release checks.
//
// Stage 1 (default endpoint): sends a HEAD request to github.com/.../releases/latest
// without following redirects, consuming 0 GitHub REST API quota. When the
// redirected tag is up-to-date or matches an already cached verified ReleaseAsset,
// Stage 2 is skipped completely.
//
// Stage 2 (api.github.com): queries the GitHub REST API (with verbatim
// If-None-Match and If-Modified-Since headers) only when an uncached newer tag
// is found, Stage 1 fails or returns an unexpected status, or a custom test
// apiURL is configured. HTTP 304 Not Modified saves response payload bytes but
// still counts against GitHub's 60 req/hr unauthenticated core API quota.
type ReleaseChecker struct {
	mu                sync.Mutex
	client            *http.Client
	ownedClient       *http.Client
	ownedTr           *http.Transport
	apiURL            string
	redirectURL       string
	etag              string
	lastModified      string
	hasCached         bool
	cachedRel         releaseResponse
	hasVerifiedAsset  bool
	cachedAsset       ReleaseAsset
	apiRateLimitUntil time.Time
	now               func() time.Time
	flights           map[string]*checkFlight
}

// NewReleaseChecker returns a ReleaseChecker targeting LatestReleaseAPIURL with
// Stage-1 zero-quota HEAD checks and a persistent SSRF-safe HTTP transport.
func NewReleaseChecker() *ReleaseChecker {
	return &ReleaseChecker{
		apiURL:      LatestReleaseAPIURL,
		redirectURL: LatestReleaseRedirectURL,
		now:         time.Now,
	}
}

// NewReleaseCheckerWithClient returns a ReleaseChecker with a custom HTTP
// client and API URL (primarily for tests). Empty apiURL defaults to
// LatestReleaseAPIURL; custom API URLs bypass Stage-1 redirect checks.
func NewReleaseCheckerWithClient(client *http.Client, apiURL string) *ReleaseChecker {
	apiURL = strings.TrimSpace(apiURL)
	if apiURL == "" {
		apiURL = LatestReleaseAPIURL
	}
	redirectURL := ""
	if client == nil && apiURL == LatestReleaseAPIURL {
		redirectURL = LatestReleaseRedirectURL
	}
	return &ReleaseChecker{
		client:      client,
		apiURL:      apiURL,
		redirectURL: redirectURL,
		now:         time.Now,
	}
}

func newReleaseCheckerWithRedirect(client *http.Client, redirectURL, apiURL string) *ReleaseChecker {
	if strings.TrimSpace(apiURL) == "" {
		apiURL = LatestReleaseAPIURL
	}
	return &ReleaseChecker{
		client:      client,
		apiURL:      apiURL,
		redirectURL: strings.TrimSpace(redirectURL),
		now:         time.Now,
	}
}

// Close releases idle connections held by the checker's persistent internal
// HTTP transport. It is a no-op when a custom client was injected.
func (c *ReleaseChecker) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	tr := c.ownedTr
	c.mu.Unlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

func (c *ReleaseChecker) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// CheckLatest checks for a newer release using two-stage checks (Stage-1 zero-quota
// HEAD redirect when targeting the default GitHub release endpoint, falling back
// to Stage-2 conditional api.github.com GET when needed). Concurrent callers for
// the same currentVersion share a single in-flight check while respecting their
// own context cancellation.
func (c *ReleaseChecker) CheckLatest(ctx context.Context, currentVersion string) (ReleaseAsset, bool, error) {
	if err := ctx.Err(); err != nil {
		return ReleaseAsset{}, false, err
	}
	flight, flightCtx := c.joinOrStartFlight(currentVersion)
	if flightCtx != nil {
		go c.runFlight(flightCtx, flight)
	}
	select {
	case <-flight.done:
		return flight.asset, flight.avail, flight.err
	case <-ctx.Done():
		c.releaseWaiter(flight)
		return ReleaseAsset{}, false, ctx.Err()
	}
}

func (c *ReleaseChecker) joinOrStartFlight(currentVersion string) (*checkFlight, context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.flights == nil {
		c.flights = make(map[string]*checkFlight)
	}
	if existing := c.flights[currentVersion]; existing != nil {
		existing.waiters++
		return existing, nil
	}
	flightCtx, cancel := context.WithCancel(context.Background())
	flight := &checkFlight{
		version: currentVersion,
		done:    make(chan struct{}),
		cancel:  cancel,
		waiters: 1,
	}
	c.flights[currentVersion] = flight
	return flight, flightCtx
}

func (c *ReleaseChecker) releaseWaiter(flight *checkFlight) {
	c.mu.Lock()
	flight.waiters--
	if flight.waiters == 0 {
		flight.cancel()
	}
	c.mu.Unlock()
}

func (c *ReleaseChecker) runFlight(flightCtx context.Context, flight *checkFlight) {
	defer flight.cancel()
	asset, avail, err := c.doCheckLatest(flightCtx, flight.version)
	c.mu.Lock()
	if c.flights[flight.version] == flight {
		delete(c.flights, flight.version)
	}
	flight.asset, flight.avail, flight.err = asset, avail, err
	close(flight.done)
	c.mu.Unlock()
}

func (c *ReleaseChecker) doCheckLatest(ctx context.Context, currentVersion string) (ReleaseAsset, bool, error) {
	client, apiURL, redirectURL, err := c.resolveClientAndURLs()
	if err != nil {
		return ReleaseAsset{}, false, err
	}
	if redirectURL != "" {
		asset, avail, handled, stage1Err := c.tryStage1Redirect(ctx, client, redirectURL, currentVersion)
		if stage1Err != nil {
			return ReleaseAsset{}, false, stage1Err
		}
		if handled {
			return asset, avail, nil
		}
	}
	return c.checkStage2API(ctx, client, apiURL, currentVersion)
}

func (c *ReleaseChecker) resolveClientAndURLs() (*http.Client, string, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	apiURL := strings.TrimSpace(c.apiURL)
	if apiURL == "" {
		apiURL = LatestReleaseAPIURL
	}
	redirectURL := strings.TrimSpace(c.redirectURL)
	if c.client != nil {
		return c.client, apiURL, redirectURL, nil
	}
	if err := validateAPIURL(apiURL); err != nil {
		return nil, "", "", err
	}
	if redirectURL != "" {
		if err := validateRepoURL(redirectURL, githubRepoPathPrefix, "release redirect URL"); err != nil {
			return nil, "", "", err
		}
	}
	if c.ownedClient == nil {
		c.ownedClient, c.ownedTr = newPersistentSafeClient(apiTimeout, checkSafeAPIRedirect)
	}
	return c.ownedClient, apiURL, redirectURL, nil
}

func (c *ReleaseChecker) tryStage1Redirect(ctx context.Context, client *http.Client, redirectURL, currentVersion string) (ReleaseAsset, bool, bool, error) {
	tag, canonicalURL, ok := fetchLatestTagRedirect(ctx, client, redirectURL)
	if ctx.Err() != nil {
		return ReleaseAsset{}, false, false, ctx.Err()
	}
	if !ok {
		return ReleaseAsset{}, false, false, nil
	}
	if CompareSemver(currentVersion, tag) >= 0 {
		return ReleaseAsset{Tag: tag, ReleaseURL: canonicalURL}, false, true, nil
	}
	if asset, hit := c.lookupVerifiedCachedAsset(tag, currentVersion); hit {
		return asset, true, true, nil
	}
	return ReleaseAsset{}, false, false, nil
}

func (c *ReleaseChecker) lookupVerifiedCachedAsset(tag, currentVersion string) (ReleaseAsset, bool) {
	c.mu.Lock()
	hasAsset := c.hasVerifiedAsset && c.cachedAsset.Tag == tag
	asset := c.cachedAsset
	hasRel := c.hasCached && strings.TrimSpace(c.cachedRel.TagName) == tag
	rel := c.cachedRel
	c.mu.Unlock()
	if hasAsset && CompareSemver(currentVersion, tag) < 0 {
		return asset, true
	}
	if hasRel {
		if built, avail, err := buildReleaseAsset(rel, currentVersion); err == nil && avail {
			c.mu.Lock()
			c.cachedAsset = built
			c.hasVerifiedAsset = true
			c.mu.Unlock()
			return built, true
		}
	}
	return ReleaseAsset{}, false
}

func (c *ReleaseChecker) checkStage2API(ctx context.Context, client *http.Client, apiURL, currentVersion string) (ReleaseAsset, bool, error) {
	now := c.clock()
	if rlErr := c.checkProactiveRateLimit(now); rlErr != nil {
		return ReleaseAsset{}, false, rlErr
	}
	condETag, condLastMod := c.snapshotConditionalHeaders()
	res, err := fetchReleaseConditional(ctx, client, apiURL, condETag, condLastMod, now)
	if err != nil {
		return ReleaseAsset{}, false, err
	}
	c.updateRateLimitWindow(res.exhaustedAt)
	if res.notModified {
		return c.handleNotModified(currentVersion, res.etag, res.lastModified)
	}
	asset, avail, buildErr := buildReleaseAsset(res.rel, currentVersion)
	c.updateCache(res.rel, res.etag, res.lastModified, asset, avail, buildErr)
	return asset, avail, buildErr
}

func (c *ReleaseChecker) checkProactiveRateLimit(now time.Time) *RateLimitError {
	c.mu.Lock()
	until := c.apiRateLimitUntil
	c.mu.Unlock()
	if !until.IsZero() && now.Before(until) {
		return &RateLimitError{
			StatusCode: http.StatusForbidden,
			ResetAt:    until,
			RetryAfter: until.Sub(now),
		}
	}
	return nil
}

func (c *ReleaseChecker) updateRateLimitWindow(exhaustedAt time.Time) {
	c.mu.Lock()
	c.apiRateLimitUntil = exhaustedAt
	c.mu.Unlock()
}

func (c *ReleaseChecker) snapshotConditionalHeaders() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.hasCached {
		return "", ""
	}
	return c.etag, c.lastModified
}

func (c *ReleaseChecker) handleNotModified(currentVersion, respETag, respLastMod string) (ReleaseAsset, bool, error) {
	c.mu.Lock()
	hasCached := c.hasCached
	cached := c.cachedRel
	if !hasCached {
		c.etag = ""
		c.lastModified = ""
	} else {
		if respETag != "" {
			c.etag = respETag
		}
		if respLastMod != "" {
			c.lastModified = respLastMod
		}
	}
	c.mu.Unlock()
	if !hasCached {
		return ReleaseAsset{}, false, errors.New("unexpected 304 Not Modified without cached release")
	}
	return buildReleaseAsset(cached, currentVersion)
}

func (c *ReleaseChecker) updateCache(rel releaseResponse, respETag, respLastMod string, asset ReleaseAsset, avail bool, buildErr error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if errors.Is(buildErr, ErrReleaseAssetPending) {
		c.clearCacheLocked()
		return
	}
	if buildErr != nil {
		return
	}
	if respETag == "" && respLastMod == "" {
		c.clearCacheLocked()
	} else {
		c.etag = respETag
		c.lastModified = respLastMod
		c.cachedRel = rel
		c.hasCached = true
	}
	if avail {
		c.cachedAsset = asset
		c.hasVerifiedAsset = true
	} else {
		c.cachedAsset = ReleaseAsset{}
		c.hasVerifiedAsset = false
	}
}

func (c *ReleaseChecker) clearCacheLocked() {
	c.etag = ""
	c.lastModified = ""
	c.hasCached = false
	c.cachedRel = releaseResponse{}
	c.hasVerifiedAsset = false
	c.cachedAsset = ReleaseAsset{}
}

func fetchLatestTagRedirect(ctx context.Context, client *http.Client, redirectURL string) (string, string, bool) {
	if client.Timeout == 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, apiTimeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, redirectURL, nil)
	if err != nil {
		return "", "", false
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := noRedirectClient(client).Do(req)
	if err != nil {
		return "", "", false
	}
	defer func() { _ = resp.Body.Close() }()
	drainBody(resp.Body)
	if resp.StatusCode != http.StatusMovedPermanently && resp.StatusCode != http.StatusFound {
		return "", "", false
	}
	return parseLatestTagLocation(resp.Header.Get("Location"))
}

func parseLatestTagLocation(loc string) (string, string, bool) {
	if hasControlChars(loc) {
		return "", "", false
	}
	raw := strings.TrimSpace(loc)
	if raw == "" {
		return "", "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", "", false
	}
	if u.Scheme != "" || u.Host != "" {
		if !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Host, "github.com") {
			return "", "", false
		}
	}
	p := u.Path
	if strings.Contains(p, `\`) || !strings.HasPrefix(p, githubTagPathPrefix) ||
		slices.Contains(strings.Split(p, "/"), "..") || !strings.HasPrefix(path.Clean(p), githubTagPathPrefix) {
		return "", "", false
	}
	tag := strings.TrimPrefix(p, githubTagPathPrefix)
	if tag == "" || strings.Contains(tag, "/") || hasControlChars(tag) {
		return "", "", false
	}
	if _, ok := parseSemver(tag); !ok {
		return "", "", false
	}
	return tag, "https://github.com" + githubTagPathPrefix + tag, true
}
