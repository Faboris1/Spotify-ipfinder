// Package probe checks candidate IPv4 addresses directly over TLS/HTTP against Spotify domains.
package probe

import (
	"cmp"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
	"github.com/Faboris1/Spotify-ipfinder/internal/netutil"
)

const (
	defaultConcurrency   = 32
	defaultTimeout       = 4 * time.Second
	defaultLatencyProbes = 3
	defaultPort          = "443"
	maxBodyBytes         = 8 << 10  // 8 KB for non-geoblock responses
	maxGeoBlockBodyBytes = 64 << 10 // 64 KB for geo-block detection
)

var (
	stage1Check = lookupStage1Check()

	geoBlockMarkers = []string{
		"not available in your country",
		"/unavailable",
		"/geoblock",
	}
)

func lookupStage1Check() domains.DomainCheck {
	for _, d := range domains.DefaultDomains(false) {
		if d.Host == "open.spotify.com" {
			return d
		}
	}
	panic("probe: open.spotify.com missing from domains.DefaultDomains")
}

// Options configures a Prober instance. Zero values use safe defaults.
type Options struct {
	Concurrency      int
	Timeout          time.Duration
	LatencyProbes    int
	Port             string
	RootCAs          *x509.CertPool
	AllowNonPublic   bool // For unit tests targeting loopback httptest TLS servers only.
	OnStage1Progress func(done, total, alive int)
	OnStage2Progress func(done, total int)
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

// HasPassedDomain reports whether host appears in PassedDomains (case-insensitive).
func (r IPResult) HasPassedDomain(host string) bool {
	for _, d := range r.PassedDomains {
		if strings.EqualFold(d, host) {
			return true
		}
	}
	return false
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

func (p *Prober) isAllowedIP(ip string) (string, bool) {
	addr, ok := iputil.ParseIPv4(ip)
	if !ok {
		return "", false
	}
	if !p.opts.AllowNonPublic && !iputil.IsPublicIPv4(addr) {
		return "", false
	}
	return addr.String(), true
}

func makeIndexJobs(n int) chan int {
	jobs := make(chan int, n)
	for i := range n {
		jobs <- i
	}
	close(jobs)
	return jobs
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
	jobs := makeIndexJobs(len(ips))
	var doneCount, aliveCount atomic.Int64
	var wg sync.WaitGroup
	for range min(p.opts.Concurrency, len(ips)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				passed := false
				if canonical, ok := p.isAllowedIP(ips[idx]); ok {
					passed, _ = p.probeDomain(ctx, canonical, stage1Check)
				}
				okFlags[idx] = passed
				p.reportStage1(&doneCount, &aliveCount, len(ips), passed)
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
	jobs := makeIndexJobs(len(aliveIPs))
	var stage2Done atomic.Int64
	totalProbes := len(aliveIPs) * (len(checks) + p.opts.LatencyProbes)
	var wg sync.WaitGroup
	for range min(p.opts.Concurrency, len(aliveIPs)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				results[idx] = p.fullCheckOne(ctx, sem, aliveIPs[idx], checks, &stage2Done, totalProbes)
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	SortResults(results)
	return results, nil
}

func (p *Prober) fullCheckOne(ctx context.Context, sem chan struct{}, targetIP string, checks []domains.DomainCheck, doneCount *atomic.Int64, totalProbes int) IPResult {
	canonical, ok := p.isAllowedIP(targetIP)
	if !ok {
		for range len(checks) + p.opts.LatencyProbes {
			p.reportStage2(doneCount, totalProbes)
		}
		return failedIPResult(targetIP, checks)
	}
	return p.checkOneIP(ctx, sem, canonical, checks, doneCount, totalProbes)
}

func failedIPResult(ip string, checks []domains.DomainCheck) IPResult {
	failed := make([]string, len(checks))
	for i, dc := range checks {
		failed[i] = dc.Host
	}
	return IPResult{
		IP:            ip,
		FailedDomains: failed,
		TotalDomains:  len(checks),
		LatencyFailed: true,
	}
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

func (p *Prober) reportStage1(doneCount, aliveCount *atomic.Int64, total int, passed bool) {
	if p.opts.OnStage1Progress == nil {
		return
	}
	done := int(doneCount.Add(1))
	var alive int
	if passed {
		alive = int(aliveCount.Add(1))
	} else {
		alive = int(aliveCount.Load())
	}
	p.opts.OnStage1Progress(done, total, alive)
}

func (p *Prober) reportStage2(doneCount *atomic.Int64, total int) {
	if p.opts.OnStage2Progress == nil {
		return
	}
	p.opts.OnStage2Progress(int(doneCount.Add(1)), total)
}

func (p *Prober) runDomainChecks(ctx context.Context, sem chan struct{}, ip string, checks []domains.DomainCheck, passedFlags []bool, wg *sync.WaitGroup, doneCount *atomic.Int64, totalProbes int) {
	if len(checks) == 0 {
		return
	}
	workers := min(len(checks), p.opts.Concurrency)
	jobs := make(chan int, len(checks))
	for i := range checks {
		jobs <- i
	}
	close(jobs)

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				ok, acquired := p.probeWithSem(ctx, sem, ip, checks[idx])
				if !acquired {
					return
				}
				passedFlags[idx] = ok
				p.reportStage2(doneCount, totalProbes)
			}
		}()
	}
}

func (p *Prober) probeWithSem(ctx context.Context, sem chan struct{}, ip string, check domains.DomainCheck) (ok, acquired bool) {
	if !acquire(ctx, sem) {
		return false, false
	}
	defer func() { <-sem }()
	ok, _ = p.probeDomain(ctx, ip, check)
	return ok, true
}

func (p *Prober) latencyProbeWithSem(ctx context.Context, sem chan struct{}, ip string) (elapsed time.Duration, ok, acquired bool) {
	if !acquire(ctx, sem) {
		return 0, false, false
	}
	defer func() { <-sem }()
	ok, elapsed = p.probeDomain(ctx, ip, stage1Check)
	return elapsed, ok, true
}

func (p *Prober) checkOneIP(ctx context.Context, sem chan struct{}, ip string, checks []domains.DomainCheck, doneCount *atomic.Int64, totalProbes int) IPResult {
	res := IPResult{
		IP:           ip,
		TotalDomains: len(checks),
	}

	passedFlags := make([]bool, len(checks))
	var wg sync.WaitGroup
	p.runDomainChecks(ctx, sem, ip, checks, passedFlags, &wg, doneCount, totalProbes)

	var latency time.Duration
	var latencyOK bool
	wg.Add(1)
	go func() {
		defer wg.Done()
		latency, latencyOK = p.measureLatency(ctx, sem, ip, doneCount, totalProbes)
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

func (p *Prober) measureLatency(ctx context.Context, sem chan struct{}, ip string, doneCount *atomic.Int64, totalProbes int) (time.Duration, bool) {
	samples := make([]time.Duration, 0, p.opts.LatencyProbes)
	for range p.opts.LatencyProbes {
		elapsed, ok, acquired := p.latencyProbeWithSem(ctx, sem, ip)
		if !acquired {
			break
		}
		if ok {
			samples = append(samples, elapsed)
		}
		p.reportStage2(doneCount, totalProbes)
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

func withTCPTrace(ctx context.Context) (context.Context, func(time.Time) time.Duration) {
	var tcpMu sync.Mutex
	var tcpStart time.Time
	var tcpRTT time.Duration
	var tcpConnected bool
	trace := &httptrace.ClientTrace{
		ConnectStart: func(_, _ string) {
			tcpMu.Lock()
			tcpStart = time.Now()
			tcpMu.Unlock()
		},
		ConnectDone: func(_, _ string, err error) {
			if err != nil {
				return
			}
			tcpMu.Lock()
			if !tcpStart.IsZero() {
				tcpRTT = max(time.Since(tcpStart), time.Microsecond)
				tcpConnected = true
			}
			tcpMu.Unlock()
		},
	}
	elapsed := func(start time.Time) time.Duration {
		d := time.Since(start)
		tcpMu.Lock()
		if tcpConnected {
			d = tcpRTT
		}
		tcpMu.Unlock()
		return d
	}
	return httptrace.WithClientTrace(ctx, trace), elapsed
}

func (p *Prober) probeDomain(ctx context.Context, ip string, check domains.DomainCheck) (bool, time.Duration) {
	if ip != "" {
		canonical, ok := p.isAllowedIP(ip)
		if !ok {
			return false, 0
		}
		ip = canonical
	}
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
	reqCtx, tcpLatency := withTCPTrace(reqCtx)

	client, transport := p.newClient(ip, check.Host)
	defer transport.CloseIdleConnections()

	req, err := http.NewRequestWithContext(reqCtx, method, "https://"+check.Host+path, nil)
	if err != nil {
		return false, 0
	}
	req.Host = check.Host
	req.Header.Set("Accept-Encoding", "gzip")

	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return false, 0
	}
	defer func() { _ = resp.Body.Close() }()
	return evaluateResponse(resp, check), tcpLatency(start)
}

func evaluateResponse(resp *http.Response, check domains.DomainCheck) bool {
	if !slices.Contains(check.ExpectedCodes, resp.StatusCode) {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes))
		return false
	}
	if check.CheckGeoBlock {
		if isGeoBlocked(resp.Header.Get("Location"), nil) {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes))
			return false
		}
		bodyBytes, err := readGeoBlockBody(resp, maxGeoBlockBodyBytes)
		if err != nil || isGeoBlocked("", bodyBytes) {
			return false
		}
		return true
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes))
	return true
}

