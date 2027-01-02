package updater

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const defaultProactiveRateLimitBackoff = 15 * time.Minute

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

func rateLimitUntil(rlErr *RateLimitError, now time.Time) time.Time {
	if rlErr == nil {
		return time.Time{}
	}
	if !rlErr.ResetAt.IsZero() {
		return rlErr.ResetAt.UTC()
	}
	if rlErr.RetryAfter > 0 {
		return now.UTC().Add(rlErr.RetryAfter)
	}
	return now.UTC().Add(defaultProactiveRateLimitBackoff)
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
