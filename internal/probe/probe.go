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
	maxGeoBlockBodyBytes = 64 << 10 // 64 KB for geo-block detection
)

var (
	stage1Check = lookupStage1Check()

	geoBlockMarkers = []string{
		"not available in your country",
		"/unavailable",
		"/geoblock",
	}

	geoBlockMarkerBytes = [][]byte{
		[]byte("not available in your country"),
		[]byte("/unavailable"),
		[]byte("/geoblock"),
	}

	geoBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, maxGeoBlockBodyBytes)
			return &b
		},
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
// Returned IPs are canonicalized.
func (p *Prober) CheckStage1(ctx context.Context, ips []string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, nil
	}

	passedIPs := make([]string, len(ips))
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
					if passed {
						passedIPs[idx] = canonical
					}
				}
				p.reportStage1(&doneCount, &aliveCount, len(ips), passed)
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	alive := make([]string, 0, len(ips))
	for _, ip := range passedIPs {
		if ip != "" {
			alive = append(alive, ip)
		}
	}
	return alive, nil
}

type fullProbeTask struct {
	ipIdx      int
	ip         string
	checkIdx   int // >= 0 for domain check, -1 for latency probe
	latencyIdx int
}

type ipProbeState struct {
	ip          string
	valid       bool
	passedFlags []bool
	latSamples  []time.Duration
	latOK       []bool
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
	results, err := p.runFullBatch(ctx, aliveIPs, checks, true)
	if err != nil {
		return nil, err
	}
	SortResults(results)
	return results, nil
}

func (p *Prober) runFullBatch(ctx context.Context, ips []string, checks []domains.DomainCheck, reportProgress bool) ([]IPResult, error) {
	var stage2Done atomic.Int64
	totalProbes := len(ips) * (len(checks) + p.opts.LatencyProbes)
	var donePtr *atomic.Int64
	if reportProgress {
		donePtr = &stage2Done
	}
	states, tasks := p.buildFullProbeTasks(ips, checks, donePtr, totalProbes)
	p.runFullProbeWorkers(ctx, tasks, states, checks, donePtr, totalProbes)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	results := make([]IPResult, len(states))
	for i, st := range states {
		results[i] = assembleIPResult(st, checks)
	}
	return results, nil
}

func (p *Prober) buildFullProbeTasks(ips []string, checks []domains.DomainCheck, doneCount *atomic.Int64, totalProbes int) ([]ipProbeState, []fullProbeTask) {
	states := make([]ipProbeState, len(ips))
	tasks := make([]fullProbeTask, 0, totalProbes)
	for ipIdx, rawIP := range ips {
		canonical, ok := p.isAllowedIP(rawIP)
		if !ok {
			states[ipIdx] = ipProbeState{ip: rawIP}
			if doneCount != nil {
				for range len(checks) + p.opts.LatencyProbes {
					p.reportStage2(doneCount, totalProbes)
				}
			}
			continue
		}
		states[ipIdx] = ipProbeState{
			ip:          canonical,
			valid:       true,
			passedFlags: make([]bool, len(checks)),
			latSamples:  make([]time.Duration, p.opts.LatencyProbes),
			latOK:       make([]bool, p.opts.LatencyProbes),
		}
		for checkIdx := range checks {
			tasks = append(tasks, fullProbeTask{ipIdx: ipIdx, ip: canonical, checkIdx: checkIdx})
		}
		for latIdx := range p.opts.LatencyProbes {
			tasks = append(tasks, fullProbeTask{ipIdx: ipIdx, ip: canonical, checkIdx: -1, latencyIdx: latIdx})
		}
	}
	return states, tasks
}

func (p *Prober) runFullProbeWorkers(
	ctx context.Context,
	tasks []fullProbeTask,
	states []ipProbeState,
	checks []domains.DomainCheck,
	doneCount *atomic.Int64,
	totalProbes int,
) {
	if len(tasks) == 0 {
		return
	}
	jobs := make(chan fullProbeTask, len(tasks))
	for _, task := range tasks {
		jobs <- task
	}
	close(jobs)

	var wg sync.WaitGroup
	for range min(p.opts.Concurrency, len(tasks)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for task := range jobs {
				if ctx.Err() != nil {
					return
				}
				p.executeFullTask(ctx, task, &states[task.ipIdx], checks)
				if doneCount != nil {
					p.reportStage2(doneCount, totalProbes)
				}
			}
		}()
	}
	wg.Wait()
}

func (p *Prober) executeFullTask(ctx context.Context, task fullProbeTask, st *ipProbeState, checks []domains.DomainCheck) {
	if task.checkIdx >= 0 {
		ok, _ := p.probeDomain(ctx, task.ip, checks[task.checkIdx])
		st.passedFlags[task.checkIdx] = ok
		return
	}
	ok, elapsed := p.probeDomain(ctx, task.ip, stage1Check)
	st.latSamples[task.latencyIdx] = elapsed
	st.latOK[task.latencyIdx] = ok
}

func assembleIPResult(st ipProbeState, checks []domains.DomainCheck) IPResult {
	if !st.valid {
		return failedIPResult(st.ip, checks)
	}
	res := IPResult{IP: st.ip, TotalDomains: len(checks)}
	for i, dc := range checks {
		if st.passedFlags[i] {
			res.PassedDomains = append(res.PassedDomains, dc.Host)
		} else {
			res.FailedDomains = append(res.FailedDomains, dc.Host)
		}
	}
	res.PassedCount = len(res.PassedDomains)
	samples := make([]time.Duration, 0, len(st.latSamples))
	for i, ok := range st.latOK {
		if ok {
			samples = append(samples, st.latSamples[i])
		}
	}
	if lat, ok := medianDuration(samples); ok {
		res.Latency = lat
	} else {
		res.LatencyFailed = true
	}
	return res
}

