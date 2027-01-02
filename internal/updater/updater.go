// Package updater provides cryptographically verified GitHub self-updates.
package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	// LatestReleaseAPIURL is the GitHub REST endpoint for the latest release metadata.
	LatestReleaseAPIURL = "https://api.github.com/repos/Faboris1/Spotify-ipfinder/releases/latest"
	// LatestReleaseRedirectURL is the GitHub web redirect URL for the latest release tag.
	LatestReleaseRedirectURL = "https://github.com/Faboris1/Spotify-ipfinder/releases/latest"
	// ExpectedAssetName is the required release asset filename.
	ExpectedAssetName = "Spotify-ipfinder.exe"
	// MaxDownloadBytes is the hard safety cap for downloaded update binaries (50 MiB).
	MaxDownloadBytes = 50 << 20
)

const (
	apiTimeout                        = 10 * time.Second
	maxReleaseBodyBytes, maxRedirects = 128 << 10, 5
	githubAPIPathPrefix               = "/repos/Faboris1/Spotify-ipfinder/"
	githubRepoPathPrefix              = "/Faboris1/Spotify-ipfinder/"
	githubTagPathPrefix               = "/Faboris1/Spotify-ipfinder/releases/tag/"
	githubDownloadPrefix              = "/Faboris1/Spotify-ipfinder/releases/download/"
	userAgent, githubAcceptHeader     = "Spotify-ipfinder", "application/vnd.github+json"
)

// ReleaseAsset describes a verified GitHub release binary available for update.
type ReleaseAsset struct {
	Tag, DownloadURL, SHA256, ReleaseURL string
	Size                                 int64
}

type releaseResponse struct {
	TagName    string         `json:"tag_name"`
	HTMLURL    string         `json:"html_url"`
	Body       string         `json:"body"`
	Draft      bool           `json:"draft"`
	Prerelease bool           `json:"prerelease"`
	Assets     []releaseAsset `json:"assets"`
}

