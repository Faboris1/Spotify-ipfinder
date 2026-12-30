// Package doctor provides read-only diagnostics, IPv6 leak checks, and release update checks.
package doctor

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// LatestReleaseAPIURL is the GitHub REST endpoint for the latest release metadata.
const LatestReleaseAPIURL = "https://api.github.com/repos/Faboris1/Spotify-ipfinder/releases/latest"

const (
	updateCheckTimeout  = 3 * time.Second
	maxReleaseBodyBytes = 64 << 10
	githubHTMLPrefix    = "https://github.com/"
	updateUserAgent     = "Spotify-ipfinder"
	githubAcceptHeader  = "application/vnd.github+json"
)

// ReleaseInfo holds the subset of GitHub release metadata used for update checks.
type ReleaseInfo struct {
	TagName string `json:"tag_name"`
	HTMLURL string `json:"html_url"`
}

type semver struct {
	major int
	minor int
	patch int
	pre   string
}

func parseSemver(raw string) (semver, bool) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "v") || strings.HasPrefix(s, "V") {
		s = s[1:]
	}
	if s == "" {
		return semver{}, false
	}
	if core, _, hasBuild := strings.Cut(s, "+"); hasBuild {
		s = core
	}
	core, pre, _ := strings.Cut(s, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	major, ok1 := parseNonNegInt(parts[0])
	minor, ok2 := parseNonNegInt(parts[1])
	patch, ok3 := parseNonNegInt(parts[2])
	if !ok1 || !ok2 || !ok3 {
		return semver{}, false
	}
	return semver{major: major, minor: minor, patch: patch, pre: pre}, true
}

func parseNonNegInt(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}

func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}
	ap := strings.Split(a, ".")
	bp := strings.Split(b, ".")
	for i := range min(len(ap), len(bp)) {
		if c := comparePreIdent(ap[i], bp[i]); c != 0 {
			return c
		}
	}
	if len(ap) < len(bp) {
		return -1
	}
	if len(ap) > len(bp) {
		return 1
	}
	return 0
}

func comparePreIdent(a, b string) int {
	an, aNum := parseNonNegInt(a)
	bn, bNum := parseNonNegInt(b)
	switch {
	case aNum && bNum:
		return compareInts(an, bn)
	case aNum:
		return -1
	case bNum:
		return 1
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func compareInts(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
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
	if c := compareInts(cur.major, lat.major); c != 0 {
		return c
	}
	if c := compareInts(cur.minor, lat.minor); c != 0 {
		return c
	}
	if c := compareInts(cur.patch, lat.patch); c != 0 {
		return c
	}
	return comparePrerelease(cur.pre, lat.pre)
}

func newDefaultUpdateClient() (*http.Client, *http.Transport) {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
		TLSHandshakeTimeout:   updateCheckTimeout,
		ResponseHeaderTimeout: updateCheckTimeout,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   updateCheckTimeout,
	}
	return client, transport
}

// CheckLatestRelease fetches release metadata from apiURL (defaulting to
// LatestReleaseAPIURL when empty) and reports whether a newer semver tag is
// available relative to currentVersion. Binaries are never downloaded.
func CheckLatestRelease(ctx context.Context, client *http.Client, apiURL, currentVersion string) (ReleaseInfo, bool, error) {
	if err := ctx.Err(); err != nil {
		return ReleaseInfo{}, false, err
	}
	if strings.TrimSpace(apiURL) == "" {
		apiURL = LatestReleaseAPIURL
	}
	if client == nil {
		var transport *http.Transport
		client, transport = newDefaultUpdateClient()
		defer transport.CloseIdleConnections()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return ReleaseInfo{}, false, fmt.Errorf("build release request: %w", err)
	}
	req.Header.Set("Accept", githubAcceptHeader)
	req.Header.Set("User-Agent", updateUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return ReleaseInfo{}, false, fmt.Errorf("fetch latest release: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return ReleaseInfo{}, false, fmt.Errorf("unexpected release API status: %d", resp.StatusCode)
	}

	info, err := decodeReleaseInfo(resp.Body)
	if err != nil {
		return ReleaseInfo{}, false, err
	}
	return info, CompareSemver(currentVersion, info.TagName) < 0, nil
}

func decodeReleaseInfo(r io.Reader) (ReleaseInfo, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxReleaseBodyBytes+1))
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("read release response: %w", err)
	}
	if len(body) > maxReleaseBodyBytes {
		return ReleaseInfo{}, fmt.Errorf("release response exceeds %d bytes", maxReleaseBodyBytes)
	}

	var info ReleaseInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return ReleaseInfo{}, fmt.Errorf("decode release JSON: %w", err)
	}
	info.TagName = strings.TrimSpace(info.TagName)
	info.HTMLURL = strings.TrimSpace(info.HTMLURL)
	if info.TagName == "" {
		return ReleaseInfo{}, errors.New("release response missing tag_name")
	}
	if !strings.HasPrefix(info.HTMLURL, githubHTMLPrefix) {
		return ReleaseInfo{}, fmt.Errorf("untrusted release html_url: %q", info.HTMLURL)
	}
	return info, nil
}
