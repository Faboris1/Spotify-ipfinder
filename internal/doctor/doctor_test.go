package doctor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
)

func releaseJSONWithAsset(tag, htmlURL string) string {
	sum := sha256.Sum256([]byte("release-" + tag))
	hexSum := hex.EncodeToString(sum[:])
	return fmt.Sprintf(
		`{"tag_name":%q,"html_url":%q,"assets":[{"name":"Spotify-ipfinder.exe","state":"uploaded","size":1024,"digest":"sha256:%s","browser_download_url":"https://github.com/Faboris1/Spotify-ipfinder/releases/download/%s/Spotify-ipfinder.exe"}]}`,
		tag, htmlURL, hexSum, tag,
	)
}

func TestCompareSemver(t *testing.T) {
	tests := []struct {
		cur  string
		lat  string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"v1.2.3", "1.2.3", 0},
		{"V1.2.3+build.1", "v1.2.3+build.2", 0},
		{"1.1.0", "v2.0.0", -1},
		{"2.0.0", "1.9.9", 1},
		{"1.2.0", "1.3.0", -1},
		{"1.3.0", "1.2.9", 1},
		{"1.2.3", "1.2.4", -1},
		{"1.2.4", "1.2.3", 1},
		{"2.0.0-alpha", "2.0.0", -1},
		{"2.0.0", "2.0.0-alpha", 1},
		{"2.0.0-alpha.1", "2.0.0-alpha.2", -1},
		{"2.0.0-alpha.2", "2.0.0-alpha.10", -1},
		{"2.0.0-alpha.1", "2.0.0-beta.1", -1},
		{"2.0.0-beta.1", "2.0.0-alpha.1", 1},
		{"2.0.0-1", "2.0.0-alpha", -1},
		{"2.0.0-alpha", "2.0.0-1", 1},
		{"2.0.0-alpha", "2.0.0-alpha.1", -1},
		{"2.0.0-alpha.1", "2.0.0-alpha", 1},
		{"2.0.0-rc.1", "2.0.0-rc.1", 0},
		{"2.0.0-", "2.0.0", 0},
		{"2.0.0-alpha$bad", "2.0.0", 0},
		{"", "2.0.0", 0},
		{"dev", "2.0.0", 0},
		{"1.2", "1.2.0", 0},
		{"1.2.a", "1.2.0", 0},
		{"1..3", "1.2.3", 0},
		{"9999999999999999999999999999.0.0", "1.0.0", 0},
	}
	for _, tc := range tests {
		if got := CompareSemver(tc.cur, tc.lat); got != tc.want {
			t.Errorf("CompareSemver(%q, %q) = %d, want %d", tc.cur, tc.lat, got, tc.want)
		}
	}

	maj, min, pat, pre, ok := ParseSemver("v2.1.3-beta.1+build.9")
	if !ok || maj != 2 || min != 1 || pat != 3 || pre != "beta.1" {
		t.Fatalf("ParseSemver = (%d,%d,%d,%q,%v)", maj, min, pat, pre, ok)
	}
	if _, _, _, _, ok := ParseSemver("v2.1.3-bad_char"); ok {
		t.Fatal("expected ParseSemver to reject invalid prerelease chars")
	}
}

