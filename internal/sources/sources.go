// Package sources downloads online hosts lists and extracts public Spotify IPv4 candidates.
package sources

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

const (
	defaultRequestTimeout = 10 * time.Second
	defaultConcurrency    = 4
	maxResponseBodyBytes  = 5 << 20 // 5 MB
	maxErrorDrainBytes    = 4 << 10 // 4 KB
	maxRedirects          = 10
	utf8BOM               = "\xef\xbb\xbf"
)

var defaultURLList = []string{
	"https://raw.githubusercontent.com/ImMALWARE/dns.malw.link/master/hosts",
	"https://raw.githubusercontent.com/Internet-Helper/GeoHideDNS/main/hosts/hosts",
	"https://raw.githubusercontent.com/Internet-Helper/GeoHideDNS/main/hosts/eu/hosts",
	"https://raw.githubusercontent.com/Internet-Helper/GeoHideDNS/main/hosts/us/hosts",
	"https://raw.githubusercontent.com/StressOzz/Zapret-Manager/main/files/GeoHide_hosts_EU",
	"https://raw.githubusercontent.com/StressOzz/Zapret-Manager/main/files/GeoHide_hosts_RU",
	"https://raw.githubusercontent.com/StressOzz/Zapret-Manager/main/files/GeoHide_hosts_US",
}

// DefaultURLs returns a copy of the default upstream hosts list URLs.
func DefaultURLs() []string {
	return slices.Clone(defaultURLList)
}

// newDefaultClient returns an HTTP client honoring HTTP_PROXY/HTTPS_PROXY/NO_PROXY
// from the environment, enforcing TLS 1.2+, and blocking https->http downgrades
// and redirects to non-public IP literal hosts.
func newDefaultClient() *http.Client {
	return &http.Client{
		Timeout: defaultRequestTimeout,
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
			},
		},
		CheckRedirect: checkSafeRedirect,
	}
}

func checkSafeRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
		return fmt.Errorf("refusing insecure redirect downgrade from https to %s", req.URL.Scheme)
	}
	if addr, err := netip.ParseAddr(req.URL.Hostname()); err == nil && !iputil.IsPublicIPv4(addr) {
		return fmt.Errorf("refusing redirect to non-public IP %s", addr)
	}
	return nil
}

// FetchOnlineIPs fetches all URLs concurrently with a per-request timeout and 5 MB body cap.
// When client is nil, a default client honoring environment proxies (HTTP_PROXY/HTTPS_PROXY/NO_PROXY)
// with TLS 1.2+ and redirect safety checks is used. Caller-supplied client.Timeout is respected when non-zero.
// Lines are stripped of a leading UTF-8 BOM (line 1) and '#' comments before matching spotify.com,
// scdn.co, or spotifycdn on domain boundaries (case-insensitive), then validated as public IPv4.
// Partial failures and truncation are reported via warnings without aborting successful sources.
func FetchOnlineIPs(ctx context.Context, urls []string, client *http.Client, concurrency int) (ips []string, warnings []string) {
	if len(urls) == 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, []string{err.Error()}
	}
	if client == nil {
		client = newDefaultClient()
	}
	if concurrency <= 0 {
		concurrency = defaultConcurrency
	}
	if concurrency > len(urls) {
		concurrency = len(urls)
	}

	perURLIPs := make([][]string, len(urls))
	perURLWarn := make([]string, len(urls))
	perURLErr := make([]error, len(urls))

	jobs := make(chan int, len(urls))
	for i := range urls {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for range concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				found, warn, err := fetchOne(ctx, client, urls[idx])
				perURLIPs[idx] = found
				perURLWarn[idx] = warn
				perURLErr[idx] = err
			}
		}()
	}
	wg.Wait()

	return dedupePerURL(urls, perURLIPs, perURLWarn, perURLErr)
}

func dedupePerURL(urls []string, perURLIPs [][]string, perURLWarn []string, perURLErr []error) (ips, warnings []string) {
	seen := make(map[string]struct{})
	var cancelErr error
	for i := range urls {
		if err := perURLErr[i]; err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				if cancelErr == nil {
					cancelErr = err
				}
				continue
			}
			warnings = append(warnings, fmt.Sprintf("source %s: %v", urls[i], err))
			continue
		}
		if perURLWarn[i] != "" {
			warnings = append(warnings, perURLWarn[i])
		}
		for _, ip := range perURLIPs[i] {
			if _, exists := seen[ip]; exists {
				continue
			}
			seen[ip] = struct{}{}
			ips = append(ips, ip)
		}
	}
	if cancelErr != nil {
		if errors.Is(cancelErr, context.DeadlineExceeded) {
			warnings = append(warnings, context.DeadlineExceeded.Error())
		} else {
			warnings = append(warnings, context.Canceled.Error())
		}
	}
	return ips, warnings
}

func fetchOne(ctx context.Context, client *http.Client, rawURL string) ([]string, string, error) {
	reqCtx := ctx
	cancel := func() {}
	if client.Timeout == 0 {
		reqCtx, cancel = context.WithTimeout(ctx, defaultRequestTimeout)
	}
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("create request: %w", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("fetch: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorDrainBytes))
		return nil, "", fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	limited := io.LimitReader(resp.Body, maxResponseBodyBytes+1)
	ips, truncated, err := parseSpotifyCandidates(limited)
	if err != nil {
		return nil, "", fmt.Errorf("read response body: %w", err)
	}
	var warn string
	if truncated {
		warn = fmt.Sprintf("source %s: response exceeded %d bytes and was truncated", rawURL, maxResponseBodyBytes)
	}
	return ips, warn, nil
}

func parseSpotifyCandidates(r io.Reader) ([]string, bool, error) {
	br := bufio.NewReader(r)
	seen := make(map[string]struct{})
	var ips []string
	var totalBytes int64
	firstLine := true
	truncated := false

	for {
		line, err := br.ReadString('\n')
		totalBytes += int64(len(line))
		if totalBytes > maxResponseBodyBytes {
			truncated = true
			break
		}
		if len(line) > 0 {
			if firstLine {
				line = strings.TrimPrefix(line, utf8BOM)
				firstLine = false
			}
			if ip, ok := extractSpotifyIP(line); ok {
				if _, exists := seen[ip]; !exists {
					seen[ip] = struct{}{}
					ips = append(ips, ip)
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, false, err
		}
	}

	return ips, truncated, nil
}

func extractSpotifyIP(line string) (string, bool) {
	if idx := strings.IndexByte(line, '#'); idx >= 0 {
		line = line[:idx]
	}
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return "", false
	}
	matched := false
	for _, host := range fields[1:] {
		if containsSpotifyKeyword(strings.ToLower(host)) {
			matched = true
			break
		}
	}
	if !matched {
		return "", false
	}
	addr, ok := iputil.ParseIPv4(fields[0])
	if !ok || !iputil.IsPublicIPv4(addr) {
		return "", false
	}
	return addr.String(), true
}

func containsSpotifyKeyword(lower string) bool {
	for _, tok := range strings.Fields(lower) {
		host := strings.TrimSuffix(tok, ".")
		if host == "spotify.com" || strings.HasSuffix(host, ".spotify.com") {
			return true
		}
		if host == "scdn.co" || strings.HasSuffix(host, ".scdn.co") {
			return true
		}
		if slices.Contains(strings.Split(host, "."), "spotifycdn") {
			return true
		}
	}
	return false
}
