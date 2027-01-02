package updater

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ErrReleaseAssetPending indicates a newer stable GitHub release exists, but
// its Windows executable asset or SHA-256 checksum is not ready yet.
var ErrReleaseAssetPending = errors.New("release asset not yet uploaded or missing SHA-256")

type checkFlight struct {
	done           chan struct{}
	cancel         context.CancelFunc
	waiters        int
	primaryVersion string
	forceStage2    bool
	fromStage1     bool
	stage1Tag      string
	stage1URL      string
	hasRel         bool
	rel            releaseResponse
	err            error
}

type flightResult struct {
	fromStage1 bool
	stage1Tag  string
	stage1URL  string
	hasRel     bool
	rel        releaseResponse
	err        error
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
	flight            *checkFlight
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
// to Stage-2 conditional api.github.com GET when needed). Concurrent callers share
// a single in-flight upstream check while evaluating CompareSemver for their own
// currentVersion and respecting their own context cancellation.
func (c *ReleaseChecker) CheckLatest(ctx context.Context, currentVersion string) (ReleaseAsset, bool, error) {
	if err := ctx.Err(); err != nil {
		return ReleaseAsset{}, false, err
	}
	flight, err := c.awaitFlight(ctx, currentVersion, false)
	if err != nil {
		return ReleaseAsset{}, false, err
	}
	return c.finishFlightForCaller(ctx, flight, currentVersion)
}

func (c *ReleaseChecker) awaitFlight(ctx context.Context, currentVersion string, forceStage2 bool) (*checkFlight, error) {
	flight, flightCtx := c.joinOrStartFlight(currentVersion, forceStage2)
	if flightCtx != nil {
		go c.runFlight(flightCtx, flight)
	}
	select {
	case <-flight.done:
		return flight, nil
	case <-ctx.Done():
		c.releaseWaiter(flight)
		return nil, ctx.Err()
	}
}

func (c *ReleaseChecker) joinOrStartFlight(currentVersion string, forceStage2 bool) (*checkFlight, context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.flight != nil && (!forceStage2 || c.flight.forceStage2) {
		c.flight.waiters++
		return c.flight, nil
	}
	flightCtx, cancel := context.WithCancel(context.Background())
	flight := &checkFlight{
		done:           make(chan struct{}),
		cancel:         cancel,
		waiters:        1,
		primaryVersion: currentVersion,
		forceStage2:    forceStage2,
	}
	c.flight = flight
	return flight, flightCtx
}

func (c *ReleaseChecker) releaseWaiter(flight *checkFlight) {
	c.mu.Lock()
	flight.waiters--
	if flight.waiters == 0 {
		if c.flight == flight {
			c.flight = nil
		}
		flight.cancel()
	}
	c.mu.Unlock()
}

func (c *ReleaseChecker) runFlight(flightCtx context.Context, flight *checkFlight) {
	defer flight.cancel()
	res := c.doCheckLatest(flightCtx, flight.primaryVersion, flight.forceStage2)
	c.mu.Lock()
	if c.flight == flight {
		c.flight = nil
	}
	flight.fromStage1 = res.fromStage1
	flight.stage1Tag = res.stage1Tag
	flight.stage1URL = res.stage1URL
	flight.hasRel = res.hasRel
	flight.rel = res.rel
	flight.err = res.err
	close(flight.done)
	c.mu.Unlock()
}

func (c *ReleaseChecker) finishFlightForCaller(ctx context.Context, flight *checkFlight, currentVersion string) (ReleaseAsset, bool, error) {
	if flight.err != nil {
		return ReleaseAsset{}, false, flight.err
	}
	if flight.hasRel {
		return c.evalReleaseForCaller(flight.rel, currentVersion)
	}
	if flight.fromStage1 {
		if CompareSemver(currentVersion, flight.stage1Tag) >= 0 {
			return ReleaseAsset{Tag: flight.stage1Tag, ReleaseURL: flight.stage1URL}, false, nil
		}
		if asset, hit := c.lookupVerifiedCachedAsset(flight.stage1Tag, currentVersion); hit {
			return asset, true, nil
		}
		next, err := c.awaitFlight(ctx, currentVersion, true)
		if err != nil {
			return ReleaseAsset{}, false, err
		}
		if next.err != nil {
			return ReleaseAsset{}, false, next.err
		}
		return c.evalReleaseForCaller(next.rel, currentVersion)
	}
	return ReleaseAsset{}, false, errors.New("release check completed without result")
}

func (c *ReleaseChecker) evalReleaseForCaller(rel releaseResponse, currentVersion string) (ReleaseAsset, bool, error) {
	asset, avail, err := buildReleaseAsset(rel, currentVersion)
	if errors.Is(err, ErrReleaseAssetPending) {
		c.clearCacheIfMatching(rel.TagName)
		return ReleaseAsset{}, false, err
	}
	if err == nil && avail {
		c.storeVerifiedAssetIfMatching(rel.TagName, asset)
	}
	return asset, avail, err
}

func (c *ReleaseChecker) doCheckLatest(ctx context.Context, currentVersion string, forceStage2 bool) flightResult {
	client, apiURL, redirectURL, err := c.resolveClientAndURLs()
	if err != nil {
		return flightResult{err: err}
	}
	if !forceStage2 && redirectURL != "" {
		tag, canonicalURL, handled, stage1Err := c.tryStage1Redirect(ctx, client, redirectURL, currentVersion)
		if stage1Err != nil {
			return flightResult{err: stage1Err}
		}
		if handled {
			return flightResult{fromStage1: true, stage1Tag: tag, stage1URL: canonicalURL}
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

func (c *ReleaseChecker) checkStage2API(ctx context.Context, client *http.Client, apiURL, currentVersion string) flightResult {
	now := c.clock()
	if rlErr := c.checkProactiveRateLimit(now); rlErr != nil {
		return flightResult{err: rlErr}
	}
	condETag, condLastMod := c.snapshotConditionalHeaders()
	res, err := fetchReleaseConditional(ctx, client, apiURL, condETag, condLastMod, now)
	if err != nil {
		var rlErr *RateLimitError
		if errors.As(err, &rlErr) {
			c.updateRateLimitWindow(rateLimitUntil(rlErr, now))
		}
		return flightResult{err: err}
	}
	c.updateRateLimitWindow(res.exhaustedAt)
	if res.notModified {
		cached, err := c.handleNotModified(res.etag, res.lastModified)
		if err != nil {
			return flightResult{err: err}
		}
		return flightResult{hasRel: true, rel: cached}
	}
	asset, avail, buildErr := buildReleaseAsset(res.rel, currentVersion)
	c.updateCache(res.rel, res.etag, res.lastModified, asset, avail, buildErr)
	return flightResult{hasRel: true, rel: res.rel}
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
	if exhaustedAt.IsZero() {
		return
	}
	c.mu.Lock()
	if exhaustedAt.After(c.apiRateLimitUntil) {
		c.apiRateLimitUntil = exhaustedAt
	}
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

func (c *ReleaseChecker) handleNotModified(respETag, respLastMod string) (releaseResponse, error) {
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
		return releaseResponse{}, errors.New("unexpected 304 Not Modified without cached release")
	}
	return cached, nil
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

func (c *ReleaseChecker) clearCacheIfMatching(tagName string) {
	tag := strings.TrimSpace(tagName)
	c.mu.Lock()
	if c.hasCached && strings.TrimSpace(c.cachedRel.TagName) == tag {
		c.clearCacheLocked()
	}
	c.mu.Unlock()
}

func (c *ReleaseChecker) storeVerifiedAssetIfMatching(tagName string, asset ReleaseAsset) {
	tag := strings.TrimSpace(tagName)
	c.mu.Lock()
	if c.hasCached && strings.TrimSpace(c.cachedRel.TagName) == tag {
		c.cachedAsset = asset
		c.hasVerifiedAsset = true
	}
	c.mu.Unlock()
}

func (c *ReleaseChecker) clearCacheLocked() {
	c.etag = ""
	c.lastModified = ""
	c.hasCached = false
	c.cachedRel = releaseResponse{}
	c.hasVerifiedAsset = false
	c.cachedAsset = ReleaseAsset{}
}
