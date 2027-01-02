package hosts

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

var coreSpotifyDomains = buildCoreSpotifyDomainSet()

func buildCoreSpotifyDomainSet() map[string]struct{} {
	light := domains.LightCheckDomains()
	out := make(map[string]struct{}, len(light))
	for _, d := range light {
		out[strings.ToLower(d.Host)] = struct{}{}
	}
	return out
}

var coverFallbackHosts = map[string]struct{}{
	"misc.scdn.co": {},
	"i.scdn.co":    {},
}

// Conflict describes a conflicting hosts line: a non-sinkhole entry for a
// managed hostname outside the block, a sinkholed core Spotify domain outside
// the block, or mixed IPs inside a managed block.
type Conflict struct {
	Line int
	IP   string
	Host string
}

// FindConflicts returns non-sinkhole entries for managedHosts outside the
// Spotify-ipfinder (and legacy) marker blocks, sinkholed core Spotify domains
// outside managed blocks, and mixed-IP entries inside managed blocks.
// A missing hosts file yields no conflicts.
func FindConflicts(hostsPath string, managedHosts []string) ([]Conflict, error) {
	raw, _, err := readRegularFileLimited(hostsPath, maxHostsBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read hosts %s: %w", hostsPath, err)
	}
	managed := makeDomainSet(managedHosts)
	body, _ := stripBOM(string(raw))
	lines := splitLines(body)
	drop := markManagedBlocks(lines)

	var out []Conflict
	for i, line := range lines {
		if drop[i] {
			continue
		}
		out = append(out, lineConflicts(i+1, line, managed)...)
	}
	out = append(out, findMixedBlockConflicts(lines)...)
	return out, nil
}

func hasNonSinkholeConflictOutsideMap(lines []string, drop []bool, checkSet map[string]struct{}, expected map[string]netip.Addr, defaultAddr netip.Addr) bool {
	for i, line := range lines {
		if drop[i] {
			continue
		}
		for _, c := range lineNonSinkholeConflicts(i+1, line, checkSet) {
			want := defaultAddr
			if override, ok := expected[c.Host]; ok {
				want = override
			}
			if addr, err := netip.ParseAddr(c.IP); err != nil || addr.Unmap() != want {
				return true
			}
		}
	}
	return false
}

func lineConflicts(lineNo int, line string, managed map[string]struct{}) []Conflict {
	active, _, _ := strings.Cut(line, "#")
	fields := strings.Fields(active)
	if len(fields) < 2 {
		return nil
	}
	if isSinkholeIP(fields[0]) {
		return coreSinkholeConflicts(lineNo, fields)
	}
	return nonSinkholeFieldsConflicts(lineNo, fields, managed)
}

func lineNonSinkholeConflicts(lineNo int, line string, managed map[string]struct{}) []Conflict {
	active, _, _ := strings.Cut(line, "#")
	fields := strings.Fields(active)
	if len(fields) < 2 || isSinkholeIP(fields[0]) {
		return nil
	}
	return nonSinkholeFieldsConflicts(lineNo, fields, managed)
}

func nonSinkholeFieldsConflicts(lineNo int, fields []string, managed map[string]struct{}) []Conflict {
	var out []Conflict
	for _, host := range fields[1:] {
		if lower, ok := lookupWantedHost(host, managed); ok {
			out = append(out, Conflict{Line: lineNo, IP: fields[0], Host: lower})
		}
	}
	return out
}

func coreSinkholeConflicts(lineNo int, fields []string) []Conflict {
	var out []Conflict
	for _, host := range fields[1:] {
		if lower, ok := lookupWantedHost(host, coreSpotifyDomains); ok {
			out = append(out, Conflict{Line: lineNo, IP: fields[0], Host: lower})
		}
	}
	return out
}

func findMixedBlockConflicts(lines []string) []Conflict {
	entries, _, _ := extractAllManagedBlockEntries(lines)
	if len(entries) < 2 {
		return nil
	}
	baseAddr, ok := parseBlockBaseAddr(entries)
	if !ok {
		return nil
	}
	var out []Conflict
	for _, e := range entries {
		if e.addr == baseAddr {
			continue
		}
		out = append(out, mixedEntryConflicts(e)...)
	}
	return out
}

func parseBlockBaseAddr(entries []blockEntry) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(primaryBlockIP(entries))
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func mixedEntryConflicts(e blockEntry) []Conflict {
	validPublic := e.addr.Is4() && iputil.IsPublicIPv4(e.addr)
	var out []Conflict
	for _, host := range e.domains {
		if validPublic {
			if _, exempt := coverFallbackHosts[host]; exempt {
				continue
			}
		}
		out = append(out, Conflict{Line: e.line, IP: e.ip, Host: host})
	}
	return out
}
