package probe

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
)

func newBenchTLSServer(b *testing.B, dnsNames []string, handler http.HandlerFunc) (*httptest.Server, *x509.CertPool, string) {
	b.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: dnsNames[0]},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              dnsNames,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		b.Fatalf("CreateCertificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		b.Fatalf("ParseCertificate: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)

	srv := httptest.NewUnstartedServer(handler)
	srv.EnableHTTP2 = false
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}},
	}
	srv.StartTLS()
	port := strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)
	return srv, pool, port
}

func makeBenchGzipBody(b *testing.B, size int) []byte {
	b.Helper()
	raw := bytes.Repeat([]byte("<html><body>Spotify web player content ok </body></html>\n"), size/57+1)
	if len(raw) > size {
		raw = raw[:size]
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		b.Fatalf("gzip write: %v", err)
	}
	if err := gw.Close(); err != nil {
		b.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func benchLoopbackAliases(b *testing.B, primary *httptest.Server, port string, count int) []string {
	b.Helper()
	ips := make([]string, 0, count)
	ips = append(ips, "127.0.0.1")
	for i := 2; i <= count; i++ {
		aliasIP := fmt.Sprintf("127.0.0.%d", i)
		ln, err := net.Listen("tcp4", net.JoinHostPort(aliasIP, port))
		if err != nil {
			b.Fatalf("listen %s:%s: %v", aliasIP, port, err)
		}
		s := httptest.NewUnstartedServer(primary.Config.Handler)
		s.Listener = ln
		s.TLS = primary.TLS
		s.StartTLS()
		b.Cleanup(s.Close)
		ips = append(ips, aliasIP)
	}
	return ips
}

func BenchmarkCheckStage1Loopback(b *testing.B) {
	gz := makeBenchGzipBody(b, 8<<10)
	srv, pool, port := newBenchTLSServer(b, []string{"open.spotify.com"}, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(gz)
	})
	defer srv.Close()

	p := New(Options{
		Concurrency:    16,
		Timeout:        2 * time.Second,
		LatencyProbes:  3,
		Port:           port,
		RootCAs:        pool,
		AllowNonPublic: true,
	})
	ips := benchLoopbackAliases(b, srv, port, 16)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		alive, err := p.CheckStage1(ctx, ips)
		if err != nil {
			b.Fatalf("CheckStage1: %v", err)
		}
		if len(alive) != len(ips) {
			b.Fatalf("got %d alive, want %d", len(alive), len(ips))
		}
	}
}

func BenchmarkFullCheckLoopback(b *testing.B) {
	checks := domains.DefaultDomains(false)[:12]
	dnsNames := make([]string, len(checks))
	statusByHost := make(map[string]int, len(checks))
	for i, c := range checks {
		dnsNames[i] = c.Host
		statusByHost[c.Host] = c.ExpectedCodes[0]
	}
	gz := makeBenchGzipBody(b, 8<<10)
	srv, pool, port := newBenchTLSServer(b, dnsNames, func(w http.ResponseWriter, r *http.Request) {
		code := statusByHost[r.Host]
		if code == 0 {
			code = http.StatusOK
		}
		if r.Host == "open.spotify.com" || r.Host == "accounts.spotify.com" {
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(code)
			_, _ = w.Write(gz)
			return
		}
		w.WriteHeader(code)
	})
	defer srv.Close()

	p := New(Options{
		Concurrency:    16,
		Timeout:        2 * time.Second,
		LatencyProbes:  3,
		Port:           port,
		RootCAs:        pool,
		AllowNonPublic: true,
	})
	ips := benchLoopbackAliases(b, srv, port, 4)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		results, err := p.FullCheck(ctx, ips, checks)
		if err != nil {
			b.Fatalf("FullCheck: %v", err)
		}
		if len(results) != len(ips) {
			b.Fatalf("got %d results, want %d", len(results), len(ips))
		}
	}
}

func BenchmarkLightCheckLoopback(b *testing.B) {
	checks := domains.LightCheckDomains()
	dnsNames := make([]string, len(checks))
	statusByHost := make(map[string]int, len(checks))
	for i, c := range checks {
		dnsNames[i] = c.Host
		statusByHost[c.Host] = c.ExpectedCodes[0]
	}
	gz := makeBenchGzipBody(b, 4<<10)
	srv, pool, port := newBenchTLSServer(b, dnsNames, func(w http.ResponseWriter, r *http.Request) {
		code := statusByHost[r.Host]
		if code == 0 {
			code = http.StatusOK
		}
		if r.Host == "open.spotify.com" || r.Host == "accounts.spotify.com" {
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(code)
			_, _ = w.Write(gz)
			return
		}
		w.WriteHeader(code)
	})
	defer srv.Close()

	p := New(Options{
		Concurrency:    4,
		Timeout:        2 * time.Second,
		Port:           port,
		RootCAs:        pool,
		AllowNonPublic: true,
	})
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ok, _ := p.LightCheckWithOverrides(ctx, "127.0.0.1", checks, nil)
		if !ok {
			b.Fatal("expected light check ok")
		}
	}
}

func BenchmarkReadGeoBlockBodyIntoGzip(b *testing.B) {
	gz := makeBenchGzipBody(b, 32<<10)
	buf := make([]byte, maxGeoBlockBodyBytes)
	header := http.Header{"Content-Encoding": []string{"gzip"}}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		resp := &http.Response{
			Header: header,
			Body:   &bytesReadCloser{r: bytes.NewReader(gz)},
		}
		n, err := readGeoBlockBodyInto(resp, buf)
		if err != nil {
			b.Fatalf("readGeoBlockBodyInto: %v", err)
		}
		if n == 0 {
			b.Fatal("expected non-empty body")
		}
	}
}

type bytesReadCloser struct{ r *bytes.Reader }

func (rc *bytesReadCloser) Read(p []byte) (int, error) { return rc.r.Read(p) }
func (rc *bytesReadCloser) Close() error               { return nil }

func BenchmarkIsGeoBlocked(b *testing.B) {
	body := []byte(strings.Repeat("<html><div>Spotify track preview and album metadata payload</div></html>\n", 900))
	if len(body) > maxGeoBlockBodyBytes {
		body = body[:maxGeoBlockBodyBytes]
	}

	b.Run("clean_64k", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			if isGeoBlocked("https://open.spotify.com/intl-en/", body) {
				b.Fatal("unexpected geoblock")
			}
		}
	})
	b.Run("blocked_location", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			if !isGeoBlocked("https://open.spotify.com/unavailable", body[:128]) {
				b.Fatal("expected geoblock")
			}
		}
	})
}

func BenchmarkSortResults(b *testing.B) {
	base := make([]IPResult, 200)
	for i := range base {
		base[i] = IPResult{
			IP:            fmt.Sprintf("45.%d.%d.%d", 1+(i%200), (i*3)%256, 1+(i*17)%250),
			PassedCount:   i % 19,
			TotalDomains:  18,
			Latency:       time.Duration(5+(i*11)%250) * time.Millisecond,
			LatencyFailed: i%17 == 0,
		}
	}
	work := make([]IPResult, len(base))

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		copy(work, base)
		SortResults(work)
	}
}
