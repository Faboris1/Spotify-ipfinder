package domains

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestDefaultDomains(t *testing.T) {
	got := DefaultDomains(false)
	if len(got) != 18 {
		t.Fatalf("DefaultDomains(false) len = %d; want 18", len(got))
	}

	byHost := make(map[string]DomainCheck, len(got))
	for _, d := range got {
		if _, dup := byHost[d.Host]; dup {
			t.Errorf("duplicate host in DefaultDomains: %s", d.Host)
		}
		byHost[d.Host] = d
		if d.Method == "" {
			t.Errorf("domain %s has empty Method", d.Host)
		}
		if d.Path == "" {
			t.Errorf("domain %s has empty Path", d.Host)
		}
		if len(d.ExpectedCodes) == 0 {
			t.Errorf("domain %s has empty ExpectedCodes", d.Host)
		}
	}

	expected := []struct {
		host     string
		path     string
		method   string
		codes    []int
		geoBlock bool
	}{
		{"spotify.com", "/", http.MethodGet, []int{301, 302, 303, 307, 308}, false},
		{"www.spotify.com", "/", http.MethodGet, []int{301, 302, 303, 307, 308}, false},
		{"api.spotify.com", "/v1/me", http.MethodGet, []int{401}, false},
		{"login5.spotify.com", "/", http.MethodGet, []int{404}, false},
		{"encore.scdn.co", "/", http.MethodGet, []int{200, 403}, false},
		{"gew1-spclient.spotify.com", "/metadata/4/track/3n3Ppam7vgaVa1iaRUc9Lp", http.MethodGet, []int{401}, false},
		{"spclient.wg.spotify.com", "/metadata/4/track/3n3Ppam7vgaVa1iaRUc9Lp", http.MethodGet, []int{401}, false},
		{"api-partner.spotify.com", "/pathfinder/v1/query", http.MethodGet, []int{401}, false},
		{"aet.spotify.com", "/", http.MethodGet, []int{404}, false},
		{"accounts.spotify.com", "/login", http.MethodGet, []int{200, 307}, true},
		{"open.spotify.com", "/", http.MethodGet, []int{200}, true},
		{"accounts.scdn.co", "/", http.MethodGet, []int{200, 403}, false},
		{"gew1-dealer.spotify.com", "/", http.MethodGet, []int{401}, false},
		{"www-growth.scdn.co", "/", http.MethodGet, []int{200, 403}, false},
		{"scdn.co", "/", http.MethodGet, []int{200, 403}, false},
		{"www.scdn.co", "/", http.MethodGet, []int{200, 403}, false},
		{"i.scdn.co", "/image/ab67616d00001e02ff9ca10b55ce82ae553c8228", http.MethodHead, []int{200}, false},
		{"misc.scdn.co", "/liked-songs/liked-songs-300.png", http.MethodHead, []int{200}, false},
	}

	for _, tt := range expected {
		t.Run(tt.host, func(t *testing.T) {
			d, ok := byHost[tt.host]
			if !ok {
				t.Fatalf("missing host %s", tt.host)
			}
			if d.Path != tt.path {
				t.Errorf("Path = %q; want %q", d.Path, tt.path)
			}
			if d.Method != tt.method {
				t.Errorf("Method = %q; want %q", d.Method, tt.method)
			}
			if !slices.Equal(d.ExpectedCodes, tt.codes) {
				t.Errorf("ExpectedCodes = %v; want %v", d.ExpectedCodes, tt.codes)
			}
			if d.CheckGeoBlock != tt.geoBlock {
				t.Errorf("CheckGeoBlock = %v; want %v", d.CheckGeoBlock, tt.geoBlock)
			}
		})
	}
}

func TestGeoBlockDomainsUseGET(t *testing.T) {
	for _, d := range DefaultDomains(true) {
		if d.CheckGeoBlock && d.Method != http.MethodGet {
			t.Errorf("geo-block domain %s uses method %q; want GET", d.Host, d.Method)
		}
	}
}

func TestExtraCDNDomains(t *testing.T) {
	extra := ExtraCDNDomains()
	wantHosts := []string{
		"seeded-session-images.scdn.co",
		"lineup-images.scdn.co",
		"thisis-images.scdn.co",
		"charts-images.scdn.co",
	}
	if len(extra) != len(wantHosts) {
		t.Fatalf("ExtraCDNDomains() len = %d; want %d", len(extra), len(wantHosts))
	}
	for i, d := range extra {
		if d.Host != wantHosts[i] {
			t.Errorf("[%d] Host = %q; want %q", i, d.Host, wantHosts[i])
		}
		if d.Path != "/" {
			t.Errorf("[%d] Path = %q; want /", i, d.Path)
		}
		if d.Method != http.MethodHead {
			t.Errorf("[%d] Method = %q; want HEAD", i, d.Method)
		}
		if !slices.Equal(d.ExpectedCodes, []int{200, 403}) {
			t.Errorf("[%d] ExpectedCodes = %v; want [200 403]", i, d.ExpectedCodes)
		}
	}

	withExtra := DefaultDomains(true)
	if len(withExtra) != 22 {
		t.Errorf("DefaultDomains(true) len = %d; want 22", len(withExtra))
	}
	if DefaultDomainCount(false) != 18 || DefaultDomainCount(true) != 22 {
		t.Errorf("DefaultDomainCount = (%d, %d); want (18, 22)", DefaultDomainCount(false), DefaultDomainCount(true))
	}
}

