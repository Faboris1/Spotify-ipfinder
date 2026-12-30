// Package probe checks candidate IPv4 addresses directly over TLS/HTTP against Spotify domains.
package probe

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Faboris1/zapret-spotify-ipfinder-go/internal/domains"
)

const (
	defaultConcurrency   = 32
	defaultTimeout       = 4 * time.Second
	defaultLatencyProbes = 3
	defaultPort          = "443"
	maxBodyBytes         = 8 << 10 // 8 KB
)

var (
	stage1Check = domains.DomainCheck{
		Host:          "open.spotify.com",
		Path:          "/",
		Method:        http.MethodGet,
		ExpectedCodes: []int{200},
		CheckGeoBlock: true,
	}

	geoBlockMarkers = []string{
		"not available in your country",
		"/unavailable",
		"/geoblock",
	}
)

// Options configures a Prober instance. Zero values use safe defaults.
type Options struct {
	Concurrency   int
	Timeout       time.Duration
	LatencyProbes int
	Port          string
	RootCAs       *x509.CertPool
}

// IPResult holds the full domain probe outcome and median latency for one candidate IP.
type IPResult struct {
	IP            string
	PassedDomains []string
	FailedDomains []string
	PassedCount   int
	TotalDomains  int
	Latency       time.Duration
	LatencyFailed bool
}

// Prober performs direct IPv4 TLS/HTTP health and latency checks bypassing system proxies.
type Prober struct {
	opts Options
}

// New creates a Prober applying defaults to any unset Options fields.
func New(opts Options) *Prober {
	if opts.Concurrency <= 0 {
		opts.Concurrency = defaultConcurrency
	}
	if opts.Timeout <= 0 {
		opts.Timeout = defaultTimeout
	}
	if opts.LatencyProbes <= 0 {
		opts.LatencyProbes = defaultLatencyProbes
	}
	if opts.Port == "" {
		opts.Port = defaultPort
	}
	return &Prober{opts: opts}
}

// CheckStage1 filters ips to those serving a valid, non-geo-blocked 200 response for open.spotify.com.
func (p *Prober) CheckStage1(ctx context.Context, ips []string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, nil
	}

	okFlags := make([]bool, len(ips))
	workers := min(p.opts.Concurrency, len(ips))

	jobs := make(chan int, len(ips))
	for i := range ips {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				passed, _ := p.probeDomain(ctx, ips[idx], stage1Check)
				okFlags[idx] = passed
			}
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	alive := make([]string, 0, len(ips))
	for i, ok := range okFlags {
		if ok {
			alive = append(alive, ips[i])
		}
	}
	return alive, nil
}