func TestCheckLatestRelease(t *testing.T) {
	t.Run("update available and headers", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("method = %s, want GET", r.Method)
			}
			if got := r.Header.Get("Accept"); got != "application/vnd.github+json" {
				t.Errorf("Accept = %q", got)
			}
			if got := r.Header.Get("User-Agent"); got != "Spotify-ipfinder" {
				t.Errorf("User-Agent = %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(releaseJSONWithAsset("v2.0.0", "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.0.0")))
		}))
		defer srv.Close()

		info, avail, err := CheckLatestRelease(context.Background(), srv.Client(), srv.URL, "1.1.0")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !avail || info.TagName != "v2.0.0" {
			t.Fatalf("got info=%+v avail=%v, want v2.0.0 available=true", info, avail)
		}
	})

	t.Run("already up to date", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"tag_name":"v2.0.0","html_url":"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.0.0"}`))
		}))
		defer srv.Close()

		_, avail, err := CheckLatestRelease(context.Background(), srv.Client(), srv.URL, "v2.0.0")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if avail {
			t.Fatal("expected avail=false when up to date")
		}
	})

	t.Run("non-200 status", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		}))
		defer srv.Close()

		if _, _, err := CheckLatestRelease(context.Background(), srv.Client(), srv.URL, "1.0.0"); err == nil {
			t.Fatal("expected error for non-200 status")
		}
	})

	t.Run("untrusted html_url", func(t *testing.T) {
		badURLs := []string{
			"https://evil.example/release",
			"https://github.com/other/repo/releases/tag/v2.0.0",
			"http://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.0.0",
			"https://user:pass@github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.0.0",
			"https://github.com:443/Faboris1/Spotify-ipfinder/releases/tag/v2.0.0",
			"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.0.0\u001b[31m",
			"https://github.com/Faboris1/Spotify-ipfinder/releases/../../other/repo",
			"https://github.com/Faboris1/Spotify-ipfinder/releases/%2e%2e/%2e%2e/other/repo",
			"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.0.0/..",
			"https://github.com/Faboris1/Spotify-ipfinder/releases%5c..%5cother",
			"https://github.com/Faboris1/Spotify-ipfinder/releases\\tag\\v2.0.0",
			"https:github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.0.0",
		}
		for _, u := range badURLs {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(releaseJSONWithAsset("v2.0.0", u)))
			}))
			if _, _, err := CheckLatestRelease(context.Background(), srv.Client(), srv.URL, "1.0.0"); err == nil {
				t.Errorf("expected error for untrusted html_url %q", u)
			}
			srv.Close()
		}
	})

	t.Run("unparseable and control-char tag_name rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"tag_name":"not-semver","html_url":"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.0.0"}`))
		}))
		defer srv.Close()

		if _, _, err := CheckLatestRelease(context.Background(), srv.Client(), srv.URL, "1.0.0"); err == nil {
			t.Fatal("expected error for unparseable tag_name")
		}

		srvANSI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"tag_name":"\u001b[31mv2.0.1\u0007","html_url":"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.0.1"}`))
		}))
		defer srvANSI.Close()

		if _, _, err := CheckLatestRelease(context.Background(), srvANSI.Client(), srvANSI.URL, "2.0.0"); err == nil {
			t.Fatal("expected control-char tag_name to be rejected")
		}
	})

	t.Run("delegates pending asset and rate limit errors from updater", func(t *testing.T) {
		srvPending := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"tag_name":"v2.0.0","html_url":"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.0.0","assets":[]}`))
		}))
		defer srvPending.Close()
		if _, _, err := CheckLatestRelease(context.Background(), srvPending.Client(), srvPending.URL, "1.0.0"); !errors.Is(err, updater.ErrReleaseAssetPending) {
			t.Fatalf("expected ErrReleaseAssetPending, got %v", err)
		}

		srvRL := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srvRL.Close()
		_, _, err := CheckLatestRelease(context.Background(), srvRL.Client(), srvRL.URL, "1.0.0")
		var rlErr *updater.RateLimitError
		if !errors.As(err, &rlErr) {
			t.Fatalf("expected *updater.RateLimitError, got %T (%v)", err, err)
		}
	})

	t.Run("default client pins api.github.com and rejects unsafe URLs", func(t *testing.T) {
		for _, bad := range []string{
			"http://api.github.com/x",
			"https://u:p@api.github.com/x",
			"https:///x",
			"https://evil.example/repos/Faboris1/Spotify-ipfinder/releases/latest",
		} {
			if _, _, err := CheckLatestRelease(context.Background(), nil, bad, "1.0.0"); err == nil {
				t.Errorf("expected error for apiURL %q with default client", bad)
			}
		}
	})

	t.Run("missing tag_name", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"tag_name":"","html_url":"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.0.0"}`))
		}))
		defer srv.Close()

		if _, _, err := CheckLatestRelease(context.Background(), srv.Client(), srv.URL, "1.0.0"); err == nil {
			t.Fatal("expected error for empty tag_name")
		}
	})

	t.Run("invalid JSON", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{not-json`))
		}))
		defer srv.Close()

		if _, _, err := CheckLatestRelease(context.Background(), srv.Client(), srv.URL, "1.0.0"); err == nil {
			t.Fatal("expected error for invalid JSON")
		}
	})

	t.Run("oversized body capped at 128KB", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("a", (128<<10)+1)))
		}))
		defer srv.Close()

		if _, _, err := CheckLatestRelease(context.Background(), srv.Client(), srv.URL, "1.0.0"); err == nil {
			t.Fatal("expected error for oversized body")
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, _, err := CheckLatestRelease(ctx, nil, "", "1.0.0"); !errors.Is(err, context.Canceled) {
			t.Fatalf("got err=%v, want context.Canceled", err)
		}
	})

	t.Run("invalid apiURL", func(t *testing.T) {
		if _, _, err := CheckLatestRelease(context.Background(), nil, "://bad-url", "1.0.0"); err == nil {
			t.Fatal("expected error for invalid apiURL")
		}
	})

	t.Run("unreachable server", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
		url := srv.URL
		client := srv.Client()
		srv.Close()
		if _, _, err := CheckLatestRelease(context.Background(), client, url, "1.0.0"); err == nil {
			t.Fatal("expected error for unreachable server")
		}
	})
}

