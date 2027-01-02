package doctor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/netutil"
)

const ipv6LookupTimeout = 2 * time.Second

var ipv6CheckHosts = []string{"open.spotify.com", "misc.scdn.co"}

// IPv6Status summarizes whether the host has global IPv6 connectivity and
// whether Spotify hosts advertise AAAA records that could bypass IPv4 hosts entries.
type IPv6Status struct {
	HasGlobal      bool
	SpotifyRecords []string
	LeakWarning    bool
	AddrErr        string
	LookupErrs     []string
}

func isGlobalPublicIPv6(ip net.IP) bool {
	if ip == nil || ip.To4() != nil {
		return false
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	return addr.Is6() && netutil.IsPublicAddr(addr)
}

func extractAddrIP(addr net.Addr) net.IP {
	switch v := addr.(type) {
	case *net.IPNet:
		return v.IP
	case *net.IPAddr:
		return v.IP
	default:
		return nil
	}
}

func hasGlobalIPv6(addrs []net.Addr) bool {
	for _, addr := range addrs {
		if isGlobalPublicIPv6(extractAddrIP(addr)) {
			return true
		}
	}
	return false
}

func defaultLookupIP6(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip6", host)
}

func defaultActiveInterfaceAddrs() ([]net.Addr, error) {
	return activeInterfaceAddrs(net.Interfaces, func(iface net.Interface) ([]net.Addr, error) {
		return iface.Addrs()
	})
}

func activeInterfaceAddrs(
	listIfaces func() ([]net.Interface, error),
	addrsOf func(net.Interface) ([]net.Addr, error),
) ([]net.Addr, error) {
	ifaces, err := listIfaces()
	if err != nil {
		return nil, err
	}
	var (
		out      []net.Addr
		firstErr error
		upCount  int
		okCount  int
	)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		upCount++
		addrs, err := addrsOf(iface)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		okCount++
		out = append(out, addrs...)
	}
	if upCount > 0 && okCount == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

func isDNSNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

// CheckIPv6Leak checks whether the machine has a global non-ULA IPv6 address.
// When present, it queries AAAA records for open.spotify.com and misc.scdn.co
// with a 2s timeout per host. LeakWarning is set when HasGlobal, hostsActive,
// and at least one Spotify AAAA record are all true.
func CheckIPv6Leak(
	ctx context.Context,
	hostsActive bool,
	listAddrs func() ([]net.Addr, error),
	lookupIP6 func(ctx context.Context, host string) ([]netip.Addr, error),
) IPv6Status {
	if ctx.Err() != nil {
		return IPv6Status{}
	}
	if listAddrs == nil {
		listAddrs = defaultActiveInterfaceAddrs
	}
	if lookupIP6 == nil {
		lookupIP6 = defaultLookupIP6
	}
	addrs, err := listAddrs()
	if err != nil {
		return IPv6Status{AddrErr: err.Error()}
	}
	if !hasGlobalIPv6(addrs) {
		return IPv6Status{}
	}
	status := collectIPv6Records(ctx, lookupIP6)
	status.LeakWarning = status.HasGlobal && hostsActive && len(status.SpotifyRecords) > 0
	return status
}

func collectIPv6Records(ctx context.Context, lookupIP6 func(context.Context, string) ([]netip.Addr, error)) IPv6Status {
	perRecords := make([][]string, len(ipv6CheckHosts))
	perErr := make([]error, len(ipv6CheckHosts))
	var wg sync.WaitGroup
	for i, host := range ipv6CheckHosts {
		wg.Add(1)
		go func(idx int, h string) {
			defer wg.Done()
			if err := ctx.Err(); err != nil {
				perErr[idx] = err
				return
			}
			perRecords[idx], perErr[idx] = lookupHostIPv6(ctx, h, lookupIP6)
		}(i, host)
	}
	wg.Wait()
	return mergeIPv6Records(ctx, perRecords, perErr)
}

func mergeIPv6Records(ctx context.Context, perRecords [][]string, perErr []error) IPv6Status {
	status := IPv6Status{HasGlobal: true}
	seen := make(map[string]struct{})
	for i, host := range ipv6CheckHosts {
		if err := perErr[i]; err != nil {
			if !isDNSNotFound(err) && ctx.Err() == nil {
				status.LookupErrs = append(status.LookupErrs, fmt.Sprintf("%s: %v", host, err))
			}
			continue
		}
		for _, rec := range perRecords[i] {
			if _, dup := seen[rec]; !dup {
				seen[rec] = struct{}{}
				status.SpotifyRecords = append(status.SpotifyRecords, rec)
			}
		}
	}
	return status
}

func lookupHostIPv6(
	ctx context.Context,
	host string,
	lookupIP6 func(ctx context.Context, host string) ([]netip.Addr, error),
) ([]string, error) {
	lookupCtx, cancel := context.WithTimeout(ctx, ipv6LookupTimeout)
	defer cancel()

	ips, err := lookupIP6(lookupCtx, host)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, addr := range ips {
		if addr.Is6() && netutil.IsPublicAddr(addr) {
			out = append(out, addr.String())
		}
	}
	return out, nil
}