func TestReturnedSlicesAreCopies(t *testing.T) {
	first := DefaultDomains(false)
	first[0].Host = "mutated.example"
	first[0].ExpectedCodes[0] = 999

	second := DefaultDomains(false)
	if second[0].Host == "mutated.example" {
		t.Error("mutating DefaultDomains slice affected subsequent call")
	}
	if second[0].ExpectedCodes[0] == 999 {
		t.Error("mutating ExpectedCodes slice affected subsequent call")
	}
}

func TestAllManagedHosts(t *testing.T) {
	tests := []struct {
		name      string
		extraCDN  bool
		wantCount int
	}{
		{name: "default only", extraCDN: false, wantCount: 18},
		{name: "with extra cdn", extraCDN: true, wantCount: 22},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hosts := AllManagedHosts(tt.extraCDN)
			if len(hosts) != tt.wantCount {
				t.Fatalf("AllManagedHosts(%v) len = %d; want %d", tt.extraCDN, len(hosts), tt.wantCount)
			}
			seen := make(map[string]struct{}, len(hosts))
			for _, h := range hosts {
				if _, dup := seen[h]; dup {
					t.Errorf("duplicate host %q", h)
				}
				seen[h] = struct{}{}
			}
		})
	}
}

func isValidRFCHostname(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := range len(label) {
			c := label[i]
			isLower := c >= 'a' && c <= 'z'
			isDigit := c >= '0' && c <= '9'
			if !isLower && !isDigit && c != '-' {
				return false
			}
		}
	}
	return true
}

func TestAllManagedHostsValidRFC(t *testing.T) {
	for _, h := range AllManagedHosts(true) {
		if !isValidRFCHostname(h) {
			t.Errorf("host %q violates RFC hostname rules", h)
		}
	}
}

func TestLightCheckDomains(t *testing.T) {
	got := LightCheckDomains()
	want := []struct {
		host, path, method string
		codes              []int
		geo                bool
	}{
		{"open.spotify.com", "/", http.MethodGet, []int{200}, true},
		{"api.spotify.com", "/v1/me", http.MethodGet, []int{401}, false},
		{"accounts.spotify.com", "/login", http.MethodGet, []int{200, 307}, true},
		{"misc.scdn.co", "/liked-songs/liked-songs-300.png", http.MethodHead, []int{200}, false},
	}
	if len(got) != len(want) {
		t.Fatalf("len = %d; want %d", len(got), len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.Host != w.host || g.Path != w.path || g.Method != w.method || g.CheckGeoBlock != w.geo || !slices.Equal(g.ExpectedCodes, w.codes) {
			t.Errorf("[%d] = %+v; want %+v", i, g, w)
		}
	}

	got[0].Host = "mutated.example"
	got[2].ExpectedCodes[0] = 999
	again := LightCheckDomains()
	if again[0].Host != "open.spotify.com" || again[2].ExpectedCodes[0] != 200 {
		t.Error("mutating LightCheckDomains result affected subsequent call")
	}
}

func TestInternetProbeURLs(t *testing.T) {
	want := []string{"https://ya.ru/", "https://www.microsoft.com/", "https://www.cloudflare.com/"}
	got := InternetProbeURLs()
	if !slices.Equal(got, want) {
		t.Fatalf("InternetProbeURLs() = %v; want %v", got, want)
	}
	got[0] = "mutated"
	if InternetProbeURLs()[0] != want[0] {
		t.Error("mutating InternetProbeURLs result affected subsequent call")
	}
}

func TestIsSpotifyHostname(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		{"spotify.com", true},
		{"open.spotify.com", true},
		{"OPEN.Spotify.COM", true},
		{"  api.spotify.com  ", true},
		{"api.spotify.com.", true},
		{"scdn.co", true},
		{"i.scdn.co", true},
		{"spotifycdn.com", true},
		{"audio.spotifycdn.net", true},
		{"gew1-spclient.spotify.com", true},
		{"a.b.c.scdn.co", true},
		{"", false},
		{" ", false},
		{".", false},
		{"..", false},
		{"api.spotify.com..", false},
		{".spotify.com", false},
		{"evilspotify.com", false},
		{"notscdn.co", false},
		{"spotify.com.evil.com", false},
		{"spotify.org", false},
		{"open.spotify.com/", false},
		{"open.spotify.com/path", false},
		{"open.spotify.com\\x", false},
		{"open.spotify.com#frag", false},
		{"open.spotify.com:443", false},
		{"user@open.spotify.com", false},
		{"open spotify.com", false},
		{"open.spotify.com\n", true},
		{"op\ten.spotify.com", false},
		{"-bad.spotify.com", false},
		{"bad-.spotify.com", false},
		{"bad_host.spotify.com", false},
		{"_.scdn.co", false},
		{"exa$mple.spotify.com", false},
		{"пример.spotify.com", false},
		{"\u212a.spotify.com", false}, // Kelvin sign must NOT fold to ASCII 'k'
		{"OPEN.\u212a.spotify.com", false},
		{"\u017fpotify.com", false}, // Latin small letter long s must NOT fold to 's'
		{"open.spotify.com\u212a", false},
		{"SPOTIFY.COM.", true},
		{strings.Repeat("a", 64) + ".spotify.com", false},
		{strings.Repeat("a.", 130) + "spotify.com", false},
	}
	for _, tt := range tests {
		if got := IsSpotifyHostname(tt.host); got != tt.want {
			t.Errorf("IsSpotifyHostname(%q) = %v; want %v", tt.host, got, tt.want)
		}
	}
}
