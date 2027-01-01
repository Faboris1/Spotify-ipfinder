package probe

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/netutil"
)

const internetProbeTimeout = 3 * time.Second

// LightCheck probes every check concurrently and reports whether all of them passed.
// When ip is empty the hosts are dialed through the system resolver; otherwise the
// TCP connection goes to ip:port with SNI set to each check's host. The returned
// latency is the TCP connect RTT of open.spotify.com, or of the first check (in
// input order) with a positive RTT when open.spotify.com has none.
// An empty checks list or a cancelled context yields (false, 0).
func (p *Prober) LightCheck(ctx context.Context, ip string, checks []domains.DomainCheck) (bool, time.Duration) {
	return p.LightCheckWithOverrides(ctx, ip, checks, nil)
}

// LightCheckWithOverrides behaves like LightCheck, except any host present with
// a non-empty IP in overrides is probed against that IP instead of the primary ip.
func (p *Prober) LightCheckWithOverrides(ctx context.Context, ip string, checks []domains.DomainCheck, overrides map[string]string) (bool, time.Duration) {
	if len(checks) == 0 || ctx.Err() != nil {
		return false, 0
	}
	if ip != "" {
		canonical, ok := p.isAllowedIP(ip)
		if !ok {
			return false, 0
		}
		ip = canonical
	}

	oks := make([]bool, len(checks))
	rtts := make([]time.Duration, len(checks))
	jobs := makeIndexJobs(len(checks))
	var wg sync.WaitGroup
	for range min(p.opts.Concurrency, len(checks)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				targetIP := lookupOverrideIP(overrides, checks[i].Host, ip)
				oks[i], rtts[i] = p.probeDomain(ctx, targetIP, checks[i])
			}
		}()
	}
	wg.Wait()

	if ctx.Err() != nil {
		return false, 0
	}
	return summarizeLightResults(checks, oks, rtts)
}

func lookupOverrideIP(overrides map[string]string, host, fallback string) string {
	if len(overrides) == 0 {
		return fallback
	}
	if ov := strings.TrimSpace(overrides[host]); ov != "" {
		return ov
	}
	for k, v := range overrides {
		if strings.EqualFold(k, host) {
			if ov := strings.TrimSpace(v); ov != "" {
				return ov
			}
		}
	}
	return fallback
}

func summarizeLightResults(checks []domains.DomainCheck, oks []bool, rtts []time.Duration) (bool, time.Duration) {
	all := true
	var first, open time.Duration
	for i, ok := range oks {
		all = all && ok
		if rtts[i] <= 0 {
			continue
		}
		if first == 0 {
			first = rtts[i]
		}
		if open == 0 && strings.EqualFold(checks[i].Host, stage1Check.Host) {
			open = rtts[i]
		}
	}
	if open > 0 {
		return all, open
	}
	return all, first
}

// CheckSingleIP evaluates all checks and the median open.spotify.com latency for a single IP.
func (p *Prober) CheckSingleIP(ctx context.Context, ip string, checks []domains.DomainCheck) (IPResult, error) {
	if err := ctx.Err(); err != nil {
		return IPResult{}, err
	}
	if ip == "" {
		return IPResult{}, errors.New("probe: empty ip")
	}
	canonical, ok := p.isAllowedIP(ip)
	if !ok {
		return IPResult{}, fmt.Errorf("probe: disallowed or invalid ip %q", ip)
	}

	results, err := p.runFullBatch(ctx, []string{canonical}, checks, false)
	if err != nil {
		return IPResult{}, err
	}
	return results[0], nil
}

// InternetAvailable reports whether any of urls answers with an HTTP status within a
// capped 3s timeout. Redirects are not followed and the status code itself is
// irrelevant, so any HTTP response counts as being online. Probes run concurrently and
// are cancelled as soon as one succeeds. Environment proxies are bypassed and
// non-public IPs are blocked unless AllowNonPublic is set.
func (p *Prober) InternetAvailable(ctx context.Context, urls []string) bool {
	if len(urls) == 0 || ctx.Err() != nil {
		return false
	}
	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	client, transport := p.newInternetClient()
	defer transport.CloseIdleConnections()

	found := make(chan bool, len(urls))
	for _, u := range urls {
		go func(target string) { found <- httpResponds(probeCtx, client, target) }(u)
	}
	for range urls {
		select {
		case ok := <-found:
			if ok {
				return true
			}
		case <-ctx.Done():
			return false
		}
	}
	return false
}

func (p *Prober) newInternetClient() (*http.Client, *http.Transport) {
	timeout := min(p.opts.Timeout, internetProbeTimeout)
	dialer := &net.Dialer{
		Timeout:   timeout,
		KeepAlive: -1,
	}
	dialFn := dialer.DialContext
	if !p.opts.AllowNonPublic {
		perAttempt := min(timeout, 2*time.Second)
		dialFn = netutil.NewSafeDialContext(net.DefaultResolver.LookupNetIP, dialer.DialContext, perAttempt)
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialFn,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: p.opts.RootCAs},
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return client, transport
}

func httpResponds(ctx context.Context, client *http.Client, rawURL string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode > 0
}

// MeasurePings probes each unique allowed IP once against open.spotify.com and
// returns TCP connect RTTs for healthy responses only.
func (p *Prober) MeasurePings(ctx context.Context, ips []string) map[string]time.Duration {
	if len(ips) == 0 || ctx.Err() != nil {
		return nil
	}
	valid := p.dedupeAllowedIPs(ips)
	if len(valid) == 0 {
		return nil
	}
	jobs := makeIndexJobs(len(valid))
	rtts := make([]time.Duration, len(valid))
	var wg sync.WaitGroup
	for range min(p.opts.Concurrency, len(valid)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				if ok, rtt := p.probeDomain(ctx, valid[idx], stage1Check); ok && rtt > 0 {
					rtts[idx] = rtt
				}
			}
		}()
	}
	wg.Wait()
	return collectPingMap(valid, rtts)
}

func (p *Prober) dedupeAllowedIPs(ips []string) []string {
	seen := make(map[string]struct{}, len(ips))
	valid := make([]string, 0, len(ips))
	for _, ip := range ips {
		canonical, ok := p.isAllowedIP(ip)
		if !ok {
			continue
		}
		if _, dup := seen[canonical]; dup {
			continue
		}
		seen[canonical] = struct{}{}
		valid = append(valid, canonical)
	}
	return valid
}

func collectPingMap(ips []string, rtts []time.Duration) map[string]time.Duration {
	var out map[string]time.Duration
	for i, rtt := range rtts {
		if rtt <= 0 {
			continue
		}
		if out == nil {
			out = make(map[string]time.Duration)
		}
		out[ips[i]] = rtt
	}
	return out
}
