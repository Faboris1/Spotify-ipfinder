// Package probe checks candidate IPv4 addresses directly over TLS/HTTP against Spotify domains.
package probe

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

const (
	defaultConcurrency   = 32
	defaultTimeout       = 4 * time.Second
	defaultLatencyProbes = 3
	defaultPort          = "443"
	tlsSessionCacheSize  = 128
)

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
	opts            Options
	tlsSessionCache tls.ClientSessionCache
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
	return &Prober{
		opts:            opts,
		tlsSessionCache: tls.NewLRUClientSessionCache(tlsSessionCacheSize),
	}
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

func (p *Prober) dedupeInputIPs(ips []string) []string {
	if len(ips) <= 1 {
		return ips
	}
	seen := make(map[string]struct{}, len(ips))
	out := make([]string, 0, len(ips))
	for _, raw := range ips {
		key := strings.TrimSpace(raw)
		if canonical, ok := p.isAllowedIP(raw); ok {
			key = canonical
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, raw)
	}
	return out
}

func makeIndexJobs(n int) chan int {
	jobs := make(chan int, n)
	for i := range n {
		jobs <- i
	}
	close(jobs)
	return jobs
}

type stage1Progress struct {
	mu    sync.Mutex
	done  int
	alive int
}

// CheckStage1 filters ips to those serving a valid, non-geo-blocked 200 response for open.spotify.com.
// Returned IPs are canonicalized and deduplicated in first-seen order.
func (p *Prober) CheckStage1(ctx context.Context, ips []string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, nil
	}
	ips = p.dedupeInputIPs(ips)
	passedIPs := make([]string, len(ips))
	var nextIdx atomic.Int64
	var progress stage1Progress
	var wg sync.WaitGroup
	for range min(p.opts.Concurrency, len(ips)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.runStage1Worker(ctx, ips, passedIPs, &nextIdx, &progress)
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return collectAliveIPs(passedIPs), nil
}

func (p *Prober) runStage1Worker(
	ctx context.Context,
	ips, passedIPs []string,
	nextIdx *atomic.Int64,
	progress *stage1Progress,
) {
	for {
		idx := int(nextIdx.Add(1) - 1)
		if idx >= len(ips) || ctx.Err() != nil {
			return
		}
		passed := false
		if canonical, ok := p.isAllowedIP(ips[idx]); ok {
			passed, _ = p.probeDomain(ctx, canonical, stage1Check)
			if passed {
				passedIPs[idx] = canonical
			}
		}
		p.reportStage1(progress, len(ips), passed)
	}
}

func collectAliveIPs(passedIPs []string) []string {
	alive := make([]string, 0, len(passedIPs))
	for _, ip := range passedIPs {
		if ip != "" {
			alive = append(alive, ip)
		}
	}
	return alive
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
// Input IPs are deduplicated and results are sorted deterministically via SortResults before returning.
func (p *Prober) FullCheck(ctx context.Context, aliveIPs []string, checks []domains.DomainCheck) ([]IPResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(aliveIPs) == 0 {
		return nil, nil
	}
	aliveIPs = p.dedupeInputIPs(aliveIPs)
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
	var nextIdx atomic.Int64
	var wg sync.WaitGroup
	for range min(p.opts.Concurrency, len(tasks)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(nextIdx.Add(1) - 1)
				if i >= len(tasks) || ctx.Err() != nil {
					return
				}
				task := tasks[i]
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
	return samples[mid-1] + (samples[mid]-samples[mid-1])/2, true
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

func (p *Prober) reportStage1(progress *stage1Progress, total int, passed bool) {
	if p.opts.OnStage1Progress == nil {
		return
	}
	progress.mu.Lock()
	defer progress.mu.Unlock()
	progress.done++
	if passed {
		progress.alive++
	}
	p.opts.OnStage1Progress(progress.done, total, progress.alive)
}

func (p *Prober) reportStage2(doneCount *atomic.Int64, total int) {
	if p.opts.OnStage2Progress == nil {
		return
	}
	p.opts.OnStage2Progress(int(doneCount.Add(1)), total)
}
