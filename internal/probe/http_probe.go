package probe

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/netutil"
)

var stage1Check = lookupStage1Check()

func lookupStage1Check() domains.DomainCheck {
	for _, d := range domains.DefaultDomains(false) {
		if d.Host == "open.spotify.com" {
			return d
		}
	}
	panic("probe: open.spotify.com missing from domains.DefaultDomains")
}

// tcpRTTTracker records the TCP connect duration of the successful tcp4 dial,
// excluding DNS resolution and any failed failover attempts.
type tcpRTTTracker struct {
	mu  sync.Mutex
	rtt time.Duration
	ok  bool
}

func (t *tcpRTTTracker) dial(ctx context.Context, dialer *net.Dialer, addr string) (net.Conn, error) {
	start := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp4", addr)
	if err == nil {
		d := max(time.Since(start), time.Microsecond)
		t.mu.Lock()
		t.rtt = d
		t.ok = true
		t.mu.Unlock()
	}
	return conn, err
}

func (t *tcpRTTTracker) elapsed(fallbackStart time.Time) time.Duration {
	d := time.Since(fallbackStart)
	t.mu.Lock()
	if t.ok {
		d = t.rtt
	}
	t.mu.Unlock()
	return d
}

func (p *Prober) probeDomain(ctx context.Context, ip string, check domains.DomainCheck) (bool, time.Duration) {
	if ip != "" {
		canonical, ok := p.isAllowedIP(ip)
		if !ok {
			return false, 0
		}
		ip = canonical
	}
	reqCtx, cancel := context.WithTimeout(ctx, p.opts.Timeout)
	defer cancel()

	var tracker tcpRTTTracker
	client, transport := p.newClient(ip, check.Host, &tracker)
	defer transport.CloseIdleConnections()

	req, err := buildProbeRequest(reqCtx, check)
	if err != nil {
		return false, 0
	}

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
	return ok, tracker.elapsed(start)
}

func buildProbeRequest(ctx context.Context, check domains.DomainCheck) (*http.Request, error) {
	method := check.Method
	if method == "" {
		method = http.MethodGet
	}
	path := check.Path
	if path == "" {
		path = "/"
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+check.Host+path, nil)
	if err != nil {
		return nil, err
	}
	req.Host = check.Host
	req.Header.Set("Accept-Encoding", "gzip")
	return req, nil
}

func (p *Prober) newClient(ip, host string, tracker *tcpRTTTracker) (*http.Client, *http.Transport) {
	dialer := &net.Dialer{
		Timeout:   p.opts.Timeout,
		KeepAlive: -1,
	}
	dialFn := p.buildDialFunc(ip, host, dialer, tracker)
	transport := &http.Transport{
		Proxy:       nil, // Explicitly bypass HTTP_PROXY/HTTPS_PROXY/ALL_PROXY.
		DialContext: dialFn,
		TLSClientConfig: &tls.Config{
			ServerName:         host,
			MinVersion:         tls.VersionTLS12,
			RootCAs:            p.opts.RootCAs,
			ClientSessionCache: p.tlsSessionCache,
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

func (p *Prober) buildDialFunc(
	ip, host string,
	dialer *net.Dialer,
	tracker *tcpRTTTracker,
) func(context.Context, string, string) (net.Conn, error) {
	if ip == "" && !p.opts.AllowNonPublic {
		perAttempt := min(p.opts.Timeout, 2*time.Second)
		safeDial := netutil.NewStrictDirectDialContext(
			func(ctx context.Context, _, h string) ([]netip.Addr, error) {
				return net.DefaultResolver.LookupNetIP(ctx, "ip4", h)
			},
			func(ctx context.Context, _, addr string) (net.Conn, error) {
				return tracker.dial(ctx, dialer, addr)
			},
			perAttempt,
		)
		return func(ctx context.Context, _, _ string) (net.Conn, error) {
			return safeDial(ctx, "tcp4", net.JoinHostPort(host, p.opts.Port))
		}
	}
	target := dialTarget(ip, host, p.opts.Port)
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		return p.dialDirectTarget(ctx, dialer, tracker, ip, host, target)
	}
}

func (p *Prober) dialDirectTarget(
	ctx context.Context,
	dialer *net.Dialer,
	tracker *tcpRTTTracker,
	ip, host, target string,
) (net.Conn, error) {
	if ip == "" {
		// Resolve IPv4 before timing the TCP connect so system-DNS mode excludes DNS latency.
		if addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host); err == nil && len(addrs) > 0 {
			target = net.JoinHostPort(addrs[0].String(), p.opts.Port)
		}
	}
	return tracker.dial(ctx, dialer, target)
}

// dialTarget returns the TCP address to dial: ip:port when ip is set, otherwise
// host:port so the system resolver picks the address.
func dialTarget(ip, host, port string) string {
	if ip == "" {
		return net.JoinHostPort(host, port)
	}
	return net.JoinHostPort(ip, port)
}