func readGeoBlockBody(resp *http.Response, limit int64) ([]byte, error) {
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	var src io.Reader = resp.Body
	switch enc {
	case "", "identity":
	case "gzip":
		gr, err := gzip.NewReader(io.LimitReader(resp.Body, limit*2))
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		defer func() { _ = gr.Close() }()
		src = gr
	default:
		return nil, fmt.Errorf("unsupported content-encoding %q", enc)
	}
	return io.ReadAll(io.LimitReader(src, limit))
}

func (p *Prober) newClient(ip, host string) (*http.Client, *http.Transport) {
	dialer := &net.Dialer{
		Timeout:   p.opts.Timeout,
		KeepAlive: -1,
	}
	transport := &http.Transport{
		Proxy: nil, // Explicitly bypass HTTP_PROXY/HTTPS_PROXY/ALL_PROXY.
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if ip == "" && !p.opts.AllowNonPublic {
				return dialSystemPublic(ctx, dialer, host, p.opts.Port)
			}
			return dialer.DialContext(ctx, "tcp4", dialTarget(ip, host, p.opts.Port))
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

func dialSystemPublic(ctx context.Context, dialer *net.Dialer, host, port string) (net.Conn, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		if !netutil.IsPublicAddr(addr) || !addr.Is4() {
			return nil, fmt.Errorf("probe: refusing non-public IP %s", addr)
		}
		return dialer.DialContext(ctx, "tcp4", net.JoinHostPort(addr.String(), port))
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("probe: no IPv4 addresses resolved for %s", host)
	}
	for _, addr := range addrs {
		if !netutil.IsPublicAddr(addr) {
			return nil, fmt.Errorf("probe: refusing non-public IP %s for %s", addr, host)
		}
	}
	var lastErr error
	for _, addr := range addrs {
		conn, err := dialer.DialContext(ctx, "tcp4", net.JoinHostPort(addr.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// dialTarget returns the TCP address to dial: ip:port when ip is set, otherwise
// host:port so the system resolver picks the address.
func dialTarget(ip, host, port string) string {
	if ip == "" {
		return net.JoinHostPort(host, port)
	}
	return net.JoinHostPort(ip, port)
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
