package doctor

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"time"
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
	return ip.IsGlobalUnicast() && !ip.IsPrivate()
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
		listAddrs = net.InterfaceAddrs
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

	status := IPv6Status{HasGlobal: true}
	seen := make(map[string]struct{})
	for _, host := range ipv6CheckHosts {
		if ctx.Err() != nil {
			status.LookupErrs = append(status.LookupErrs, fmt.Sprintf("%s: %v", host, ctx.Err()))
			break
		}
		records, lookupErr := lookupHostIPv6(ctx, host, lookupIP6)
		if lookupErr != nil {
			status.LookupErrs = append(status.LookupErrs, fmt.Sprintf("%s: %v", host, lookupErr))
			continue
		}
		for _, rec := range records {
			if _, dup := seen[rec]; dup {
				continue
			}
			seen[rec] = struct{}{}
			status.SpotifyRecords = append(status.SpotifyRecords, rec)
		}
	}
	status.LeakWarning = status.HasGlobal && hostsActive && len(status.SpotifyRecords) > 0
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
		if addr.Is6() && !addr.Is4In6() {
			out = append(out, addr.String())
		}
	}
	return out, nil
}
