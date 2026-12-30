package hosts

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

var coreSpotifyDomains = map[string]struct{}{
	"open.spotify.com":     {},
	"api.spotify.com":      {},
	"accounts.spotify.com": {},
	"misc.scdn.co":         {},
}

var coverFallbackHosts = map[string]struct{}{
	"misc.scdn.co": {},
	"i.scdn.co":    {},
}

// AlreadyMatches reports whether hostsPath exists, is readable, and every
// domain in passedDomains resolves (by Windows first-occurrence semantics) to ip,
// or is shadowed only by an untouchable sinkhole outside the managed block while
// the managed block already maps it to ip with no non-sinkhole conflict outside.
func AlreadyMatches(hostsPath, ip string, passedDomains []string) bool {
	return AlreadyMatchesManaged(hostsPath, ip, passedDomains, nil)
}

// AlreadyMatchesManaged reports whether hostsPath exists, is readable, and
// matches ip for passedDomains with the same read-only conflict semantics as
// UpdateWithOptions(..., force=false), including checking managedHosts for
// non-sinkhole conflicts outside the managed block.
func AlreadyMatchesManaged(hostsPath, ip string, passedDomains, managedHosts []string) bool {
	return AlreadyMatchesDomainIPs(hostsPath, ip, passedDomains, nil, managedHosts)
}

// AlreadyMatchesDomainIPs reports whether hostsPath exists, is readable, and
// maps every domain in passedDomains (plus valid Spotify domains from
// domainOverrides) to its override IP or defaultIP with the same conflict
// semantics as UpdateWithDomainIPs(..., force=false).
func AlreadyMatchesDomainIPs(hostsPath, defaultIP string, passedDomains []string, domainOverrides map[string]string, managedHosts []string) bool {
	defaultAddr, err := netip.ParseAddr(strings.TrimSpace(defaultIP))
	if err != nil || len(passedDomains) == 0 {
		return false
	}
	defaultAddr = defaultAddr.Unmap()
	expected, order, err := buildExpectedAddrMap(defaultAddr, passedDomains, domainOverrides)
	if err != nil {
		return false
	}
	raw, _, err := readRegularFileLimited(hostsPath, maxHostsBytes)
	if err != nil {
		return false
	}
	body, _ := stripBOM(string(raw))
	return linesMatchDomainMap(splitLines(body), defaultAddr, expected, order, managedHosts)
}

func linesMatchDomainMap(lines []string, defaultAddr netip.Addr, expected map[string]netip.Addr, order, managedHosts []string) bool {
	first := firstOccurrenceMap(lines)
	blockMap, mixed := managedBlockEffectiveMap(lines)
	if mixed && !hasDistinctExpectedIPs(expected) {
		return false
	}
	drop := markManagedBlocks(lines)
	checkSet := makeDomainSet(order)
	for _, h := range managedHosts {
		if key := strings.ToLower(strings.TrimSpace(h)); key != "" {
			checkSet[key] = struct{}{}
		}
	}
	if hasNonSinkholeConflictOutsideMap(lines, drop, checkSet, expected, defaultAddr) {
		return false
	}
	for _, key := range order {
		want := expected[key]
		got, ok := first[key]
		if !ok {
			return false
		}
		if got == want {
			continue
		}
		if isSinkholeAddr(got) {
			if bIP, inBlock := blockMap[key]; inBlock && bIP == want {
				continue
			}
		}
		return false
	}
	return true
}

