package iputil

import (
	"fmt"
	"net/netip"
	"strings"
	"testing"
)

var (
	benchPublicSink bool
	benchIPsSink    []string
)

func BenchmarkIsPublicIPv4(b *testing.B) {
	addrs := []netip.Addr{
		netip.MustParseAddr("1.1.1.1"),
		netip.MustParseAddr("8.8.8.8"),
		netip.MustParseAddr("10.0.0.1"),
		netip.MustParseAddr("100.64.0.1"),
		netip.MustParseAddr("127.0.0.1"),
		netip.MustParseAddr("172.16.5.4"),
		netip.MustParseAddr("192.168.1.1"),
		netip.MustParseAddr("198.51.100.42"),
		netip.MustParseAddr("203.0.113.10"),
		netip.MustParseAddr("104.199.65.12"),
		netip.MustParseAddr("35.186.224.25"),
		netip.MustParseAddr("224.0.0.1"),
		netip.MustParseAddr("240.0.0.1"),
		netip.MustParseAddr("::ffff:8.8.8.8"),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		for _, addr := range addrs {
			benchPublicSink = IsPublicIPv4(addr)
		}
	}
}

func BenchmarkParseIPv4CandidatesErr(b *testing.B) {
	var sb strings.Builder
	sb.WriteString(utf8BOM)
	for i := range 2000 {
		if i%5 == 0 {
			sb.WriteString("# comment line for candidate list\n")
			continue
		}
		if i%7 == 0 {
			fmt.Fprintf(&sb, "192.168.%d.%d # private\n", i%256, (i*3)%256)
			continue
		}
		fmt.Fprintf(&sb, "45.%d.%d.%d # candidate\n", 1+(i%200), (i*7)%256, 1+(i*13)%250)
	}
	payload := sb.String()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ips, err := ParseIPv4CandidatesErr(strings.NewReader(payload))
		if err != nil {
			b.Fatalf("ParseIPv4CandidatesErr: %v", err)
		}
		benchIPsSink = ips
	}
}
