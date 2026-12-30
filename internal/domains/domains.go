// Package domains defines the Spotify and CDN endpoints verified by the prober.
package domains

import (
	"net/http"
	"slices"
	"strings"
)

// DomainCheck describes a single HTTP(S) health probe against a Spotify or CDN host.
type DomainCheck struct {
	Host          string
	Path          string
	Method        string
	ExpectedCodes []int
	CheckGeoBlock bool
	Optional      bool
}

var defaultDomainList = []DomainCheck{
	{Host: "spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{301, 302, 303, 307, 308}},
	{Host: "www.spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{301, 302, 303, 307, 308}},
	{Host: "api.spotify.com", Path: "/v1/me", Method: http.MethodGet, ExpectedCodes: []int{401}},
	{Host: "login5.spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{404}},
	{Host: "encore.scdn.co", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200, 403}},
	{Host: "gew1-spclient.spotify.com", Path: "/metadata/4/track/3n3Ppam7vgaVa1iaRUc9Lp", Method: http.MethodGet, ExpectedCodes: []int{401}},
	{Host: "spclient.wg.spotify.com", Path: "/metadata/4/track/3n3Ppam7vgaVa1iaRUc9Lp", Method: http.MethodGet, ExpectedCodes: []int{401}},
	{Host: "api-partner.spotify.com", Path: "/pathfinder/v1/query", Method: http.MethodGet, ExpectedCodes: []int{401}},
	{Host: "aet.spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{404}},
	{Host: "accounts.spotify.com", Path: "/login", Method: http.MethodGet, ExpectedCodes: []int{200, 307}, CheckGeoBlock: true},
	{Host: "open.spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200}, CheckGeoBlock: true},
	{Host: "accounts.scdn.co", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200, 403}},
	{Host: "gew1-dealer.spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{401}},
	{Host: "www-growth.scdn.co", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200, 403}},
	{Host: "scdn.co", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200, 403}, Optional: true},
	{Host: "www.scdn.co", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200, 403}},
	{Host: "i.scdn.co", Path: "/image/ab67616d00001e02ff9ca10b55ce82ae553c8228", Method: http.MethodHead, ExpectedCodes: []int{200}},
	{Host: "misc.scdn.co", Path: "/liked-songs/liked-songs-300.png", Method: http.MethodHead, ExpectedCodes: []int{200}},
}

var extraCDNDomainList = []DomainCheck{
	{Host: "seeded-session-images.scdn.co", Path: "/", Method: http.MethodHead, ExpectedCodes: []int{200, 403}},
	{Host: "lineup-images.scdn.co", Path: "/", Method: http.MethodHead, ExpectedCodes: []int{200, 403}},
	{Host: "thisis-images.scdn.co", Path: "/", Method: http.MethodHead, ExpectedCodes: []int{200, 403}},
	{Host: "charts-images.scdn.co", Path: "/", Method: http.MethodHead, ExpectedCodes: []int{200, 403}},
}

func cloneChecks(src []DomainCheck) []DomainCheck {
	out := make([]DomainCheck, len(src))
	for i, d := range src {
		d.ExpectedCodes = slices.Clone(d.ExpectedCodes)
		out[i] = d
	}
	return out
}

// DefaultDomains returns a copy of the 18 default Spotify domain checks,
// optionally appending ExtraCDNDomains when includeExtraCDN is true.
func DefaultDomains(includeExtraCDN bool) []DomainCheck {
	out := cloneChecks(defaultDomainList)
	if includeExtraCDN {
		out = append(out, ExtraCDNDomains()...)
	}
	return out
}

// ExtraCDNDomains returns a copy of the optional image CDN domain checks.
func ExtraCDNDomains() []DomainCheck {
	return cloneChecks(extraCDNDomainList)
}

// AllManagedHosts returns the unique hostnames managed by DefaultDomains, preserving order.
func AllManagedHosts(includeExtraCDN bool) []string {
	checks := DefaultDomains(includeExtraCDN)
	seen := make(map[string]struct{}, len(checks))
	hosts := make([]string, 0, len(checks))
	for _, c := range checks {
		if _, exists := seen[c.Host]; exists {
			continue
		}
		seen[c.Host] = struct{}{}
		hosts = append(hosts, c.Host)
	}
	return hosts
}

var lightDomainList = []DomainCheck{
	{Host: "open.spotify.com", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200}, CheckGeoBlock: true},
	{Host: "api.spotify.com", Path: "/v1/me", Method: http.MethodGet, ExpectedCodes: []int{401}},
	{Host: "accounts.spotify.com", Path: "/login", Method: http.MethodGet, ExpectedCodes: []int{200, 307}, CheckGeoBlock: true},
	{Host: "misc.scdn.co", Path: "/liked-songs/liked-songs-300.png", Method: http.MethodHead, ExpectedCodes: []int{200}},
}

var internetProbeURLList = []string{
	"https://ya.ru/",
	"https://www.microsoft.com/",
	"https://www.cloudflare.com/",
}

var spotifyHostSuffixes = []string{"spotify.com", "scdn.co", "spotifycdn.com", "spotifycdn.net"}

// LightCheckDomains returns a copy of the four lightweight checks used by the watchdog.
func LightCheckDomains() []DomainCheck {
	return cloneChecks(lightDomainList)
}

// InternetProbeURLs returns a copy of the neutral URLs used to detect general internet connectivity.
func InternetProbeURLs() []string {
	return slices.Clone(internetProbeURLList)
}

// IsSpotifyHostname reports whether host is a Spotify-owned hostname: one of the
// spotify.com, scdn.co, spotifycdn.com or spotifycdn.net zones or a subdomain of them.
// Matching is case-insensitive; surrounding spaces and a single trailing dot are
// ignored. Hosts that are empty, contain whitespace, separators or other characters
// outside RFC hostname syntax, or merely end with a zone name (evilspotify.com) are rejected.
func IsSpotifyHostname(host string) bool {
	h := strings.TrimSpace(host)
	h = strings.TrimSuffix(h, ".")
	h = strings.ToLower(h)
	if !validHostnameSyntax(h) {
		return false
	}
	for _, zone := range spotifyHostSuffixes {
		if h == zone || strings.HasSuffix(h, "."+zone) {
			return true
		}
	}
	return false
}

func validHostnameSyntax(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	for label := range strings.SplitSeq(h, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := range len(label) {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
				return false
			}
		}
	}
	return true
}