func TestCheckIPv6Leak(t *testing.T) {
	globalNet := &net.IPNet{IP: net.ParseIP("2001:4860:4860::8888"), Mask: net.CIDRMask(64, 128)}
	globalAddr := &net.IPAddr{IP: net.ParseIP("2606:4700::1111")}
	ulaNet := &net.IPNet{IP: net.ParseIP("fd12:3456::1"), Mask: net.CIDRMask(64, 128)}
	linkLocalNet := &net.IPNet{IP: net.ParseIP("fe80::1"), Mask: net.CIDRMask(64, 128)}
	ipv4Mapped := &net.IPNet{IP: net.ParseIP("::ffff:192.0.2.1"), Mask: net.CIDRMask(128, 128)}
	ipv4Net := &net.IPNet{IP: net.ParseIP("192.0.2.10"), Mask: net.CIDRMask(24, 32)}
	nonIPAddr := &net.TCPAddr{IP: net.ParseIP("2001:4860:4860::9"), Port: 443}
	teredoNet := &net.IPNet{IP: net.ParseIP("2001:0:4136:e378:8000:63bf:3fff:fdd2"), Mask: net.CIDRMask(64, 128)}
	sixToFourNet := &net.IPNet{IP: net.ParseIP("2002:7f00:1::1"), Mask: net.CIDRMask(64, 128)}
	docNet := &net.IPNet{IP: net.ParseIP("2001:db8::1"), Mask: net.CIDRMask(64, 128)}
	siteLocalNet := &net.IPNet{IP: net.ParseIP("fec0::1"), Mask: net.CIDRMask(64, 128)}

	t.Run("no global IPv6 skips DNS lookup", func(t *testing.T) {
		called := false
		st := CheckIPv6Leak(
			context.Background(),
			true,
			func() ([]net.Addr, error) {
				return []net.Addr{ulaNet, linkLocalNet, ipv4Mapped, ipv4Net, nonIPAddr, teredoNet, sixToFourNet, docNet, siteLocalNet}, nil
			},
			func(_ context.Context, _ string) ([]netip.Addr, error) {
				called = true
				return nil, nil
			},
		)
		if called {
			t.Fatal("lookupIP6 must not be called when HasGlobal is false")
		}
		if st.HasGlobal || st.LeakWarning || len(st.SpotifyRecords) != 0 {
			t.Fatalf("unexpected status: %+v", st)
		}
	})

	t.Run("listAddrs error records AddrErr", func(t *testing.T) {
		st := CheckIPv6Leak(
			context.Background(),
			true,
			func() ([]net.Addr, error) { return nil, errors.New("boom") },
			nil,
		)
		if st.HasGlobal || st.LeakWarning || !strings.Contains(st.AddrErr, "boom") {
			t.Fatalf("unexpected status: %+v", st)
		}
	})

	t.Run("global IPv6 with AAAA records and hostsActive sets LeakWarning concurrently", func(t *testing.T) {
		var queried atomic.Int32
		barrier := make(chan struct{})
		st := CheckIPv6Leak(
			context.Background(),
			true,
			func() ([]net.Addr, error) { return []net.Addr{globalNet}, nil },
			func(ctx context.Context, host string) ([]netip.Addr, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Errorf("expected lookup deadline for %s", host)
				}
				if queried.Add(1) == int32(len(ipv6CheckHosts)) {
					close(barrier)
				}
				select {
				case <-barrier:
				case <-time.After(time.Second):
					t.Errorf("IPv6 lookup for %s did not run concurrently", host)
				}
				if host == "open.spotify.com" {
					return []netip.Addr{
						netip.MustParseAddr("2600:1901:1:1::1"),
						netip.MustParseAddr("::ffff:192.0.2.1"),
					}, nil
				}
				return []netip.Addr{
					netip.MustParseAddr("2600:1901:1:1::1"),
					netip.MustParseAddr("2600:1901:1:2::2"),
				}, nil
			},
		)
		if !st.HasGlobal || !st.LeakWarning {
			t.Fatalf("expected HasGlobal and LeakWarning, got %+v", st)
		}
		if queried.Load() != 2 {
			t.Fatalf("queried=%d, want 2 hosts", queried.Load())
		}
		if len(st.SpotifyRecords) != 2 {
			t.Fatalf("SpotifyRecords=%v, want 2 deduped IPv6 records", st.SpotifyRecords)
		}
	})

	t.Run("hostsActive false suppresses LeakWarning", func(t *testing.T) {
		st := CheckIPv6Leak(
			context.Background(),
			false,
			func() ([]net.Addr, error) { return []net.Addr{globalAddr}, nil },
			func(_ context.Context, host string) ([]netip.Addr, error) {
				if host == "misc.scdn.co" {
					return nil, errors.New("dns fail")
				}
				return []netip.Addr{netip.MustParseAddr("2600:1901:1:1::1")}, nil
			},
		)
		if !st.HasGlobal || st.LeakWarning || len(st.SpotifyRecords) != 1 || len(st.LookupErrs) != 1 || !strings.Contains(st.LookupErrs[0], "dns fail") {
			t.Fatalf("unexpected status: %+v", st)
		}
	})

	t.Run("DNSError IsNotFound ignored as healthy no-AAAA", func(t *testing.T) {
		st := CheckIPv6Leak(
			context.Background(),
			true,
			func() ([]net.Addr, error) { return []net.Addr{globalAddr}, nil },
			func(_ context.Context, host string) ([]netip.Addr, error) {
				return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
			},
		)
		if !st.HasGlobal || st.LeakWarning || len(st.SpotifyRecords) != 0 || len(st.LookupErrs) != 0 {
			t.Fatalf("expected clean no-AAAA status without LookupErrs, got %+v", st)
		}
	})

	t.Run("activeInterfaceAddrs filters out DOWN interfaces", func(t *testing.T) {
		upIface := net.Interface{Name: "eth0", Flags: net.FlagUp}
		downIface := net.Interface{Name: "eth1", Flags: 0}
		addrs, err := activeInterfaceAddrs(
			func() ([]net.Interface, error) { return []net.Interface{downIface, upIface}, nil },
			func(iface net.Interface) ([]net.Addr, error) {
				if iface.Name == "eth1" {
					return []net.Addr{globalAddr}, nil
				}
				return []net.Addr{ipv4Net}, nil
			},
		)
		if err != nil {
			t.Fatalf("activeInterfaceAddrs failed: %v", err)
		}
		if hasGlobalIPv6(addrs) {
			t.Fatalf("DOWN interface IPv6 address must be excluded, got %v", addrs)
		}
	})

	t.Run("cancelled context returns zero status", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		st := CheckIPv6Leak(ctx, true, nil, nil)
		if st.HasGlobal || st.LeakWarning {
			t.Fatalf("unexpected status: %+v", st)
		}
	})
}