func medianDuration(samples []time.Duration) (time.Duration, bool) {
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
	ok := evaluateResponse(resp, check)
	if ctx.Err() != nil {
		return false, 0
	}
	return ok, tcpLatency(start)
}

func evaluateResponse(resp *http.Response, check domains.DomainCheck) bool {
	if !slices.Contains(check.ExpectedCodes, resp.StatusCode) {
		return false
	}
	if !check.CheckGeoBlock {
		return true
	}
	if isGeoBlocked(resp.Header.Get("Location"), nil) {
		return false
	}
	bufPtr := geoBufPool.Get().(*[]byte)
	defer geoBufPool.Put(bufPtr)
	n, err := readGeoBlockBodyInto(resp, *bufPtr)
	return err == nil && !isGeoBlocked("", (*bufPtr)[:n])
}

func readGeoBlockBody(resp *http.Response, limit int64) ([]byte, error) {
	if limit <= 0 {
		return nil, nil
	}
	buf := make([]byte, limit)
	n, err := readGeoBlockBodyInto(resp, buf)
	return buf[:n], err
}

func readGeoBlockBodyInto(resp *http.Response, buf []byte) (int, error) {
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	var src io.Reader = resp.Body
	switch enc {
	case "", "identity":
	case "gzip":
		gr, err := gzip.NewReader(io.LimitReader(resp.Body, int64(len(buf))*2))
		if errors.Is(err, io.EOF) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		defer func() { _ = gr.Close() }()
		src = gr
	default:
		return 0, fmt.Errorf("unsupported content-encoding %q", enc)
	}
	total := 0
	for total < len(buf) {
		n, readErr := src.Read(buf[total:])
		total += n
		if readErr == io.EOF {
			return total, nil
		}
		if readErr != nil {
			return total, readErr
		}
	}
	return total, nil
}

func (p *Prober) newClient(ip, host string) (*http.Client, *http.Transport) {
	dialer := &net.Dialer{
		Timeout:   p.opts.Timeout,
		KeepAlive: -1,
	}
	var dialFn func(context.Context, string, string) (net.Conn, error)
	if ip == "" && !p.opts.AllowNonPublic {
		perAttempt := min(p.opts.Timeout, 2*time.Second)
		safeDial := netutil.NewSafeDialContext(
			func(ctx context.Context, _, h string) ([]netip.Addr, error) {
				return net.DefaultResolver.LookupNetIP(ctx, "ip4", h)
			},
			func(ctx context.Context, _, addr string) (net.Conn, error) {
				return dialer.DialContext(ctx, "tcp4", addr)
			},
			perAttempt,
		)
		dialFn = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return safeDial(ctx, "tcp4", net.JoinHostPort(host, p.opts.Port))
		}
	} else {
		target := dialTarget(ip, host, p.opts.Port)
		dialFn = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", target)
		}
	}
	transport := &http.Transport{
		Proxy:                 nil, // Explicitly bypass HTTP_PROXY/HTTPS_PROXY/ALL_PROXY.
		DialContext:           dialFn,
		TLSClientConfig:       &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: p.opts.RootCAs},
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

// dialTarget returns the TCP address to dial: ip:port when ip is set, otherwise
// host:port so the system resolver picks the address.
func dialTarget(ip, host, port string) string {
	if ip == "" {
		return net.JoinHostPort(host, port)
	}
	return net.JoinHostPort(ip, port)
}

func isGeoBlocked(location string, body []byte) bool {
	if location != "" {
		for _, marker := range geoBlockMarkers {
			if containsASCIIFoldString(location, marker) {
				return true
			}
		}
	}
	if len(body) > 0 {
		for _, marker := range geoBlockMarkerBytes {
			if containsASCIIFoldBytes(body, marker) {
				return true
			}
		}
	}
	return false
}

func containsASCIIFoldBytes(haystack, lowerNeedle []byte) bool {
	nLen := len(lowerNeedle)
	if nLen == 0 {
		return true
	}
	if len(haystack) < nLen {
		return false
	}
	firstLo := lowerNeedle[0]
	firstHi := firstLo
	if firstLo >= 'a' && firstLo <= 'z' {
		firstHi = firstLo - ('a' - 'A')
	}
	limit := len(haystack) - nLen
	for i := 0; i <= limit; i++ {
		if haystack[i] != firstLo && haystack[i] != firstHi {
			continue
		}
		if matchASCIIFoldBytes(haystack[i+1:i+nLen], lowerNeedle[1:]) {
			return true
		}
	}
	return false
}

func matchASCIIFoldBytes(a, lowerNeedle []byte) bool {
	for i, want := range lowerNeedle {
		c := a[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != want {
			return false
		}
	}
	return true
}

func containsASCIIFoldString(haystack, lowerNeedle string) bool {
	nLen := len(lowerNeedle)
	if nLen == 0 {
		return true
	}
	if len(haystack) < nLen {
		return false
	}
	firstLo := lowerNeedle[0]
	firstHi := firstLo
	if firstLo >= 'a' && firstLo <= 'z' {
		firstHi = firstLo - ('a' - 'A')
	}
	limit := len(haystack) - nLen
	for i := 0; i <= limit; i++ {
		if haystack[i] != firstLo && haystack[i] != firstHi {
			continue
		}
		match := true
		for j := 1; j < nLen; j++ {
			c := haystack[i+j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != lowerNeedle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