func buildExpectedAddrMap(defaultAddr netip.Addr, passedDomains []string, domainOverrides map[string]string) (map[string]netip.Addr, []string, error) {
	expected := make(map[string]netip.Addr, len(passedDomains)+len(domainOverrides))
	order := make([]string, 0, len(passedDomains)+len(domainOverrides))
	for _, d := range passedDomains {
		key := strings.ToLower(strings.TrimSpace(d))
		if key == "" {
			continue
		}
		if _, seen := expected[key]; !seen {
			expected[key] = defaultAddr
			order = append(order, key)
		}
	}
	if len(domainOverrides) == 0 {
		return expected, order, nil
	}
	keys := make([]string, 0, len(domainOverrides))
	for k := range domainOverrides {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, rawKey := range keys {
		key := strings.ToLower(strings.TrimSpace(rawKey))
		if err := validateHostname(key); err != nil {
			return nil, nil, err
		}
		addr, err := netip.ParseAddr(strings.TrimSpace(domainOverrides[rawKey]))
		if err != nil {
			return nil, nil, err
		}
		if _, inPassed := expected[key]; !inPassed {
			if !domains.IsSpotifyHostname(key) {
				return nil, nil, fmt.Errorf("override domain %q is not a Spotify hostname", key)
			}
			order = append(order, key)
		}
		expected[key] = addr.Unmap()
	}
	return expected, order, nil
}

func hasDistinctExpectedIPs(expected map[string]netip.Addr) bool {
	var first netip.Addr
	hasFirst := false
	for _, addr := range expected {
		if !hasFirst {
			first = addr
			hasFirst = true
			continue
		}
		if addr != first {
			return true
		}
	}
	return false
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

func managedBlockEffectiveMap(lines []string) (map[string]netip.Addr, bool) {
	entries, found := extractBlockEntries(lines, BeginMarker, EndMarker)
	if !found {
		entries, _ = extractBlockEntries(lines, legacyBeginMarker, legacyEndMarker)
	}
	if len(entries) == 0 {
		return nil, false
	}
	out := make(map[string]netip.Addr, len(entries))
	firstIP := entries[0].addr
	mixed := false
	for _, e := range entries {
		if e.addr != firstIP {
			mixed = true
		}
		for _, d := range e.domains {
			if _, seen := out[d]; !seen {
				out[d] = e.addr
			}
		}
	}
	return out, mixed
}

func makeDomainSet(domains []string) map[string]struct{} {
	set := make(map[string]struct{}, len(domains))
	for _, d := range domains {
		if key := strings.ToLower(strings.TrimSpace(d)); key != "" {
			set[key] = struct{}{}
		}
	}
	return set
}

func firstOccurrenceMap(lines []string) map[string]netip.Addr {
	first := make(map[string]netip.Addr)
	for _, line := range lines {
		active, _, _ := strings.Cut(line, "#")
		fields := strings.Fields(active)
		if len(fields) < 2 {
			continue
		}
		addr, err := netip.ParseAddr(fields[0])
		if err != nil {
			continue
		}
		for _, host := range fields[1:] {
			key := strings.ToLower(host)
			if _, seen := first[key]; !seen {
				first[key] = addr.Unmap()
			}
		}
	}
	return first
}

// UpdateWithOptions behaves like Update but skips all disk writes and returns
// changed=false when force is false and hosts already maps every passed domain
// to ip (or only untouchable sinkholes shadow an already-matching managed block
// with no non-sinkhole conflicts outside). Otherwise it writes the immutable,
// latest and rotating backups (keeping the newest keepBackups rotating files)
// before the atomic rewrite.
func UpdateWithOptions(hostsPath, backupDir, ip string, passedDomains, managedHosts []string, keepBackups int, force bool) (bool, error) {
	return UpdateWithDomainIPs(hostsPath, backupDir, ip, passedDomains, nil, managedHosts, keepBackups, force)
}

// UpdateWithDomainIPs updates hosts using defaultIP for passedDomains and
// applying per-domain overrides from domainOverrides (also merging valid
// Spotify cover override hostnames not already present in passedDomains).
func UpdateWithDomainIPs(hostsPath, backupDir, defaultIP string, passedDomains []string, domainOverrides map[string]string, managedHosts []string, keepBackups int, force bool) (bool, error) {
	cleanIP, err := validateIPv4(defaultIP)
	if err != nil {
		return false, err
	}
	cleanDomains, err := validateDomains(passedDomains)
	if err != nil {
		return false, err
	}
	cleanOverrides, mergedDomains, err := validateAndMergeOverrides(cleanDomains, domainOverrides)
	if err != nil {
		return false, err
	}
	raw, perm, err := readHostsFile(hostsPath)
	if err != nil {
		return false, err
	}
	if !force {
		defaultAddr, _ := netip.ParseAddr(cleanIP)
		expected, order, _ := buildExpectedAddrMap(defaultAddr, mergedDomains, cleanOverrides)
		body, _ := stripBOM(string(raw))
		if linesMatchDomainMap(splitLines(body), defaultAddr.Unmap(), expected, order, managedHosts) {
			return false, nil
		}
	}
	if err := ensureBackups(backupDir, raw); err != nil {
		return false, err
	}
	if err := writeRotatingBackup(backupDir, raw, time.Now(), keepBackups); err != nil {
		return false, err
	}
	out, err := buildUpdatedHostsMap(raw, cleanIP, mergedDomains, cleanOverrides, managedHosts)
	if err != nil {
		return false, err
	}
	if err := atomicWriteFile(hostsPath, out, perm); err != nil {
		return false, err
	}
	return true, nil
}

func validateAndMergeOverrides(cleanDomains []string, overrides map[string]string) (map[string]string, []string, error) {
	if len(overrides) == 0 {
		return nil, cleanDomains, nil
	}
	inPassed := makeDomainSet(cleanDomains)
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	cleanOverrides := make(map[string]string, len(overrides))
	merged := slices.Clone(cleanDomains)
	for _, rawKey := range keys {
		key := strings.ToLower(strings.TrimSpace(rawKey))
		if err := validateHostname(key); err != nil {
			return nil, nil, fmt.Errorf("invalid override domain %q: %w", rawKey, err)
		}
		cleanIP, err := validateIPv4(overrides[rawKey])
		if err != nil {
			return nil, nil, fmt.Errorf("invalid override ip for %q: %w", rawKey, err)
		}
		if _, exists := inPassed[key]; !exists {
			if !domains.IsSpotifyHostname(key) {
				return nil, nil, fmt.Errorf("override domain %q is not a Spotify hostname", key)
			}
			inPassed[key] = struct{}{}
			merged = append(merged, key)
		}
		cleanOverrides[key] = cleanIP
	}
	return cleanOverrides, merged, nil
}

func buildUpdatedHosts(raw []byte, cleanIP string, cleanDomains, managedHosts []string) ([]byte, error) {
	return buildUpdatedHostsMap(raw, cleanIP, cleanDomains, nil, managedHosts)
}

func buildUpdatedHostsMap(raw []byte, cleanIP string, cleanDomains []string, overrides map[string]string, managedHosts []string) ([]byte, error) {
	body, hasBOM := stripBOM(string(raw))
	eol := detectEOL(body)
	kept, expected := stripManagedContent(body, managedHosts)
	kept = trimTrailingBlankLines(kept)

	outLines := make([]string, 0, len(kept)+len(cleanDomains)+4)
	outLines = append(outLines, kept...)
	if len(outLines) > 0 {
		outLines = append(outLines, "")
	}
	outLines = append(outLines, BeginMarker)
	for _, domain := range cleanDomains {
		ip := cleanIP
		if override, ok := overrides[domain]; ok {
			ip = override
		}
		outLines = append(outLines, ip+" "+domain)
	}
	outLines = append(outLines, EndMarker)

	if err := verifyPreserved(expected, outLines); err != nil {
		return nil, err
	}
	out := strings.Join(outLines, eol) + eol
	if hasBOM {
		out = utf8BOM + out
	}
	return []byte(out), nil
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
		lower := strings.ToLower(host)
		if _, ok := managed[lower]; ok {
			out = append(out, Conflict{Line: lineNo, IP: fields[0], Host: lower})
		}
	}
	return out
}

func coreSinkholeConflicts(lineNo int, fields []string) []Conflict {
	var out []Conflict
	for _, host := range fields[1:] {
		lower := strings.ToLower(host)
		if _, ok := coreSpotifyDomains[lower]; ok {
			out = append(out, Conflict{Line: lineNo, IP: fields[0], Host: lower})
		}
	}
	return out
}

func findMixedBlockConflicts(lines []string) []Conflict {
	entries, found := extractBlockEntries(lines, BeginMarker, EndMarker)
	if !found {
		entries, _ = extractBlockEntries(lines, legacyBeginMarker, legacyEndMarker)
	}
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