func TestRunDoctorAllInjectedAndConcurrent(t *testing.T) {
	origElevated := isProcessElevated
	isProcessElevated = func() bool { return false }
	t.Cleanup(func() { isProcessElevated = origElevated })

	dir := t.TempDir()
	hostsFile := filepath.Join(dir, "hosts")
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	var running atomic.Int32

	waitAll := func() {
		started <- struct{}{}
		if running.Add(1) == 3 {
			close(release)
		}
		select {
		case <-release:
		case <-time.After(2 * time.Second):
			t.Error("network checks did not run concurrently")
		}
	}

	var gotCheckedIP string
	rep := Run(context.Background(), Deps{
		HostsPath:      hostsFile,
		DataDir:        dir,
		CurrentVersion: "1.1.0",
		ManagedHosts:   func() []string { return []string{"open.spotify.com"} },
		ReadStatus: func(hp, bd string) (hosts.Status, error) {
			if hp != hostsFile || bd != dir {
				t.Errorf("ReadStatus(%q, %q)", hp, bd)
			}
			return hosts.Status{Active: true, IP: "198.51.100.10", HostsPath: hp}, nil
		},
		FindConflicts: func(_ string, managed []string) ([]hosts.Conflict, error) {
			if len(managed) != 1 {
				t.Errorf("managed=%v", managed)
			}
			return []hosts.Conflict{{Line: 4, IP: "203.0.113.5", Host: "open.spotify.com"}}, nil
		},
		LightCheck: func(_ context.Context, ip string, checks []domains.DomainCheck) (bool, time.Duration) {
			waitAll()
			gotCheckedIP = ip
			if len(checks) == 0 {
				t.Error("expected light check domains")
			}
			return true, 42 * time.Millisecond
		},
		CheckIPv6: func(_ context.Context, active bool) IPv6Status {
			waitAll()
			if !active {
				t.Error("expected hostsActive=true")
			}
			return IPv6Status{HasGlobal: true, SpotifyRecords: []string{"2600::1"}, LeakWarning: true}
		},
		CheckUpdate: func(_ context.Context, cur string) (ReleaseInfo, bool, error) {
			waitAll()
			if cur != "1.1.0" {
				t.Errorf("cur=%q", cur)
			}
			return ReleaseInfo{TagName: "v2.0.0", HTMLURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.0.0"}, true, nil
		},
		IsAdmin:            func() bool { return true },
		AutostartInstalled: func(context.Context) bool { return true },
		SpotifyRunning:     func() bool { return true },
		FindSpotify:        func() (string, bool) { return `C:\Spotify\Spotify.exe`, true },
		IsDirWritable:      func(d string) bool { return d == dir },
		LoadIPs:            func(p string) ([]string, error) { return []string{"198.51.100.10", "198.51.100.11"}, nil },
	})

	if gotCheckedIP != "198.51.100.10" || !rep.LiveChecked || !rep.LiveOK || rep.LivePing != 42*time.Millisecond {
		t.Fatalf("unexpected live probe report: %+v", rep)
	}
	if !rep.IPv6.LeakWarning || !rep.IsAdmin || !rep.AutostartInstalled || !rep.SpotifyRunning {
		t.Fatalf("unexpected status flags: %+v", rep)
	}
	if rep.SpotifyPath != `C:\Spotify\Spotify.exe` || !rep.DataDirWritable || rep.SavedIPCount != 2 {
		t.Fatalf("unexpected paths/counts: %+v", rep)
	}
	if !rep.UpdateAvailable || rep.LatestVersion != "v2.0.0" || rep.UpdateCheckErr != "" {
		t.Fatalf("unexpected update fields: %+v", rep)
	}
	if len(rep.Conflicts) != 1 {
		t.Fatalf("expected 1 conflict, got %+v", rep.Conflicts)
	}
}

func TestRunDoctorReadOnlyAndDefaults(t *testing.T) {
	dir := t.TempDir()
	hostsFile := filepath.Join(dir, "missing-hosts")
	missingChildDir := filepath.Join(dir, "does-not-exist")
	missingNestedDir := filepath.Join(dir, "no-parent", "does-not-exist")
	regularFile := filepath.Join(dir, "not-a-dir.txt")
	if err := os.WriteFile(regularFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if checkDirWritable("") {
		t.Fatal("empty dir must not be writable")
	}
	if !checkDirWritable(missingChildDir) {
		t.Fatal("non-existent DataDir with writable parent should report writable")
	}
	if _, err := os.Stat(missingChildDir); !os.IsNotExist(err) {
		t.Fatalf("checkDirWritable must not create missing DataDir, stat err=%v", err)
	}
	if checkDirWritable(missingNestedDir) {
		t.Fatal("non-existent DataDir with missing parent must not be writable")
	}
	if checkDirWritable(regularFile) {
		t.Fatal("regular file path must not be writable dir")
	}
	_ = os.Remove(regularFile)
	if !checkDirWritable(dir) {
		t.Fatal("temp dir should be writable")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("checkDirWritable left files behind: %v", entries)
	}

	rep := Run(context.Background(), Deps{
		HostsPath: hostsFile,
		DataDir:   dir,
		ReadStatus: func(hp, _ string) (hosts.Status, error) {
			return hosts.Status{}, errors.New("read failed")
		},
		FindConflicts: func(_ string, _ []string) ([]hosts.Conflict, error) {
			return nil, errors.New("conflict failed")
		},
		LoadIPs: func(_ string) ([]string, error) {
			return nil, errors.New("ips failed")
		},
		AutostartQuery: func(context.Context) (bool, error) {
			return false, errors.New("schtasks failed")
		},
		LightCheck: func(_ context.Context, ip string, _ []domains.DomainCheck) (bool, time.Duration) {
			if ip != "" {
				t.Errorf("expected empty liveIP when hosts inactive, got %q", ip)
			}
			return false, 0
		},
		CheckIPv6: func(_ context.Context, active bool) IPv6Status {
			if active {
				t.Error("expected active=false")
			}
			return IPv6Status{}
		},
		CheckUpdate: func(context.Context, string) (ReleaseInfo, bool, error) {
			return ReleaseInfo{}, false, errors.New("offline")
		},
		IsAdmin:            func() bool { return false },
		AutostartInstalled: func(context.Context) bool { return false },
		SpotifyRunning:     func() bool { return false },
		FindSpotify:        func() (string, bool) { return "", false },
	})

	if rep.HostsStatus.HostsPath != hostsFile {
		t.Fatalf("HostsPath = %q, want %q", rep.HostsStatus.HostsPath, hostsFile)
	}
	if rep.HostsErr != "read failed" || rep.ConflictsErr != "conflict failed" || rep.LoadIPsErr != "ips failed" || rep.AutostartErr != "schtasks failed" {
		t.Fatalf("expected local check errors recorded, got %+v", rep)
	}
	if rep.UpdateCheckErr != "offline" || rep.UpdateAvailable {
		t.Fatalf("unexpected update error state: %+v", rep)
	}
	if !rep.DataDirWritable || rep.SavedIPCount != 0 {
		t.Fatalf("unexpected dir state: writable=%v count=%d", rep.DataDirWritable, rep.SavedIPCount)
	}
	entries, err = os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("doctor.Run left files behind in DataDir: %v", entries)
	}
}

func TestRunDoctorPassesDomainIPOverrides(t *testing.T) {
	dir := t.TempDir()
	var gotIP string
	var gotOverrides map[string]string
	wantOverrides := map[string]string{
		"open.spotify.com": "198.51.100.10",
		"misc.scdn.co":     "203.0.113.20",
	}
	rep := Run(context.Background(), Deps{
		HostsPath: filepath.Join(dir, "hosts"),
		DataDir:   dir,
		ReadStatus: func(hp, _ string) (hosts.Status, error) {
			return hosts.Status{
				Active:    true,
				IP:        "198.51.100.10",
				DomainIPs: wantOverrides,
				HostsPath: hp,
			}, nil
		},
		FindConflicts: func(string, []string) ([]hosts.Conflict, error) { return nil, nil },
		LightCheckWithOverrides: func(_ context.Context, ip string, _ []domains.DomainCheck, overrides map[string]string) (bool, time.Duration) {
			gotIP = ip
			gotOverrides = overrides
			return true, 25 * time.Millisecond
		},
		CheckIPv6:          func(context.Context, bool) IPv6Status { return IPv6Status{} },
		CheckUpdate:        func(context.Context, string) (ReleaseInfo, bool, error) { return ReleaseInfo{}, false, nil },
		IsAdmin:            func() bool { return false },
		AutostartInstalled: func(context.Context) bool { return false },
		SpotifyRunning:     func() bool { return false },
		FindSpotify:        func() (string, bool) { return "", false },
		LoadIPs:            func(string) ([]string, error) { return nil, nil },
	})
	if !rep.LiveOK || gotIP != "198.51.100.10" || gotOverrides["misc.scdn.co"] != "203.0.113.20" {
		t.Fatalf("expected DomainIPs overrides passed to LightCheckWithOverrides: liveOK=%v ip=%q overrides=%v", rep.LiveOK, gotIP, gotOverrides)
	}
}

func TestWithDefaultsLeavesNoPanic(t *testing.T) {
	d := withDefaults(Deps{})
	if d.HostsPath == "" || d.DataDir == "" || d.ManagedHosts == nil || d.ReadStatus == nil ||
		d.FindConflicts == nil || d.LightCheck == nil || d.CheckIPv6 == nil || d.IsAdmin == nil ||
		d.AutostartInstalled == nil || d.SpotifyRunning == nil || d.FindSpotify == nil ||
		d.IsDirWritable == nil || d.LoadIPs == nil || d.CheckUpdate == nil {
		t.Fatal("withDefaults left one or more fields unset")
	}
	if len(d.ManagedHosts()) == 0 {
		t.Fatal("default ManagedHosts returned empty slice")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ok, _ := d.LightCheck(ctx, "", domains.LightCheckDomains()); ok {
		t.Fatal("expected defaultLightCheck to return false on cancelled ctx")
	}
	if st := d.CheckIPv6(ctx, false); st.HasGlobal {
		t.Fatal("expected defaultCheckIPv6 to return zero status on cancelled ctx")
	}
	if _, _, err := d.CheckUpdate(ctx, "1.0.0"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from defaultCheckUpdate, got %v", err)
	}
}

func TestResolveWritableProbeDirRejectsSymlinkAncestor(t *testing.T) {
	orig := checkNoSymlinkAncestors
	t.Cleanup(func() { checkNoSymlinkAncestors = orig })
	checkNoSymlinkAncestors = func(string) error { return errors.New("reparse point") }

	if checkDirWritable(t.TempDir()) {
		t.Fatal("expected checkDirWritable to reject symlink/reparse ancestor")
	}
}
