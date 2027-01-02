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
	{Host: "scdn.co", Path: "/", Method: http.MethodGet, ExpectedCodes: []int{200, 403}},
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
	out := make([]DomainCheck, 0, len(src))
	return appendClonedChecks(out, src)
}

func appendClonedChecks(dst, src []DomainCheck) []DomainCheck {
	for _, d := range src {
		d.ExpectedCodes = slices.Clone(d.ExpectedCodes)
		dst = append(dst, d)
	}
	return dst
}

// DefaultDomainCount returns the number of checks in DefaultDomains without allocating.
func DefaultDomainCount(includeExtraCDN bool) int {
	if includeExtraCDN {
		return len(defaultDomainList) + len(extraCDNDomainList)
	}
	return len(defaultDomainList)
}

// DefaultDomains returns a copy of the 18 default Spotify domain checks,
// optionally appending ExtraCDNDomains when includeExtraCDN is true.
func DefaultDomains(includeExtraCDN bool) []DomainCheck {
	out := make([]DomainCheck, 0, DefaultDomainCount(includeExtraCDN))
	out = appendClonedChecks(out, defaultDomainList)
	if includeExtraCDN {
		out = appendClonedChecks(out, extraCDNDomainList)
	}
	return out
}

// ExtraCDNDomains returns a copy of the optional image CDN domain checks.
func ExtraCDNDomains() []DomainCheck {
	return cloneChecks(extraCDNDomainList)
}

// AllManagedHosts returns the unique hostnames managed by DefaultDomains, preserving order.
func AllManagedHosts(includeExtraCDN bool) []string {
	hosts := make([]string, 0, DefaultDomainCount(includeExtraCDN))
	for i := range defaultDomainList {
		hosts = append(hosts, defaultDomainList[i].Host)
	}
	if includeExtraCDN {
		for i := range extraCDNDomainList {
			hosts = append(hosts, extraCDNDomainList[i].Host)
		}
	}
	return hosts
}

// lightDomainList references matching entries from defaultDomainList with
// open.spotify.com guaranteed at index 0.
var lightDomainList = buildLightDomainList()

func buildLightDomainList() []DomainCheck {
	order := [...]string{"open.spotify.com", "api.spotify.com", "accounts.spotify.com", "misc.scdn.co"}
	out := make([]DomainCheck, 0, len(order))
	for _, host := range order {
		for _, d := range defaultDomainList {
			if d.Host == host {
				out = append(out, d)
				break
			}
		}
	}
	return out
}

var internetProbeURLList = []string{
	"https://ya.ru/",
	"https://www.microsoft.com/",
	"https://www.cloudflare.com/",
}

// Precomputed dotted lowercase suffixes enable zero-alloc zone matching.
var spotifyHostSuffixes = []string{".spotify.com", ".scdn.co", ".spotifycdn.com", ".spotifycdn.net"}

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
// Matching is ASCII case-insensitive without Unicode folding (rejecting characters
// such as U+212A Kelvin sign); surrounding spaces and a single trailing dot are
// ignored. Hosts that are empty, contain whitespace, separators or other characters
// outside RFC hostname syntax, or merely end with a zone name (evilspotify.com) are rejected.
func IsSpotifyHostname(host string) bool {
	h := strings.TrimSpace(host)
	h = strings.TrimSuffix(h, ".")
	if !validASCIIHostname(h) {
		return false
	}
	for _, suffix := range spotifyHostSuffixes {
		if len(h) == len(suffix)-1 && asciiEqualLower(h, suffix[1:]) {
			return true
		}
		if len(h) >= len(suffix) && asciiEqualLower(h[len(h)-len(suffix):], suffix) {
			return true
		}
	}
	return false
}

func validASCIIHostname(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	labelLen := 0
	for i := range len(h) {
		c := h[i]
		if c == '.' {
			if labelLen == 0 || h[i-1] == '-' {
				return false
			}
			labelLen = 0
			continue
		}
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '-' {
			return false
		}
		if labelLen == 0 && c == '-' {
			return false
		}
		labelLen++
		if labelLen > 63 {
			return false
		}
	}
	return labelLen > 0 && h[len(h)-1] != '-'
}

func asciiEqualLower(s, lower string) bool {
	if len(s) != len(lower) {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}
