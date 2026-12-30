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
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

const (
	defaultAPResolveURL = "https://apresolve.spotify.com/?type=dealer&type=dealer-g2&type=spclient"
	apResolveTimeout    = 3 * time.Second
	maxAPResolveBytes   = 64 << 10 // 64 KB
	maxRegionalHosts    = 8
	maxRegionalHostLen  = 64
	regionalCacheTTL    = time.Hour
	maxSafeRedirects    = 5
	spclientProbePath   = "/metadata/4/track/3n3Ppam7vgaVa1iaRUc9Lp"
)

var (
	regionalHostRe = regexp.MustCompile(`^[a-z]{3}[0-9]{1,2}-(spclient|dealer(\.g2)?)\.spotify\.com$`)
	apResolveURL   = defaultAPResolveURL
	regionalNow    = time.Now

	regionalMu     sync.Mutex
	regionalCache  []DomainCheck
	regionalExpiry time.Time
)

type apResolveResponse struct {
	Dealer   []string `json:"dealer"`
	DealerG2 []string `json:"dealer-g2"`
	Spclient []string `json:"spclient"`
}

// resetRegionalCache clears the in-memory apresolve cache (used by tests).
func resetRegionalCache() {
	regionalMu.Lock()
	regionalCache = nil
	regionalExpiry = time.Time{}
	regionalMu.Unlock()
}

// FetchRegionalDomains queries apresolve.spotify.com for dynamic regional
// spclient and dealer hosts, validates and caps them to 8 entries, and caches
// successful results in memory for 1 hour. Returns nil on error or cancellation.
func FetchRegionalDomains(ctx context.Context, client *http.Client) []DomainCheck {
	if cached, ok := loadRegionalCache(); ok {
		return cached
	}
	if ctx.Err() != nil {
		return nil
	}
	if client == nil {
		client = newSafeAPResolveClient()
	}
	body, err := fetchAPResolveBody(ctx, client, apResolveURL)
	if err != nil {
		return nil
	}
	checks := parseRegionalChecks(body)
	if len(checks) == 0 {
		return nil
	}
	storeRegionalCache(checks)
	return cloneChecks(checks)
}

// MergeRegionalChecks appends regional checks whose lowercase Host is not
// already present in base, preserving base order and cloning slices.
func MergeRegionalChecks(base, regional []DomainCheck) []DomainCheck {
	out := cloneChecks(base)
	seen := make(map[string]struct{}, len(out)+len(regional))
	for _, c := range out {
		seen[strings.ToLower(c.Host)] = struct{}{}
	}
	for _, r := range regional {
		key := strings.ToLower(r.Host)
		if key == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		r.ExpectedCodes = slices.Clone(r.ExpectedCodes)
		out = append(out, r)
	}
	return out
}

func loadRegionalCache() ([]DomainCheck, bool) {
	regionalMu.Lock()
	defer regionalMu.Unlock()
	if len(regionalCache) > 0 && regionalNow().Before(regionalExpiry) {
		return cloneChecks(regionalCache), true
	}
	return nil, false
}

func storeRegionalCache(checks []DomainCheck) {
	regionalMu.Lock()
	regionalCache = cloneChecks(checks)
	regionalExpiry = regionalNow().Add(regionalCacheTTL)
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
		Optional:      true,
	}
}

func newSafeAPResolveClient() *http.Client {
	dialer := &net.Dialer{Timeout: apResolveTimeout, KeepAlive: 30 * time.Second}
	return &http.Client{
		Timeout: apResolveTimeout,
		Transport: &http.Transport{
			Proxy:             http.ProxyFromEnvironment,
			DialContext:       safeAPResolveDial(dialer.DialContext),
			DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
			},
		},
		CheckRedirect: checkAPResolveRedirect,
	}
}

func safeAPResolveDial(dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		addrs, err := resolveAPResolvePublicIPs(ctx, host)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range addrs {
			conn, dialErr := dial(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

func resolveAPResolvePublicIPs(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if !isPublicAddr(ip) {
			return nil, fmt.Errorf("refusing non-public IP %s", ip)
		}
		return []netip.Addr{ip}, nil
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no IP addresses for %s", host)
	}
	for _, ip := range addrs {
		if !isPublicAddr(ip) {
			return nil, fmt.Errorf("refusing non-public IP %s for %s", ip, host)
		}
	}
	return addrs, nil
}

func isPublicAddr(addr netip.Addr) bool {
	if addr.Is4In6() {
		return false
	}
	if addr.Is4() {
		return iputil.IsPublicIPv4(addr)
	}
	return addr.Is6() && addr.IsGlobalUnicast() &&
		!addr.IsPrivate() && !addr.IsLoopback() &&
		!addr.IsLinkLocalUnicast() && !addr.IsLinkLocalMulticast() &&
		!addr.IsUnspecified()
}

func checkAPResolveRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxSafeRedirects {
		return fmt.Errorf("stopped after %d redirects", maxSafeRedirects)
	}
	if !strings.EqualFold(req.URL.Scheme, "https") || req.URL.Hostname() == "" || req.URL.User != nil {
		return errors.New("refusing unsafe redirect")
	}
	if addr, err := netip.ParseAddr(req.URL.Hostname()); err == nil && !isPublicAddr(addr) {
		return fmt.Errorf("refusing redirect to non-public IP %s", addr)
	}
	return nil
}
