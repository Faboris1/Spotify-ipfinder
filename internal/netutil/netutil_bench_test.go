package netutil

import (
	"net/netip"
	"net/url"
	"testing"
)

var (
	benchAddrPublicSink bool
	benchOrderedSink    []netip.Addr
	benchErrSink        error
)

func BenchmarkIsPublicAddr(b *testing.B) {
	addrs := []netip.Addr{
		netip.MustParseAddr("1.1.1.1"),
		netip.MustParseAddr("10.0.0.1"),
		netip.MustParseAddr("192.168.1.10"),
		netip.MustParseAddr("104.199.65.12"),
		netip.MustParseAddr("2606:4700:4700::1111"),
		netip.MustParseAddr("2001:db8::1"),
		netip.MustParseAddr("2002:c000:0201::1"),
		netip.MustParseAddr("fe80::1"),
		netip.MustParseAddr("fc00::1"),
		netip.MustParseAddr("::ffff:104.199.65.12"),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		for _, addr := range addrs {
			benchAddrPublicSink = IsPublicAddr(addr)
		}
	}
}

func BenchmarkOrderIPv4First(b *testing.B) {
	mixed := []netip.Addr{
		netip.MustParseAddr("2606:4700::1"),
		netip.MustParseAddr("104.199.65.12"),
		netip.MustParseAddr("2606:4700::2"),
		netip.MustParseAddr("35.186.224.25"),
		netip.MustParseAddr("1.1.1.1"),
	}
	ipv4Only := []netip.Addr{
		netip.MustParseAddr("104.199.65.12"),
		netip.MustParseAddr("35.186.224.25"),
		netip.MustParseAddr("1.1.1.1"),
	}
	b.Run("mixed", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			benchOrderedSink = orderIPv4First(mixed)
		}
	})
	b.Run("ipv4_only", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			benchOrderedSink = orderIPv4First(ipv4Only)
		}
	})
}

func BenchmarkValidateRedirectURL(b *testing.B) {
	u, err := url.Parse("https://objects.githubusercontent.com/releases/download/v2.3.9/Spotify-ipfinder.exe")
	if err != nil {
		b.Fatalf("url.Parse: %v", err)
	}
	allowed := map[string]struct{}{
		"github.com":                    {},
		"objects.githubusercontent.com": {},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		benchErrSink = validateRedirectURL(u, allowed)
	}
}
