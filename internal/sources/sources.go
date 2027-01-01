// Package sources downloads online hosts lists and extracts public Spotify IPv4 candidates.
package sources

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
	"github.com/Faboris1/Spotify-ipfinder/internal/netutil"
)

const (
	defaultRequestTimeout = 10 * time.Second
	defaultDialAttempt    = 3 * time.Second
	defaultConcurrency    = 4
	maxResponseBodyBytes  = 5 << 20 // 5 MB
	maxErrorDrainBytes    = 4 << 10 // 4 KB
	maxRedirects          = 10
	maxSourceURLs         = 32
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

// newDefaultClient returns an HTTP client honoring HTTPS_PROXY/NO_PROXY
// from the environment, enforcing TLS 1.2+, HTTP/2 & keep-alives, blocking
// non-HTTPS redirects, userinfo, and connections to non-public IP addresses
// at both redirect and dial time.
func newDefaultClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   defaultRequestTimeout,
		KeepAlive: 30 * time.Second,
	}
	return &http.Client{
		Timeout: defaultRequestTimeout,
		Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         netutil.NewSafeDialContext(net.DefaultResolver.LookupNetIP, dialer.DialContext, defaultDialAttempt),
			ForceAttemptHTTP2:   true,
			MaxIdleConnsPerHost: 4,
			IdleConnTimeout:     30 * time.Second,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
			},
		},
		CheckRedirect: netutil.CheckRedirect(nil, maxRedirects),
	}
}

func closeDefaultIdleConns(client *http.Client) {
	if client == nil {
		return
	}
	if tr, ok := client.Transport.(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
}

func validateSourceURL(rawURL string) error {
	if strings.ContainsFunc(rawURL, func(r rune) bool { return r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) }) {
		return errors.New("refusing source URL with control characters")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid source URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("refusing non-https source scheme %q", u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return errors.New("refusing source URL with empty host")
	}
	if u.User != nil {
		return errors.New("refusing source URL with userinfo")
	}
	return nil
}

// redactURL strips query strings, fragments, and userinfo before logging/warning.
func redactURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		if i := strings.IndexAny(rawURL, "?#"); i >= 0 {
			return rawURL[:i]
		}
		return rawURL
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u.String()
}

func sanitizeURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return &url.Error{
			Op:  ue.Op,
			URL: redactURL(ue.URL),
			Err: ue.Err,
		}
	}
	return err
}

// FetchOnlineIPs fetches up to 32 URLs concurrently with a per-request timeout and 5 MB body cap.
// When client is nil, a default client honoring environment proxies (HTTP_PROXY/HTTPS_PROXY/NO_PROXY)
// with TLS 1.2+, HTTPS-only validation, dial-time SSRF protection, and redirect checks is used.
// Caller-supplied client.Timeout is respected when non-zero.
// Lines are stripped of a leading UTF-8 BOM (line 1) and '#' comments before matching spotify.com,
// scdn.co, spotifycdn.com, or spotifycdn.net on domain boundaries (case-insensitive), then
// validated as public IPv4. Partial failures and truncation are reported via sanitized warnings.
func capSourceURLs(urls []string) ([]string, []string) {
	if len(urls) <= maxSourceURLs {
		return urls, nil
	}
	warn := sanitizeWarning(fmt.Sprintf("source list truncated from %d to %d URLs", len(urls), maxSourceURLs))
	return urls[:maxSourceURLs], []string{warn}
}

func makeIndexJobs(n int) chan int {
	jobs := make(chan int, n)
	for i := range n {
		jobs <- i
	}
	close(jobs)
	return jobs
}

func FetchOnlineIPs(ctx context.Context, urls []string, client *http.Client, concurrency int) (ips []string, warnings []string) {
	if len(urls) == 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, []string{sanitizeWarning(err.Error())}
	}
	urls, extraWarn := capSourceURLs(urls)
	strict := client == nil
	if strict {
		client = newDefaultClient()
		defer closeDefaultIdleConns(client)
	}
	if concurrency <= 0 {
		concurrency = defaultConcurrency
	}
	concurrency = min(concurrency, len(urls))

	perURLIPs := make([][]string, len(urls))
	perURLWarn := make([]string, len(urls))
	perURLErr := make([]error, len(urls))
	jobs := makeIndexJobs(len(urls))

	var wg sync.WaitGroup
	for range concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				perURLIPs[idx], perURLWarn[idx], perURLErr[idx] = fetchOne(ctx, client, urls[idx], strict)
			}
		}()
	}
	wg.Wait()

	ips, warnings = dedupePerURL(ctx.Err() != nil, urls, perURLIPs, perURLWarn, perURLErr)
	return ips, append(extraWarn, warnings...)
}

func dedupePerURL(ctxDone bool, urls []string, perURLIPs [][]string, perURLWarn []string, perURLErr []error) (ips, warnings []string) {
	seen := make(map[string]struct{})
	var cancelErr error
	for i := range urls {
		if err := perURLErr[i]; err != nil {
			if ctxDone && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				if cancelErr == nil {
					cancelErr = err
				}
				continue
			}
			warnings = append(warnings, sanitizeWarning(fmt.Sprintf("source %s: %v", redactURL(urls[i]), err)))
			continue
		}
		if perURLWarn[i] != "" {
			warnings = append(warnings, sanitizeWarning(perURLWarn[i]))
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

func fetchOne(ctx context.Context, client *http.Client, rawURL string, strict bool) ([]string, string, error) {
	if strict {
		if err := validateSourceURL(rawURL); err != nil {
			return nil, "", err
		}
	}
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
		return nil, "", fmt.Errorf("fetch: %w", sanitizeURLError(err))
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
		warn = sanitizeWarning(fmt.Sprintf("source %s: response exceeded %d bytes and was truncated", redactURL(rawURL), maxResponseBodyBytes))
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
		if domains.IsSpotifyHostname(host) {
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

// sanitizeWarning strips ANSI CSI escape sequences and C0/C1 control characters
// from warning strings so untrusted network/URL data cannot spoof terminal output.
func sanitizeWarning(s string) string {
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