type releaseAsset struct {
	Name               string `json:"name"`
	State              string `json:"state"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
	Digest             string `json:"digest"`
}

func validateAPIURL(apiURL string) error {
	if winutil.HasControlChars(apiURL) {
		return fmt.Errorf("invalid or untrusted release API URL: %q", apiURL)
	}
	u, err := url.Parse(strings.TrimSpace(apiURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Host, "api.github.com") || u.User != nil || u.Opaque != "" {
		return fmt.Errorf("invalid or untrusted release API URL: %q", apiURL)
	}
	if !hasSafePathPrefix(u.Path, githubAPIPathPrefix) {
		return fmt.Errorf("invalid or untrusted release API URL path: %q", u.Path)
	}
	return nil
}

// FetchLatestAsset queries apiURL (defaulting to LatestReleaseAPIURL) and returns
// the verified Windows release asset if its semver tag is newer than currentVersion.
func FetchLatestAsset(ctx context.Context, client *http.Client, apiURL, currentVersion string) (ReleaseAsset, bool, error) {
	if err := ctx.Err(); err != nil {
		return ReleaseAsset{}, false, err
	}
	if strings.TrimSpace(apiURL) == "" {
		apiURL = LatestReleaseAPIURL
	}
	if client == nil {
		if err := validateAPIURL(apiURL); err != nil {
			return ReleaseAsset{}, false, err
		}
		var tr *http.Transport
		client, tr = newSafeClient(apiTimeout, checkSafeAPIRedirect)
		defer tr.CloseIdleConnections()
	}
	res, err := fetchReleaseConditional(ctx, client, apiURL, "", "", time.Now())
	if err != nil {
		return ReleaseAsset{}, false, err
	}
	return buildReleaseAsset(res.rel, currentVersion)
}

type conditionalFetchResult struct {
	rel          releaseResponse
	etag         string
	lastModified string
	notModified  bool
	exhaustedAt  time.Time
}

func fetchReleaseConditional(ctx context.Context, client *http.Client, apiURL, ifNoneMatch, ifModifiedSince string, now time.Time) (conditionalFetchResult, error) {
	if client.Timeout == 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, apiTimeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return conditionalFetchResult{}, fmt.Errorf("build release request: %w", err)
	}
	req.Header.Set("Accept", githubAcceptHeader)
	req.Header.Set("User-Agent", userAgent)
	if ifNoneMatch != "" {
		req.Header.Set("If-None-Match", ifNoneMatch)
	}
	if ifModifiedSince != "" {
		req.Header.Set("If-Modified-Since", ifModifiedSince)
	}
	resp, err := client.Do(req)
	if err != nil {
		return conditionalFetchResult{}, fmt.Errorf("fetch latest release: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	return handleReleaseHTTPResponse(resp, now)
}

func handleReleaseHTTPResponse(resp *http.Response, now time.Time) (conditionalFetchResult, error) {
	etag := strings.TrimSpace(resp.Header.Get("ETag"))
	lastMod := strings.TrimSpace(resp.Header.Get("Last-Modified"))
	exhaustedAt := parseExhaustedResetAt(resp, now)
	if resp.StatusCode == http.StatusNotModified {
		drainBody(resp.Body)
		return conditionalFetchResult{etag: etag, lastModified: lastMod, notModified: true, exhaustedAt: exhaustedAt}, nil
	}
	if resp.StatusCode != http.StatusOK {
		var body []byte
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
			body, _ = io.ReadAll(io.LimitReader(resp.Body, maxDrainBytes))
		} else {
			drainBody(resp.Body)
		}
		if rlErr := parseRateLimitError(resp, body, now); rlErr != nil {
			return conditionalFetchResult{}, rlErr
		}
		return conditionalFetchResult{}, fmt.Errorf("unexpected release API status: %d", resp.StatusCode)
	}
	rel, err := decodeReleaseBody(resp.Body)
	if err != nil {
		return conditionalFetchResult{}, err
	}
	return conditionalFetchResult{rel: rel, etag: etag, lastModified: lastMod, exhaustedAt: exhaustedAt}, nil
}

func decodeReleaseBody(r io.Reader) (releaseResponse, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxReleaseBodyBytes+1))
	if err != nil {
		return releaseResponse{}, fmt.Errorf("read release response: %w", err)
	}
	if len(body) > maxReleaseBodyBytes {
		return releaseResponse{}, fmt.Errorf("release response exceeds %d bytes", maxReleaseBodyBytes)
	}
	var rel releaseResponse
	if err := json.Unmarshal(body, &rel); err != nil {
		return releaseResponse{}, fmt.Errorf("decode release JSON: %w", err)
	}
	return rel, nil
}

func buildReleaseAsset(rel releaseResponse, currentVersion string) (ReleaseAsset, bool, error) {
	if rel.Draft || rel.Prerelease {
		return ReleaseAsset{}, false, nil
	}
	tag := strings.TrimSpace(rel.TagName)
	if winutil.HasControlChars(rel.TagName) || tag == "" {
		return ReleaseAsset{}, false, errors.New("release response missing or invalid tag_name")
	}
	sv, ok := parseSemver(tag)
	if !ok {
		return ReleaseAsset{}, false, fmt.Errorf("invalid release tag_name: %q", tag)
	}
	if sv.pre != "" {
		return ReleaseAsset{}, false, nil
	}
	if err := validateRepoURL(rel.HTMLURL, githubRepoPathPrefix, "release html_url"); err != nil {
		return ReleaseAsset{}, false, err
	}
	htmlURL := strings.TrimSpace(rel.HTMLURL)
	if CompareSemver(currentVersion, tag) >= 0 {
		return ReleaseAsset{Tag: tag, ReleaseURL: htmlURL}, false, nil
	}
	return buildVerifiedAssetFromRelease(tag, htmlURL, rel)
}

func buildVerifiedAssetFromRelease(tag, htmlURL string, rel releaseResponse) (ReleaseAsset, bool, error) {
	idx := slices.IndexFunc(rel.Assets, func(a releaseAsset) bool { return a.Name == ExpectedAssetName })
	if idx < 0 {
		return ReleaseAsset{}, false, fmt.Errorf("release %s missing asset %s: %w", tag, ExpectedAssetName, ErrReleaseAssetPending)
	}
	asset := rel.Assets[idx]
	if state := strings.TrimSpace(asset.State); state != "" && !strings.EqualFold(state, "uploaded") {
		return ReleaseAsset{}, false, fmt.Errorf("release %s asset %s state %q: %w", tag, ExpectedAssetName, state, ErrReleaseAssetPending)
	}
	if asset.Size < 0 || asset.Size > MaxDownloadBytes {
		return ReleaseAsset{}, false, fmt.Errorf("invalid release asset size: %d", asset.Size)
	}
	if err := validateRepoURL(asset.BrowserDownloadURL, githubDownloadPrefix, "release download URL"); err != nil {
		return ReleaseAsset{}, false, err
	}
	digest, err := resolveSHA256(asset.Digest, rel.Body)
	if err != nil {
		return ReleaseAsset{}, false, err
	}
	return ReleaseAsset{Tag: tag, DownloadURL: strings.TrimSpace(asset.BrowserDownloadURL), SHA256: digest, Size: asset.Size, ReleaseURL: htmlURL}, true, nil
}

func validateRepoURL(rawURL, prefix, label string) error {
	if winutil.HasControlChars(rawURL) {
		return fmt.Errorf("untrusted %s: contains control characters", label)
	}
	if strings.Contains(rawURL, `"`) {
		return fmt.Errorf("untrusted %s: contains quote", label)
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Host, "github.com") || u.User != nil || u.Opaque != "" {
		return fmt.Errorf("untrusted %s: %q", label, rawURL)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("untrusted %s: query or fragment not allowed", label)
	}
	if !hasSafePathPrefix(u.Path, prefix) {
		return fmt.Errorf("untrusted %s path: %q", label, u.Path)
	}
	return nil
}

func hasSafePathPrefix(p, prefix string) bool {
	return !strings.Contains(p, `\`) &&
		strings.HasPrefix(p, prefix) &&
		!slices.Contains(strings.Split(p, "/"), "..") &&
		strings.HasPrefix(path.Clean(p), prefix)
}
