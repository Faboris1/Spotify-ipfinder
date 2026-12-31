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
	dialer := &net.Dialer{Timeout: dialPerAttemptTimeout, KeepAlive: -1}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           netutil.NewSafeDialContext(net.DefaultResolver.LookupNetIP, dialer.DialContext, dialPerAttemptTimeout),
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   apiTimeout,
		ResponseHeaderTimeout: apiTimeout,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: checkRedirect}, tr
}

func drainBody(r io.Reader) {
	if r != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(r, maxDrainBytes))
	}
}
