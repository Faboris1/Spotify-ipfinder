package sources

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDefaultURLs(t *testing.T) {
	want := []string{
		"https://raw.githubusercontent.com/ImMALWARE/dns.malw.link/master/hosts",
		"https://raw.githubusercontent.com/Internet-Helper/GeoHideDNS/main/hosts/hosts",
		"https://raw.githubusercontent.com/Internet-Helper/GeoHideDNS/main/hosts/eu/hosts",
		"https://raw.githubusercontent.com/Internet-Helper/GeoHideDNS/main/hosts/us/hosts",
		"https://raw.githubusercontent.com/StressOzz/Zapret-Manager/main/files/GeoHide_hosts_EU",
		"https://raw.githubusercontent.com/StressOzz/Zapret-Manager/main/files/GeoHide_hosts_RU",
		"https://raw.githubusercontent.com/StressOzz/Zapret-Manager/main/files/GeoHide_hosts_US",
	}

	got := DefaultURLs()
	if !slices.Equal(got, want) {
		t.Errorf("DefaultURLs() = %v; want %v", got, want)
	}

	got[0] = "mutated"
	if DefaultURLs()[0] == "mutated" {
		t.Error("mutating DefaultURLs() affected subsequent call")
	}
}

func TestFetchOnlineIPs(t *testing.T) {
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`
# Spotify list
1.1.1.1 open.spotify.com
8.8.8.8	i.scdn.co
9.9.9.9 audio-ak.spotifycdn.com
4.4.4.4 example.com # open.spotify.com in comment must be ignored
127.0.0.1 api.spotify.com
10.0.0.2 SPOTIFY.COM
::1 open.spotify.com
# 2.2.2.2 open.spotify.com
`))
	}))
	defer srv1.Close()

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("8.8.8.8 api.spotify.com\n35.186.224.25\tOPEN.SPOTIFY.COM # inline\n"))
	}))
	defer srv2.Close()

	srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srvErr.Close()

	t.Run("merges deduplicates filters comments and returns partial warnings", func(t *testing.T) {
		urls := []string{srv1.URL, srvErr.URL, srv2.URL}
		ips, warnings := FetchOnlineIPs(context.Background(), urls, srv1.Client(), 2)

		wantIPs := []string{"1.1.1.1", "8.8.8.8", "9.9.9.9", "35.186.224.25"}
		if !slices.Equal(ips, wantIPs) {
			t.Errorf("ips = %v; want %v", ips, wantIPs)
		}
		if len(warnings) != 1 {
			t.Fatalf("warnings len = %d (%v); want 1", len(warnings), warnings)
		}
	})

	t.Run("caps response body size at 5MB", func(t *testing.T) {
		bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("1.0.0.1 open.spotify.com\n"))
			// Write > 5 MB of padding followed by a sentinel IP that should be truncated away.
			chunk := strings.Repeat("# padding\n", 1024)
			for range 600 {
				_, _ = w.Write([]byte(chunk))
			}
			_, _ = w.Write([]byte("42.42.42.42 open.spotify.com\n"))
		}))
		defer bigSrv.Close()

		ips, warnings := FetchOnlineIPs(context.Background(), []string{bigSrv.URL}, bigSrv.Client(), 1)
		if len(warnings) != 0 {
			t.Errorf("unexpected warnings: %v", warnings)
		}
		if !slices.Equal(ips, []string{"1.0.0.1"}) {
			t.Errorf("ips = %v; want [1.0.0.1] (body after 5MB should be truncated)", ips)
		}
	})

	t.Run("respects context cancellation", func(t *testing.T) {
		slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(3 * time.Second):
				_, _ = w.Write([]byte("1.1.1.1 open.spotify.com\n"))
			case <-r.Context().Done():
			}
		}))
		defer slowSrv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		ips, warnings := FetchOnlineIPs(ctx, []string{slowSrv.URL}, slowSrv.Client(), 0)
		if len(ips) != 0 {
			t.Errorf("expected no ips on cancelled ctx, got %v", ips)
		}
		if len(warnings) != 1 {
			t.Errorf("expected 1 warning on cancelled ctx, got %v", warnings)
		}
	})

	t.Run("empty urls and nil client", func(t *testing.T) {
		ips, warnings := FetchOnlineIPs(context.Background(), nil, nil, 0)
		if len(ips) != 0 || len(warnings) != 0 {
			t.Errorf("got ips=%v warnings=%v; want empty", ips, warnings)
		}
	})

	t.Run("unreachable url with nil client produces warning", func(t *testing.T) {
		ips, warnings := FetchOnlineIPs(context.Background(), []string{"://bad-url"}, nil, 1)
		if len(ips) != 0 {
			t.Errorf("got ips=%v; want empty", ips)
		}
		if len(warnings) != 1 {
			t.Errorf("got warnings=%v; want 1 warning", warnings)
		}
	})

	t.Run("body read error produces warning instead of truncated data", func(t *testing.T) {
		readErr := errors.New("connection reset mid-body")
		client := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       &failingBody{prefix: []byte("1.1.1.1 open.spotify.com\n"), err: readErr},
					Header:     make(http.Header),
				}, nil
			}),
		}

		ips, warnings := FetchOnlineIPs(context.Background(), []string{"https://example.test/hosts"}, client, 1)
		if len(ips) != 0 {
			t.Errorf("got ips=%v; want empty when body read fails", ips)
		}
		if len(warnings) != 1 {
			t.Fatalf("got warnings=%v; want 1 warning", warnings)
		}
		if !strings.Contains(warnings[0], "read response body") || !strings.Contains(warnings[0], readErr.Error()) {
			t.Errorf("warning = %q; want mention of 'read response body' and %q", warnings[0], readErr.Error())
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type failingBody struct {
	prefix []byte
	sent   bool
	err    error
}

func (b *failingBody) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		n := copy(p, b.prefix)
		return n, nil
	}
	return 0, b.err
}

func (b *failingBody) Close() error {
	return nil
}

var _ io.ReadCloser = (*failingBody)(nil)
