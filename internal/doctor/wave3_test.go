package doctor

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
)

func TestM12RunCancelledCtxDoesNotSetLiveFailed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var called bool
	rep := Run(ctx, Deps{
		DataDir:       t.TempDir(),
		ReadStatus:    func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
		FindConflicts: func(string, []string) ([]hosts.Conflict, error) { return nil, nil },
		LightCheckWithOverrides: func(context.Context, string, []domains.DomainCheck, map[string]string) (bool, time.Duration) {
			called = true
			return false, 0
		},
		CheckIPv6: func(context.Context, bool) IPv6Status { return IPv6Status{} },
		CheckUpdate: func(context.Context, string) (ReleaseInfo, bool, error) {
			return ReleaseInfo{}, false, context.Canceled
		},
		AutostartInstalled: func(context.Context) bool { return false },
		SpotifyRunning:     func() bool { return false },
		FindSpotify:        func() (string, bool) { return "", false },
		IsDirWritable:      func(string) bool { return true },
		LoadIPs:            func(string) ([]string, error) { return nil, nil },
	})
	if called || rep.LiveChecked {
		t.Fatalf("cancelled ctx must skip live check and leave LiveChecked=false, called=%v rep=%+v", called, rep)
	}

	// Also verify cancel occurring during live check does not mark LiveChecked=true.
	ctx2, cancel2 := context.WithCancel(context.Background())
	rep2 := Run(ctx2, Deps{
		DataDir:       t.TempDir(),
		ReadStatus:    func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
		FindConflicts: func(string, []string) ([]hosts.Conflict, error) { return nil, nil },
		LightCheckWithOverrides: func(context.Context, string, []domains.DomainCheck, map[string]string) (bool, time.Duration) {
			cancel2()
			return false, 0
		},
		CheckIPv6: func(context.Context, bool) IPv6Status { return IPv6Status{} },
		CheckUpdate: func(context.Context, string) (ReleaseInfo, bool, error) {
			return ReleaseInfo{}, false, nil
		},
		AutostartInstalled: func(context.Context) bool { return false },
		SpotifyRunning:     func() bool { return false },
		FindSpotify:        func() (string, bool) { return "", false },
		IsDirWritable:      func(string) bool { return true },
		LoadIPs:            func(string) ([]string, error) { return nil, nil },
	})
	if rep2.LiveChecked {
		t.Fatalf("live check cancelled mid-flight must not mark LiveChecked=true, got %+v", rep2)
	}
}

func TestM13IPv6SinkholeAddressesDoNotTriggerLeakWarning(t *testing.T) {
	globalNet := &net.IPNet{IP: net.ParseIP("2001:4860:4860::8888"), Mask: net.CIDRMask(64, 128)}
	st := CheckIPv6Leak(
		context.Background(),
		true,
		func() ([]net.Addr, error) { return []net.Addr{globalNet}, nil },
		func(_ context.Context, _ string) ([]netip.Addr, error) {
			return []netip.Addr{
				netip.MustParseAddr("::"),
				netip.MustParseAddr("::1"),
				netip.MustParseAddr("fe80::1"),
				netip.MustParseAddr("fd00::1"),
			}, nil
		},
	)
	if !st.HasGlobal {
		t.Fatalf("expected HasGlobal=true, got %+v", st)
	}
	if st.LeakWarning || len(st.SpotifyRecords) != 0 {
		t.Fatalf("non-public AAAA sinkholes must not trigger LeakWarning, got %+v", st)
	}
}

func TestL19L20DefaultsAndErrors(t *testing.T) {
	d := withDefaults(Deps{})
	if d.AutostartQuery == nil {
		t.Fatal("expected withDefaults to wire AutostartQuery when neither autostart hook is provided")
	}
	dCustom := withDefaults(Deps{AutostartInstalled: func(context.Context) bool { return true }})
	if dCustom.AutostartQuery != nil {
		t.Fatal("expected withDefaults not to override explicit AutostartInstalled with AutostartQuery")
	}

	// activeInterfaceAddrs surfaces error when all UP interfaces fail Addrs().
	_, err := activeInterfaceAddrs(
		func() ([]net.Interface, error) {
			return []net.Interface{
				{Name: "down0", Flags: 0},
				{Name: "up0", Flags: net.FlagUp},
			}, nil
		},
		func(net.Interface) ([]net.Addr, error) {
			return nil, errors.New("iface addrs failed")
		},
	)
	if err == nil || !strings.Contains(err.Error(), "iface addrs failed") {
		t.Fatalf("expected Addrs error surfaced, got %v", err)
	}

	// mergeIPv6Records ignores LookupErrs when parent ctx is cancelled.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	st := mergeIPv6Records(ctx, make([][]string, len(ipv6CheckHosts)), []error{context.Canceled, errors.New("mid-cancel")})
	if len(st.LookupErrs) != 0 {
		t.Fatalf("expected no LookupErrs on cancelled parent ctx, got %v", st.LookupErrs)
	}
}
