package domains

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/netutil"
)

const (
	defaultAPResolveURL = "https://apresolve.spotify.com/?type=dealer&type=dealer-g2&type=spclient"
	apResolveTimeout    = 3 * time.Second
	apResolveDialBudget = 2 * time.Second
	maxAPResolveBytes   = 64 << 10 // 64 KB
	maxRegionalHosts    = 8
	maxRegionalHostLen  = 64
	regionalCacheTTL    = time.Hour
	regionalNegCacheTTL = 5 * time.Minute
	maxSafeRedirects    = 5
	spclientProbePath   = "/metadata/4/track/3n3Ppam7vgaVa1iaRUc9Lp"
)

var (
	regionalHostRe        = regexp.MustCompile(`^[a-z]{3}[0-9]{1,2}-(spclient|dealer(\.g2)?)\.spotify\.com$`)
	allowedAPResolveHosts = map[string]struct{}{"apresolve.spotify.com": {}}
	apResolveURL          = defaultAPResolveURL
	regionalNow           = time.Now

	regionalMu        sync.Mutex
	regionalCache     []DomainCheck
	regionalExpiry    time.Time
	regionalFailUntil time.Time
	regionalFlight    *regionalCall
)

type regionalCall struct {
	done   chan struct{}
	checks []DomainCheck
}

type apResolveResponse struct {
	Dealer   []string `json:"dealer"`
	DealerG2 []string `json:"dealer-g2"`
	Spclient []string `json:"spclient"`
}

// FetchRegionalDomains queries apresolve.spotify.com for dynamic regional
// spclient and dealer hosts, validates and caps them to 8 entries, caches
// successful results for 1 hour, and applies a 5-minute negative cooldown on
// fetch failure. Returns nil on error, cooldown, or cancellation.
func FetchRegionalDomains(ctx context.Context, client *http.Client) []DomainCheck {
	if cached, hit := loadRegionalCache(); hit {
		return cached
	}
	if ctx.Err() != nil {
		return nil
	}
	call, owner := acquireRegionalCall()
	if !owner {
		select {
		case <-call.done:
			return cloneChecksOrNil(call.checks)
		case <-ctx.Done():
			return nil
		}
	}
	checks := fetchRegionalUncached(ctx, client)
	finishRegionalCall(call, checks)
	return cloneChecksOrNil(checks)
}

func fetchRegionalUncached(ctx context.Context, client *http.Client) []DomainCheck {
	if client == nil {
		client = newSafeAPResolveClient()
	}
	body, err := fetchAPResolveBody(ctx, client, apResolveURL)
	if err != nil {
		if ctx.Err() == nil {
			storeRegionalNegativeCache()
		}
		return nil
	}
	checks := parseRegionalChecks(body)
	if len(checks) == 0 {
		storeRegionalNegativeCache()
		return nil
	}
	storeRegionalCache(checks)
	return checks
}

func acquireRegionalCall() (*regionalCall, bool) {
	regionalMu.Lock()
	defer regionalMu.Unlock()
	if regionalFlight != nil {
		return regionalFlight, false
	}
	call := &regionalCall{done: make(chan struct{})}
	regionalFlight = call
	return call, true
}

func finishRegionalCall(call *regionalCall, checks []DomainCheck) {
	regionalMu.Lock()
	call.checks = checks
	if regionalFlight == call {
		regionalFlight = nil
	}
	close(call.done)
	regionalMu.Unlock()
}

func cloneChecksOrNil(src []DomainCheck) []DomainCheck {
	if len(src) == 0 {
		return nil
	}
	return cloneChecks(src)
}

// MergeRegionalChecks appends regional checks whose lowercase Host is not
// already present in base, preserving base order and cloning slices.
func MergeRegionalChecks(base, regional []DomainCheck) []DomainCheck {
	if len(regional) == 0 {
		return cloneChecks(base)
	}
	out := cloneChecks(base)
	seen := make(map[string]struct{}, len(out)+len(regional))
	for _, c := range out {
		seen[strings.ToLower(c.Host)] = struct{}{}
	}
	for _, r := range regional {
		host := strings.TrimSpace(r.Host)
		key := strings.ToLower(host)
		if key == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		r.Host = host
		r.ExpectedCodes = slices.Clone(r.ExpectedCodes)
		out = append(out, r)
	}
	return out
}

func loadRegionalCache() ([]DomainCheck, bool) {
	regionalMu.Lock()
	defer regionalMu.Unlock()
	now := regionalNow()
	if len(regionalCache) > 0 && now.Before(regionalExpiry) {
		return cloneChecks(regionalCache), true
	}
	if !regionalFailUntil.IsZero() && now.Before(regionalFailUntil) {
		return nil, true
	}
	return nil, false
}

func storeRegionalCache(checks []DomainCheck) {
	regionalMu.Lock()
	regionalCache = cloneChecks(checks)
	regionalExpiry = regionalNow().Add(regionalCacheTTL)
	regionalFailUntil = time.Time{}
	regionalMu.Unlock()
}

func storeRegionalNegativeCache() {
	regionalMu.Lock()
	regionalFailUntil = regionalNow().Add(regionalNegCacheTTL)
	regionalMu.Unlock()
}

func fetchAPResolveBody(ctx context.Context, client *http.Client, rawURL string) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, apResolveTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPResolveBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxAPResolveBytes {
		return nil, errors.New("apresolve response exceeded 64 KB")
	}
	return body, nil
}

func parseRegionalChecks(body []byte) []DomainCheck {
	var parsed apResolveResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil
	}
	raw := make([]string, 0, len(parsed.Spclient)+len(parsed.Dealer)+len(parsed.DealerG2))
	raw = append(raw, parsed.Spclient...)
	raw = append(raw, parsed.Dealer...)
	raw = append(raw, parsed.DealerG2...)

	seen := make(map[string]struct{}, maxRegionalHosts)
	out := make([]DomainCheck, 0, maxRegionalHosts)
	for _, entry := range raw {
		if len(out) >= maxRegionalHosts {
			break
		}
		host, ok := normalizeRegionalHost(entry)
		if !ok {
			continue
		}
		if _, dup := seen[host]; dup {
			continue
		}
		seen[host] = struct{}{}
		out = append(out, regionalDomainCheck(host))
	}
	return out
}

func normalizeRegionalHost(entry string) (string, bool) {
	trimmed := strings.TrimSpace(entry)
	host := strings.ToLower(strings.TrimSuffix(trimmed, ":443"))
	if len(host) == 0 || len(host) >= maxRegionalHostLen {
		return "", false
	}
	if !regionalHostRe.MatchString(host) {
		return "", false
	}
	return host, true
}

func regionalDomainCheck(host string) DomainCheck {
	path := "/"
	if strings.Contains(host, "-spclient.") {
		path = spclientProbePath
	}
	return DomainCheck{
		Host:          host,
		Path:          path,
		Method:        http.MethodGet,
		ExpectedCodes: []int{401},
	}
}

func newSafeAPResolveClient() *http.Client {
	dialer := &net.Dialer{Timeout: apResolveDialBudget}
	return &http.Client{
		Timeout: apResolveTimeout,
		Transport: &http.Transport{
			Proxy:             http.ProxyFromEnvironment,
			DialContext:       netutil.NewSafeDialContext(net.DefaultResolver.LookupNetIP, dialer.DialContext, apResolveDialBudget),
			DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
			},
		},
		CheckRedirect: netutil.CheckRedirect(allowedAPResolveHosts, maxSafeRedirects),
	}
}
