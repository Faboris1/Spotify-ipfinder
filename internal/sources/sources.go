// Package sources downloads online hosts lists and extracts public Spotify IPv4 candidates.
package sources

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Faboris1/zapret-spotify-ipfinder-go/internal/iputil"
)

const (
	defaultRequestTimeout = 10 * time.Second
	defaultConcurrency    = 4
	maxResponseBodyBytes  = 5 << 20 // 5 MB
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

var spotifyKeywords = []string{"spotify.com", "scdn.co", "spotifycdn"}

// DefaultURLs returns a copy of the default upstream hosts list URLs.
func DefaultURLs() []string {
	return slices.Clone(defaultURLList)
}

// FetchOnlineIPs fetches all URLs concurrently with a per-request timeout and 5 MB body cap.
// Lines are stripped of '#' comments before matching spotify.com, scdn.co, or spotifycdn
// (case-insensitive), then filtered through iputil.ParseIPv4Candidates.
// Partial failures are reported via warnings without aborting successful sources.
func FetchOnlineIPs(ctx context.Context, urls []string, client *http.Client, concurrency int) (ips []string, warnings []string) {
	if len(urls) == 0 {
		return nil, nil
	}
	if client == nil {
		client = &http.Client{Timeout: defaultRequestTimeout}
	}
	if concurrency <= 0 {
		concurrency = defaultConcurrency
	}
	if concurrency > len(urls) {
		concurrency = len(urls)
	}

	perURLIPs := make([][]string, len(urls))
	perURLWarn := make([]string, len(urls))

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
				found, err := fetchOne(ctx, client, urls[idx])
				if err != nil {
					perURLWarn[idx] = fmt.Sprintf("source %s: %v", urls[idx], err)
					continue
				}
				perURLIPs[idx] = found
			}
		}()
	}
	wg.Wait()

	seen := make(map[string]struct{})
	for i := range urls {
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

	return ips, warnings
}

func fetchOne(ctx context.Context, client *http.Client, rawURL string) ([]string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, defaultRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	limited := io.LimitReader(resp.Body, maxResponseBodyBytes)
	filtered, err := filterSpotifyLines(limited)
	if err != nil {
		return nil, fmt.Errorf("read response body: %w", err)
	}
	return iputil.ParseIPv4Candidates(strings.NewReader(filtered)), nil
}

func filterSpotifyLines(r io.Reader) (string, error) {
	br := bufio.NewReader(r)
	var sb strings.Builder

	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			if idx := strings.IndexByte(line, '#'); idx >= 0 {
				line = line[:idx]
			}
			lower := strings.ToLower(line)
			if containsSpotifyKeyword(lower) {
				sb.WriteString(line)
				if !strings.HasSuffix(line, "\n") {
					sb.WriteByte('\n')
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return "", err
		}
	}

	return sb.String(), nil
}

func containsSpotifyKeyword(lower string) bool {
	for _, kw := range spotifyKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}
