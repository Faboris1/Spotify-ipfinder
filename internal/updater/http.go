package updater

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/netutil"
)

const (
	dialPerAttemptTimeout = 4 * time.Second
	maxDrainBytes         = 4 << 10
)

var (
	allowedAPIRedirectHosts = map[string]struct{}{
		"api.github.com": {},
		"github.com":     {},
	}
	allowedRedirectHosts = map[string]struct{}{
		"github.com":                           {},
		"objects.githubusercontent.com":        {},
		"release-assets.githubusercontent.com": {},
	}
	checkSafeAPIRedirect  = netutil.CheckRedirect(allowedAPIRedirectHosts, maxRedirects)
	checkDownloadRedirect = netutil.CheckRedirect(allowedRedirectHosts, maxRedirects)
)

func newSafeClient(timeout time.Duration, checkRedirect func(*http.Request, []*http.Request) error) (*http.Client, *http.Transport) {
	return newSafeClientWith(timeout, -1, 30*time.Second, 0, checkRedirect)
}

func newPersistentSafeClient(timeout time.Duration, checkRedirect func(*http.Request, []*http.Request) error) (*http.Client, *http.Transport) {
	return newSafeClientWith(timeout, 30*time.Second, 90*time.Second, 4, checkRedirect)
}

func newSafeClientWith(timeout, keepAlive, idleTimeout time.Duration, maxIdlePerHost int, checkRedirect func(*http.Request, []*http.Request) error) (*http.Client, *http.Transport) {
	dialer := &net.Dialer{Timeout: dialPerAttemptTimeout, KeepAlive: keepAlive}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           netutil.NewSafeDialContext(net.DefaultResolver.LookupNetIP, dialer.DialContext, dialPerAttemptTimeout),
		ForceAttemptHTTP2:     true,
		MaxIdleConnsPerHost:   maxIdlePerHost,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   apiTimeout,
		ResponseHeaderTimeout: apiTimeout,
		IdleConnTimeout:       idleTimeout,
	}
	return &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: checkRedirect}, tr
}

func noRedirectClient(base *http.Client) *http.Client {
	var cloned http.Client
	if base != nil {
		cloned = *base
	}
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cloned
}

func drainBody(r io.Reader) {
	if r != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(r, maxDrainBytes))
	}
}
