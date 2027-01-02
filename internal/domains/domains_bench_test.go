package domains

import "testing"

var (
	benchBoolSink   bool
	benchHostsSink  []string
	benchChecksSink []DomainCheck
)

func BenchmarkIsSpotifyHostname(b *testing.B) {
	hosts := []string{
		"open.spotify.com",
		"api.spotify.com",
		"misc.scdn.co",
		"gew1-spclient.spotify.com",
		"cdn.spotifycdn.com",
		"OPEN.SPOTIFY.COM.",
		"evilspotify.com",
		"ads.doubleclick.net",
		"www.google.com",
		"not-spotify.example.org",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		for _, h := range hosts {
			benchBoolSink = IsSpotifyHostname(h)
		}
	}
}

func BenchmarkAllManagedHosts(b *testing.B) {
	b.Run("default", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			benchHostsSink = AllManagedHosts(false)
		}
	})
	b.Run("extra_cdn", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			benchHostsSink = AllManagedHosts(true)
		}
	})
}

func BenchmarkDefaultDomains(b *testing.B) {
	b.Run("default", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			benchChecksSink = DefaultDomains(false)
		}
	})
	b.Run("extra_cdn", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			benchChecksSink = DefaultDomains(true)
		}
	})
}

func BenchmarkMergeRegionalChecks(b *testing.B) {
	base := DefaultDomains(true)
	regional := []DomainCheck{
		{Host: "gew1-spclient.spotify.com", Path: spclientProbePath, Method: "GET", ExpectedCodes: []int{401}},
		{Host: "use1-spclient.spotify.com", Path: spclientProbePath, Method: "GET", ExpectedCodes: []int{401}},
		{Host: "gue1-dealer.spotify.com", Path: "/", Method: "GET", ExpectedCodes: []int{401}},
		{Host: "gae2-dealer.g2.spotify.com", Path: "/", Method: "GET", ExpectedCodes: []int{401}},
	}
	b.Run("empty_regional", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			benchChecksSink = MergeRegionalChecks(base, nil)
		}
	})
	b.Run("with_regional", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			benchChecksSink = MergeRegionalChecks(base, regional)
		}
	})
}
