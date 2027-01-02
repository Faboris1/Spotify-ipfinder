package sources

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

var (
	benchSourceIPsSink []string
	benchWireSink      []byte
	benchAddrsSink     []netip.Addr
)

func buildBenchDNSResponseA(host string, ip [4]byte) []byte {
	q, err := buildDNSQueryA(host)
	if err != nil {
		panic(err)
	}
	resp := make([]byte, len(q), len(q)+16)
	copy(resp, q)
	resp[2] = 0x81 // QR=1, RD=1
	resp[3] = 0x80 // RA=1, NOERROR
	binary.BigEndian.PutUint16(resp[6:8], 1)
	// Compression pointer to question name at offset 12.
	resp = append(resp, 0xc0, 0x0c)
	resp = append(resp, 0x00, dnsTypeA, 0x00, dnsClassIN)
	resp = append(resp, 0x00, 0x00, 0x01, 0x2c) // TTL 300s
	resp = append(resp, 0x00, 0x04)             // RDLEN 4
	resp = append(resp, ip[0], ip[1], ip[2], ip[3])
	return resp
}

func BenchmarkParseSpotifyCandidates(b *testing.B) {
	var sb strings.Builder
	sb.WriteString(utf8BOM)
	for i := range 4000 {
		switch {
		case i%40 == 0:
			fmt.Fprintf(&sb, "104.199.%d.%d open.spotify.com api.spotify.com\n", (i/40)%250, 1+(i*3)%250)
		case i%50 == 0:
			fmt.Fprintf(&sb, "35.186.%d.%d misc.scdn.co\n", (i/50)%250, 1+(i*7)%250)
		case i%10 == 0:
			sb.WriteString("# comment line skipping unrelated entry\n")
		default:
			fmt.Fprintf(&sb, "198.51.100.%d unrelated-service-%04d.example.net\n", 1+i%250, i)
		}
	}
	payload := sb.String()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ips, truncated, err := parseSpotifyCandidates(strings.NewReader(payload))
		if err != nil || truncated {
			b.Fatalf("parseSpotifyCandidates err=%v truncated=%v", err, truncated)
		}
		benchSourceIPsSink = ips
	}
}

func BenchmarkBuildDNSQueryA(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		wire, err := buildDNSQueryA("open.spotify.com")
		if err != nil {
			b.Fatalf("buildDNSQueryA: %v", err)
		}
		benchWireSink = wire
	}
}

func BenchmarkParseDNSResponseA(b *testing.B) {
	wire := buildBenchDNSResponseA("open.spotify.com", [4]byte{104, 199, 65, 12})

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		addrs, err := parseDNSResponseA(wire)
		if err != nil {
			b.Fatalf("parseDNSResponseA: %v", err)
		}
		benchAddrsSink = addrs
	}
}

func BenchmarkFetchSmartCandidatesLocal(b *testing.B) {
	apiWire := buildBenchDNSResponseA(spotifyAPIHost, [4]byte{104, 199, 65, 12})
	openWire := buildBenchDNSResponseA(spotifyOpenHost, [4]byte{104, 199, 65, 13})
	apiQuery, err := buildDNSQueryA(spotifyAPIHost)
	if err != nil {
		b.Fatalf("buildDNSQueryA: %v", err)
	}
	apiParam := base64.RawURLEncoding.EncodeToString(apiQuery)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/baseline":
			w.Header().Set("Content-Type", dohJSONContentType)
			_, _ = w.Write([]byte(`{"Status":0,"Answer":[{"type":1,"data":"35.186.224.25"}]}`))
		case "/smart":
			w.Header().Set("Content-Type", dohWireContentType)
			if r.URL.Query().Get("dns") == apiParam {
				_, _ = w.Write(apiWire)
				return
			}
			_, _ = w.Write(openWire)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	origSmart := smartDNSURLs
	origDirect := directDNSURLs
	origPool := dnsPoolHosts
	origLookup := defaultLookup4
	smartDNSURLs = []string{srv.URL + "/smart"}
	directDNSURLs = []string{srv.URL + "/baseline"}
	dnsPoolHosts = []string{"eu.geohide.ru"}
	defaultLookup4 = func(_ context.Context, _, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("104.199.65.14")}, nil
	}
	smartBreakerMu.Lock()
	clear(smartBreakers)
	smartBreakerMu.Unlock()
	defer func() {
		smartDNSURLs = origSmart
		directDNSURLs = origDirect
		dnsPoolHosts = origPool
		defaultLookup4 = origLookup
		smartBreakerMu.Lock()
		clear(smartBreakers)
		smartBreakerMu.Unlock()
	}()

	client := srv.Client()
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ips, _ := FetchSmartCandidates(ctx, client)
		if len(ips) == 0 {
			b.Fatal("expected smart candidates")
		}
		benchSourceIPsSink = ips
	}
}