// FullCheck evaluates all checks and measures median latency against open.spotify.com for each IP.
// Results are sorted deterministically via SortResults before returning.
func (p *Prober) FullCheck(ctx context.Context, aliveIPs []string, checks []domains.DomainCheck) ([]IPResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(aliveIPs) == 0 {
		return nil, nil
	}

	results := make([]IPResult, len(aliveIPs))
	sem := make(chan struct{}, p.opts.Concurrency)

	var wg sync.WaitGroup
	for i, ip := range aliveIPs {
		wg.Add(1)
		go func(idx int, targetIP string) {
			defer wg.Done()
			results[idx] = p.checkOneIP(ctx, sem, targetIP, checks)
		}(i, ip)
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	SortResults(results)
	return results, nil
}

// SortResults sorts results by PassedCount DESC, LatencyFailed ASC, Latency ASC, IP ASC.
func SortResults(results []IPResult) {
	slices.SortFunc(results, func(a, b IPResult) int {
		if c := cmp.Compare(b.PassedCount, a.PassedCount); c != 0 {
			return c
		}
		if a.LatencyFailed != b.LatencyFailed {
			if a.LatencyFailed {
				return 1
			}
			return -1
		}
		if c := cmp.Compare(a.Latency, b.Latency); c != 0 {
			return c
		}
		return cmp.Compare(a.IP, b.IP)
	})
}

func (p *Prober) checkOneIP(ctx context.Context, sem chan struct{}, ip string, checks []domains.DomainCheck) IPResult {
	res := IPResult{
		IP:           ip,
		TotalDomains: len(checks),
	}

	passedFlags := make([]bool, len(checks))
	var wg sync.WaitGroup

	for i, check := range checks {
		wg.Add(1)
		go func(idx int, dc domains.DomainCheck) {
			defer wg.Done()
			if !acquire(ctx, sem) {
				return
			}
			defer func() { <-sem }()

			ok, _ := p.probeDomain(ctx, ip, dc)
			passedFlags[idx] = ok
		}(i, check)
	}

	var latency time.Duration
	var latencyOK bool
	wg.Add(1)
	go func() {
		defer wg.Done()
		latency, latencyOK = p.measureLatency(ctx, sem, ip)
	}()

	wg.Wait()

	for i, dc := range checks {
		if passedFlags[i] {
			res.PassedDomains = append(res.PassedDomains, dc.Host)
		} else {
			res.FailedDomains = append(res.FailedDomains, dc.Host)
		}
	}
	res.PassedCount = len(res.PassedDomains)
	if latencyOK {
		res.Latency = latency
	} else {
		res.LatencyFailed = true
		res.Latency = 0
	}

	return res
}

func (p *Prober) measureLatency(ctx context.Context, sem chan struct{}, ip string) (time.Duration, bool) {
	samples := make([]time.Duration, 0, p.opts.LatencyProbes)
	for range p.opts.LatencyProbes {
		if !acquire(ctx, sem) {
			break
		}
		ok, elapsed := p.probeDomain(ctx, ip, stage1Check)
		<-sem
		if ok {
			samples = append(samples, elapsed)
		}
	}
	if len(samples) == 0 {
		return 0, false
	}

	slices.Sort(samples)
	mid := len(samples) / 2
	if len(samples)%2 == 1 {
		return samples[mid], true
	}
	return (samples[mid-1] + samples[mid]) / 2, true
}

func (p *Prober) probeDomain(ctx context.Context, ip string, check domains.DomainCheck) (bool, time.Duration) {
	method := check.Method
	if method == "" {
		method = http.MethodGet
	}
	path := check.Path
	if path == "" {
		path = "/"
	}

	reqCtx, cancel := context.WithTimeout(ctx, p.opts.Timeout)
	defer cancel()

	client, transport := p.newClient(ip, check.Host)
	defer transport.CloseIdleConnections()

	targetURL := "https://" + check.Host + path
	req, err := http.NewRequestWithContext(reqCtx, method, targetURL, nil)
	if err != nil {
		return false, 0
	}
	req.Host = check.Host

	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return false, 0
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	var bodyBytes []byte
	if check.CheckGeoBlock {
		bodyBytes, _ = io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	} else {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes))
	}
	elapsed := time.Since(start)

	if !slices.Contains(check.ExpectedCodes, resp.StatusCode) {
		return false, elapsed
	}
	if check.CheckGeoBlock && isGeoBlocked(resp.Header.Get("Location"), bodyBytes) {
		return false, elapsed
	}
	return true, elapsed
}

func (p *Prober) newClient(ip, host string) (*http.Client, *http.Transport) {
	dialer := &net.Dialer{
		Timeout:   p.opts.Timeout,
		KeepAlive: -1,
	}
	targetAddr := net.JoinHostPort(ip, p.opts.Port)
	transport := &http.Transport{
		Proxy: nil, // Explicitly bypass HTTP_PROXY/HTTPS_PROXY/ALL_PROXY.
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", targetAddr)
		},
		TLSClientConfig: &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
			RootCAs:    p.opts.RootCAs,
		},
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   p.opts.Timeout,
		ResponseHeaderTimeout: p.opts.Timeout,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   p.opts.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return client, transport
}

func isGeoBlocked(location string, body []byte) bool {
	lowerLoc := strings.ToLower(location)
	lowerBody := strings.ToLower(string(body))
	for _, marker := range geoBlockMarkers {
		if strings.Contains(lowerLoc, marker) || strings.Contains(lowerBody, marker) {
			return true
		}
	}
	return false
}

func acquire(ctx context.Context, sem chan struct{}) bool {
	select {
	case sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}
