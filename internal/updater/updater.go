// Package updater provides cryptographically verified GitHub self-updates.
package updater

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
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
	apiTimeout, downloadTimeout       = 10 * time.Second, 2 * time.Minute
	maxReleaseBodyBytes, maxRedirects = 128 << 10, 5
	githubRepoPathPrefix              = "/Faboris1/Spotify-ipfinder/"
	githubTagPathPrefix               = "/Faboris1/Spotify-ipfinder/releases/tag/"
	githubDownloadPrefix              = "/Faboris1/Spotify-ipfinder/releases/download/"
	userAgent, githubAcceptHeader     = "Spotify-ipfinder", "application/vnd.github+json"
	progressMinStepBytes, copyBufSize = 64 << 10, 32 << 10
	sha256HexLen                      = 64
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

type semver struct {
	major, minor, patch int
	pre                 string
}

func validateAPIURL(apiURL string) error {
	if hasControlChars(apiURL) {
		return fmt.Errorf("invalid or untrusted release API URL: %q", apiURL)
	}
	u, err := url.Parse(strings.TrimSpace(apiURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Host, "api.github.com") || u.User != nil || u.Opaque != "" {
		return fmt.Errorf("invalid or untrusted release API URL: %q", apiURL)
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
	if hasControlChars(rel.TagName) || tag == "" {
		return ReleaseAsset{}, false, errors.New("release response missing or invalid tag_name")
	}
	if _, ok := parseSemver(tag); !ok {
		return ReleaseAsset{}, false, fmt.Errorf("invalid release tag_name: %q", tag)
	}
	if err := validateRepoURL(rel.HTMLURL, githubRepoPathPrefix, "release html_url"); err != nil {
		return ReleaseAsset{}, false, err
	}
	htmlURL := strings.TrimSpace(rel.HTMLURL)
	if CompareSemver(currentVersion, tag) >= 0 {
		return ReleaseAsset{Tag: tag, ReleaseURL: htmlURL}, false, nil
	}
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

func resolveSHA256(apiDigest, body string) (string, error) {
	var apiHash string
	if s := strings.TrimSpace(apiDigest); s != "" {
		if len(s) <= 7 || !strings.EqualFold(s[:7], "sha256:") {
			return "", fmt.Errorf("unsupported asset digest format: %q", s)
		}
		var err error
		if apiHash, err = normalizeSHA256Hex(s[7:]); err != nil {
			return "", fmt.Errorf("invalid asset sha256 digest: %w", err)
		}
	}
	bodyHash, err := extractBodySHA256(body, ExpectedAssetName)
	if err != nil {
		return "", err
	}
	if apiHash != "" && bodyHash != "" && subtle.ConstantTimeCompare([]byte(apiHash), []byte(bodyHash)) != 1 {
		return "", errors.New("SHA-256 digest mismatch between API and release notes")
	}
	if out := cmp.Or(apiHash, bodyHash); out != "" {
		return out, nil
	}
	return "", fmt.Errorf("release missing SHA-256 digest: %w", ErrReleaseAssetPending)
}

func extractBodySHA256(body, assetName string) (string, error) {
	lines, assetLower := strings.Split(body, "\n"), strings.ToLower(assetName)
	var primary, fallback []string
	addUnique := func(dst *[]string, tokens []string) {
		for _, tok := range tokens {
			if !slices.Contains(*dst, tok) {
				*dst = append(*dst, tok)
			}
		}
	}
	for i, line := range lines {
		lower := strings.ToLower(line)
		if strings.Contains(lower, assetLower) {
			tokens := findHex64Tokens(lower)
			if len(tokens) == 0 {
				tokens = nextNonEmptyLineHex64(lines, i+1)
			}
			addUnique(&primary, tokens)
			continue
		}
		if !strings.Contains(lower, "sha-256") && !strings.Contains(lower, "sha256") {
			continue
		}
		tokens := findHex64Tokens(lower)
		if len(tokens) == 0 {
			tokens = nextNonEmptyLineHex64(lines, i+1)
		}
		addUnique(&fallback, tokens)
	}
	if len(primary) > 1 {
		return "", errors.New("conflicting SHA-256 digests for asset in release notes")
	}
	if len(primary) == 1 {
		return primary[0], nil
	}
	if len(fallback) > 1 {
		return "", errors.New("conflicting SHA-256 digests in release notes")
	}
	if len(fallback) == 1 {
		return fallback[0], nil
	}
	return "", nil
}

func nextNonEmptyLineHex64(lines []string, start int) []string {
	for j := start; j < len(lines); j++ {
		if t := strings.TrimSpace(lines[j]); t != "" {
			return findHex64Tokens(strings.ToLower(t))
		}
	}
	return nil
}

func findHex64Tokens(s string) []string {
	var out []string
	isHex := func(c byte) bool { return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') }
	for i := 0; i < len(s); {
		if !isHex(s[i]) {
			i++
			continue
		}
		j := i
		for j < len(s) && isHex(s[j]) {
			j++
		}
		if j-i == sha256HexLen {
			out = append(out, s[i:j])
		}
		i = j
	}
	return out
}

// DownloadAndVerify streams asset.DownloadURL into a temporary file inside destDir,
// enforces MaxDownloadBytes, verifies the exact SHA-256 digest, and returns the temp path.
func DownloadAndVerify(ctx context.Context, client *http.Client, asset ReleaseAsset, destDir string, onProgress func(downloaded, total int64)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	expected, err := normalizeSHA256Hex(asset.SHA256)
	if err != nil {
		return "", fmt.Errorf("invalid expected SHA-256: %w", err)
	}
	if asset.Size < 0 || asset.Size > MaxDownloadBytes {
		return "", fmt.Errorf("invalid asset size: %d", asset.Size)
	}
	if err := checkNoSymAncest(destDir); err != nil {
		return "", fmt.Errorf("destination directory unsafe: %w", err)
	}
	info, err := os.Lstat(destDir)
	if err != nil {
		return "", fmt.Errorf("stat destination directory: %w", err)
	}
	if rp, rpErr := isReparsePoint(destDir); rpErr != nil || rp || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errors.New("destination must be a real non-symlink directory")
	}
	if client == nil {
		if err := validateRepoURL(asset.DownloadURL, githubDownloadPrefix, "release download URL"); err != nil {
			return "", err
		}
		var tr *http.Transport
		client, tr = newSafeClient(downloadTimeout, checkDownloadRedirect)
		defer tr.CloseIdleConnections()
	} else if client.CheckRedirect == nil {
		cloned := *client
		cloned.CheckRedirect = checkDownloadRedirect
		client = &cloned
	}
	return downloadToVerifiedTemp(ctx, client, asset, expected, destDir, onProgress)
}

func downloadToVerifiedTemp(ctx context.Context, client *http.Client, asset ReleaseAsset, expected, destDir string, onProgress func(downloaded, total int64)) (string, error) {
	if client.Timeout == 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, downloadTimeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.DownloadURL, nil)
	if err != nil {
		return "", fmt.Errorf("build download request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download update: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		drainBody(resp.Body)
		return "", fmt.Errorf("unexpected download status: %d", resp.StatusCode)
	}
	if resp.ContentLength > MaxDownloadBytes {
		return "", fmt.Errorf("download exceeds %d bytes", MaxDownloadBytes)
	}
	total := resp.ContentLength
	if total <= 0 {
		total = asset.Size
	}
	return streamAndVerifyTemp(ctx, resp.Body, destDir, expected, total, onProgress)
}

func streamAndVerifyTemp(ctx context.Context, body io.Reader, destDir, expected string, total int64, onProgress func(downloaded, total int64)) (string, error) {
	tmp, err := os.CreateTemp(destDir, ".spotify-ipfinder-update-*.exe.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp update file: %w", err)
	}
	tmpPath, keep := tmp.Name(), false
	defer func() {
		if !keep {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	gotHash, err := copyWithHashAndProgress(ctx, tmp, body, total, onProgress)
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare([]byte(gotHash), []byte(expected)) != 1 {
		return "", fmt.Errorf("SHA-256 verification failed: got %s, want %s", gotHash, expected)
	}
	if err := tmp.Sync(); err != nil {
		return "", fmt.Errorf("sync temp update file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close temp update file: %w", err)
	}
	keep = true
	return tmpPath, nil
}

func copyWithHashAndProgress(ctx context.Context, dst io.Writer, src io.Reader, total int64, onProgress func(downloaded, total int64)) (string, error) {
	limited := io.LimitReader(src, MaxDownloadBytes+1)
	hasher, buf := sha256.New(), make([]byte, copyBufSize)
	var downloaded, lastReported int64
	lastPct := -1
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, readErr := limited.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > MaxDownloadBytes {
				return "", fmt.Errorf("download exceeds %d bytes", MaxDownloadBytes)
			}
			chunk := buf[:n]
			if _, err := dst.Write(chunk); err != nil {
				return "", fmt.Errorf("write temp update file: %w", err)
			}
			_, _ = hasher.Write(chunk)
			if onProgress != nil {
				pct := -1
				if total > 0 {
					pct = int(downloaded * 100 / total)
				}
				if downloaded-lastReported >= progressMinStepBytes || (total > 0 && pct > lastPct) {
					onProgress(downloaded, total)
					lastReported, lastPct = downloaded, pct
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return "", fmt.Errorf("read update stream: %w", readErr)
		}
	}
	if onProgress != nil && downloaded != lastReported {
		onProgress(downloaded, total)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func normalizeSHA256Hex(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) != sha256HexLen {
		return "", fmt.Errorf("expected %d hex chars, got %d", sha256HexLen, len(s))
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", errors.New("contains non-hex character")
	}
	return s, nil
}

func validateRepoURL(rawURL, prefix, label string) error {
	if hasControlChars(rawURL) {
		return fmt.Errorf("untrusted %s: contains control characters", label)
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Host, "github.com") || u.User != nil || u.Opaque != "" {
		return fmt.Errorf("untrusted %s: %q", label, rawURL)
	}
	if p := u.Path; strings.Contains(p, `\`) || !strings.HasPrefix(p, prefix) || slices.Contains(strings.Split(p, "/"), "..") || !strings.HasPrefix(path.Clean(p), prefix) {
		return fmt.Errorf("untrusted %s path: %q", label, p)
	}
	return nil
}

// ParseSemver parses a semantic version string (optional leading "v"/"V",
// optional "-prerelease" restricted to [0-9A-Za-z.-]+, and optional "+build").
func ParseSemver(v string) (major, minor, patch int, prerelease string, ok bool) {
	sv, parsed := parseSemver(v)
	if !parsed {
		return 0, 0, 0, "", false
	}
	return sv.major, sv.minor, sv.patch, sv.pre, true
}

func parseSemver(raw string) (semver, bool) {
	s := strings.TrimSpace(raw)
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		s = s[1:]
	}
	s, _, _ = strings.Cut(s, "+")
	core, pre, hasPre := strings.Cut(s, "-")
	if hasPre && (pre == "" || strings.ContainsFunc(pre, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-')
	})) {
		return semver{}, false
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	maj, ok1 := parseNonNegInt(parts[0])
	minV, ok2 := parseNonNegInt(parts[1])
	pat, ok3 := parseNonNegInt(parts[2])
	if !ok1 || !ok2 || !ok3 {
		return semver{}, false
	}
	return semver{major: maj, minor: minV, patch: pat, pre: pre}, true
}

func parseNonNegInt(s string) (int, bool) {
	if s == "" || strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' }) {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// CompareSemver compares two semantic version strings (optional leading "v",
// optional "-prerelease" and "+build" suffixes). It returns -1 if current < latest,
// 1 if current > latest, and 0 if equal or if either string is unparseable.
func CompareSemver(current, latest string) int {
	cur, okCur := parseSemver(current)
	lat, okLat := parseSemver(latest)
	if !okCur || !okLat {
		return 0
	}
	if c := cmp.Or(cmp.Compare(cur.major, lat.major), cmp.Compare(cur.minor, lat.minor), cmp.Compare(cur.patch, lat.patch)); c != 0 {
		return c
	}
	if cur.pre == lat.pre {
		return 0
	}
	if cur.pre == "" {
		return 1
	}
	if lat.pre == "" {
		return -1
	}
	ap, bp := strings.Split(cur.pre, "."), strings.Split(lat.pre, ".")
	for i := range min(len(ap), len(bp)) {
		an, aNum := parseNonNegInt(ap[i])
		bn, bNum := parseNonNegInt(bp[i])
		if aNum && bNum {
			if c := cmp.Compare(an, bn); c != 0 {
				return c
			}
		} else if aNum != bNum {
			if aNum {
				return -1
			}
			return 1
		} else if c := cmp.Compare(ap[i], bp[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(ap), len(bp))
}

func hasControlChars(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) })
}
