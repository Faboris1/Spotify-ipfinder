package updater

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrReleaseAssetPending indicates a newer stable GitHub release exists, but
// its Windows executable asset or SHA-256 checksum is not ready yet.
var ErrReleaseAssetPending = errors.New("release asset not yet uploaded or missing SHA-256")

// RateLimitError reports a GitHub API rate-limit response (HTTP 403/429).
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

func parseRateLimitError(resp *http.Response, now time.Time) *RateLimitError {
	if resp == nil {
		return nil
	}
	retryRaw := strings.TrimSpace(resp.Header.Get("Retry-After"))
	remRaw := strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining"))
	resetRaw := strings.TrimSpace(resp.Header.Get("X-RateLimit-Reset"))

	isRateLimit := resp.StatusCode == http.StatusTooManyRequests ||
		(resp.StatusCode == http.StatusForbidden && (remRaw == "0" || retryRaw != ""))
	if !isRateLimit {
		return nil
	}

	rl := &RateLimitError{StatusCode: resp.StatusCode}
	if retryRaw != "" {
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
	if rl.ResetAt.IsZero() && resetRaw != "" {
		if unixSec, err := strconv.ParseInt(resetRaw, 10, 64); err == nil && unixSec > 0 {
			rl.ResetAt = time.Unix(unixSec, 0).UTC()
			if d := rl.ResetAt.Sub(now); d > 0 {
				rl.RetryAfter = d
			}
		}
	}
	return rl
}

// ReleaseChecker performs thread-safe conditional GitHub release checks using
// verbatim ETag / If-None-Match headers so 304 Not Modified consumes 0 quota.
type ReleaseChecker struct {
	mu        sync.Mutex
	client    *http.Client
	apiURL    string
	etag      string
	hasCached bool
	cachedRel releaseResponse
}

// NewReleaseChecker returns a ReleaseChecker targeting LatestReleaseAPIURL with
// the hardened SSRF-safe HTTP client.
func NewReleaseChecker() *ReleaseChecker {
	return &ReleaseChecker{apiURL: LatestReleaseAPIURL}
}

// NewReleaseCheckerWithClient returns a ReleaseChecker with a custom HTTP
// client and API URL (primarily for tests). Empty apiURL defaults to LatestReleaseAPIURL.
func NewReleaseCheckerWithClient(client *http.Client, apiURL string) *ReleaseChecker {
	if strings.TrimSpace(apiURL) == "" {
		apiURL = LatestReleaseAPIURL
	}
	return &ReleaseChecker{client: client, apiURL: apiURL}
}

// CheckLatest checks for a newer release using conditional ETag requests.
// On 304 Not Modified it re-evaluates the cached release without consuming GitHub quota.
func (c *ReleaseChecker) CheckLatest(ctx context.Context, currentVersion string) (ReleaseAsset, bool, error) {
	if err := ctx.Err(); err != nil {
		return ReleaseAsset{}, false, err
	}
	client, apiURL, condETag := c.snapshotRequestParams()
	if client == nil {
		if err := validateAPIURL(apiURL); err != nil {
			return ReleaseAsset{}, false, err
		}
		var tr *http.Transport
		client, tr = newSafeClient(apiTimeout, checkSafeAPIRedirect)
		defer tr.CloseIdleConnections()
	}

	rel, respETag, notModified, err := fetchReleaseConditional(ctx, client, apiURL, condETag)
	if err != nil {
		return ReleaseAsset{}, false, err
	}
	if notModified {
		return c.handleNotModified(currentVersion)
	}
	asset, avail, buildErr := buildReleaseAsset(rel, currentVersion)
	c.updateCache(rel, respETag, buildErr)
	return asset, avail, buildErr
}

func (c *ReleaseChecker) snapshotRequestParams() (*http.Client, string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	apiURL := strings.TrimSpace(c.apiURL)
	if apiURL == "" {
		apiURL = LatestReleaseAPIURL
	}
	condETag := ""
	if c.hasCached {
		condETag = c.etag
	}
	return c.client, apiURL, condETag
}

func (c *ReleaseChecker) handleNotModified(currentVersion string) (ReleaseAsset, bool, error) {
	c.mu.Lock()
	hasCached := c.hasCached
	cached := c.cachedRel
	if !hasCached {
		c.etag = ""
	}
	c.mu.Unlock()
	if !hasCached {
		return ReleaseAsset{}, false, errors.New("unexpected 304 Not Modified without cached release")
	}
	return buildReleaseAsset(cached, currentVersion)
}

func (c *ReleaseChecker) updateCache(rel releaseResponse, respETag string, buildErr error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if errors.Is(buildErr, ErrReleaseAssetPending) || (buildErr == nil && respETag == "") {
		c.etag = ""
		c.hasCached = false
		c.cachedRel = releaseResponse{}
		return
	}
	if buildErr == nil {
		c.etag = respETag
		c.cachedRel = rel
		c.hasCached = true
	}
}
