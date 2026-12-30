// Package doctor provides read-only diagnostics, IPv6 leak checks, and release update checks.
package doctor

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

// LatestReleaseAPIURL is the GitHub REST endpoint for the latest release metadata.
const LatestReleaseAPIURL = "https://api.github.com/repos/Faboris1/Spotify-ipfinder/releases/latest"

const (
	updateCheckTimeout  = 3 * time.Second
	maxReleaseBodyBytes = 64 << 10
	maxUpdateRedirects  = 5
	githubRepoPathPfx   = "/Faboris1/Spotify-ipfinder/"
	updateUserAgent     = "Spotify-ipfinder"
	githubAcceptHeader  = "application/vnd.github+json"
)

type lookupNetIPFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)
type dialNetworkFunc func(ctx context.Context, network, addr string) (net.Conn, error)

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
	if strings.HasPrefix(s, "v") || strings.HasPrefix(s, "V") {
		s = s[1:]
	}
	if s == "" {
		return semver{}, false
	}
	if core, _, hasBuild := strings.Cut(s, "+"); hasBuild {
		s = core
	}
	core, pre, hasPre := strings.Cut(s, "-")
	if hasPre && !isValidPrerelease(pre) {
		return semver{}, false
	}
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

func isValidPrerelease(pre string) bool {
	if pre == "" {
		return false
	}
	for i := range len(pre) {
		c := pre[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '.' && c != '-' {
			return false
		}
	}
	return true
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

func isPublicIP(addr netip.Addr) bool {
	if addr.Is4In6() {
		return false
	}
	if addr.Is4() {
		return iputil.IsPublicIPv4(addr)
	}
	return addr.Is6() &&
		addr.IsGlobalUnicast() &&
		!addr.IsPrivate() &&
		!addr.IsLoopback() &&
		!addr.IsLinkLocalUnicast() &&
		!addr.IsLinkLocalMulticast() &&
		!addr.IsUnspecified()
}

func newSafeDialContext(lookup lookupNetIPFunc, dial dialNetworkFunc) dialNetworkFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
		}
		targets, err := resolvePublicIPs(ctx, lookup, host)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range targets {
			conn, dialErr := dial(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

func resolvePublicIPs(ctx context.Context, lookup lookupNetIPFunc, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if !isPublicIP(ip) {
			return nil, fmt.Errorf("refusing connection to non-public IP %s", ip)
		}
		return []netip.Addr{ip}, nil
	}
	addrs, err := lookup(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no IP addresses resolved for %s", host)
	}
	for _, ip := range addrs {
		if !isPublicIP(ip) {
			return nil, fmt.Errorf("refusing connection to non-public IP %s for %s", ip, host)
		}
	}
	return addrs, nil
}

func validateUpdateURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid release API URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("refusing non-https release API scheme %q", u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return errors.New("refusing release API URL with empty host")
	}
	if u.User != nil {
		return errors.New("refusing release API URL with userinfo")
	}
	return nil
}

func checkSafeRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxUpdateRedirects {
		return fmt.Errorf("stopped after %d redirects", maxUpdateRedirects)
	}
	if !strings.EqualFold(req.URL.Scheme, "https") {
		return fmt.Errorf("refusing redirect to non-https scheme %s", req.URL.Scheme)
	}
	if req.URL.Hostname() == "" {
		return errors.New("refusing redirect with empty host")
	}
	if req.URL.User != nil {
		return errors.New("refusing redirect with userinfo")
	}
	if addr, err := netip.ParseAddr(req.URL.Hostname()); err == nil && !isPublicIP(addr) {
		return fmt.Errorf("refusing redirect to non-public IP %s", addr)
	}
	return nil
}

func newDefaultUpdateClient() (*http.Client, *http.Transport) {
	dialer := &net.Dialer{
		Timeout:   updateCheckTimeout,
		KeepAlive: -1,
	}
	transport := &http.Transport{
		Proxy:       http.ProxyFromEnvironment,
		DialContext: newSafeDialContext(net.DefaultResolver.LookupNetIP, dialer.DialContext),
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
		TLSHandshakeTimeout:   updateCheckTimeout,
		ResponseHeaderTimeout: updateCheckTimeout,
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       updateCheckTimeout,
		CheckRedirect: checkSafeRedirect,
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
		if err := validateUpdateURL(apiURL); err != nil {
			return ReleaseInfo{}, false, err
		}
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
	info.TagName = strings.TrimSpace(sanitizeText(info.TagName))
	rawHTML := strings.TrimSpace(info.HTMLURL)
	if info.TagName == "" {
		return ReleaseInfo{}, errors.New("release response missing tag_name")
	}
	if _, ok := parseSemver(info.TagName); !ok {
		return ReleaseInfo{}, fmt.Errorf("invalid release tag_name: %q", info.TagName)
	}
	if hasControlChars(rawHTML) {
		return ReleaseInfo{}, fmt.Errorf("untrusted release html_url: contains control characters")
	}
	if err := validateReleaseHTMLURL(rawHTML); err != nil {
		return ReleaseInfo{}, err
	}
	info.HTMLURL = sanitizeText(rawHTML)
	return info, nil
}

func isSafeRepoPath(p string) bool {
	if strings.Contains(p, `\`) || !strings.HasPrefix(p, githubRepoPathPfx) {
		return false
	}
	if slices.Contains(strings.Split(p, "/"), "..") {
		return false
	}
	return strings.HasPrefix(path.Clean(p), githubRepoPathPfx)
}

func validateReleaseHTMLURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Host, "github.com") || u.User != nil || u.Opaque != "" || !isSafeRepoPath(u.Path) {
		return fmt.Errorf("untrusted release html_url: %q", sanitizeText(rawURL))
	}
	return nil
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
		i += size
	}
	return false
}

func sanitizeText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			i = skipCSI(s, i+2)
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == 0x9b {
			i = skipCSI(s, i+size)
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			i += size
			continue
		}
		b.WriteRune(r)
		i += size
	}
	return b.String()
}

func skipCSI(s string, i int) int {
	for i < len(s) && s[i] >= 0x30 && s[i] <= 0x3f {
		i++
	}
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
		i++
	}
	if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
		i++
	}
	return i
}
