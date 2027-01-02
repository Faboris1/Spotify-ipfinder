package hosts

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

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
	cleanIP := strings.TrimSpace(defaultIP)
	defaultAddr, err := netip.ParseAddr(cleanIP)
	if err != nil || !defaultAddr.Is4() || !iputil.IsPublicIPv4(defaultAddr) || len(passedDomains) == 0 {
		return false
	}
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
	blockMap, mixed, coexistingLegacy, conflictingDup := managedBlockEffectiveMap(lines)
	if coexistingLegacy || conflictingDup || len(blockMap) == 0 || len(blockMap) != len(expected) {
		return false
	}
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
	first := firstOccurrenceMapFiltered(lines, makeDomainSet(order))
	return allExpectedMatch(order, expected, blockMap, first)
}

func allExpectedMatch(order []string, expected, blockMap, first map[string]netip.Addr) bool {
	for _, key := range order {
		want := expected[key]
		bIP, inBlock := blockMap[key]
		if !inBlock || bIP != want {
			return false
		}
		got, ok := first[key]
		if !ok {
			return false
		}
		if got == want || isSinkholeAddr(got) {
			continue
		}
		return false
	}
	return true
}

func buildExpectedAddrMap(defaultAddr netip.Addr, passedDomains []string, domainOverrides map[string]string) (map[string]netip.Addr, []string, error) {
	expected := make(map[string]netip.Addr, len(passedDomains)+len(domainOverrides))
	order := make([]string, 0, len(passedDomains)+len(domainOverrides))
	for _, d := range passedDomains {
		if err := validateHostname(d); err != nil {
			return nil, nil, err
		}
		key := strings.ToLower(d)
		if _, seen := expected[key]; !seen {
			expected[key] = defaultAddr
			order = append(order, key)
		}
	}
	if len(domainOverrides) == 0 {
		return expected, order, nil
	}
	return mergeExpectedOverrides(expected, order, domainOverrides)
}

func mergeExpectedOverrides(expected map[string]netip.Addr, order []string, domainOverrides map[string]string) (map[string]netip.Addr, []string, error) {
	keys := sortedKeys(domainOverrides)
	seenOverride := make(map[string]string, len(keys))
	for _, rawKey := range keys {
		key := strings.ToLower(strings.TrimSpace(rawKey))
		if err := validateHostname(key); err != nil {
			return nil, nil, err
		}
		if prev, dup := seenOverride[key]; dup {
			return nil, nil, fmt.Errorf("duplicate override domain %q (conflicts with %q)", rawKey, prev)
		}
		seenOverride[key] = rawKey
		addr, err := netip.ParseAddr(strings.TrimSpace(domainOverrides[rawKey]))
		if err != nil || !addr.Is4() || !iputil.IsPublicIPv4(addr) {
			return nil, nil, fmt.Errorf("invalid override ip for %q", rawKey)
		}
		if _, inPassed := expected[key]; !inPassed {
			if !domains.IsSpotifyHostname(key) {
				return nil, nil, fmt.Errorf("override domain %q is not a Spotify hostname", key)
			}
			order = append(order, key)
		}
		expected[key] = addr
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

func managedBlockEffectiveMap(lines []string) (out map[string]netip.Addr, mixed, coexistingLegacy, conflictingDup bool) {
	entries, hasModern, hasLegacy := extractAllManagedBlockEntries(lines)
	if len(entries) == 0 {
		return nil, false, hasModern && hasLegacy, false
	}
	coexistingLegacy = hasModern && hasLegacy
	out = make(map[string]netip.Addr, len(entries))
	firstIP := entries[0].addr
	for _, e := range entries {
		if e.addr != firstIP {
			mixed = true
		}
		for _, d := range e.domains {
			if prev, seen := out[d]; seen {
				if prev != e.addr {
					conflictingDup = true
				}
				continue
			}
			out[d] = e.addr
		}
	}
	return out, mixed, coexistingLegacy, conflictingDup
}

func makeDomainSet(hosts []string) map[string]struct{} {
	set := make(map[string]struct{}, len(hosts))
	for _, d := range hosts {
		if key := strings.ToLower(strings.TrimSpace(d)); key != "" {
			set[key] = struct{}{}
		}
	}
	return set
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func firstOccurrenceMapFiltered(lines []string, wanted map[string]struct{}) map[string]netip.Addr {
	if len(wanted) == 0 {
		return nil
	}
	first := make(map[string]netip.Addr, len(wanted))
	for _, line := range lines {
		active, _, _ := strings.Cut(line, "#")
		fields := strings.Fields(active)
		if len(fields) < 2 {
			continue
		}
		matched := false
		for _, host := range fields[1:] {
			if _, ok := lookupWantedHost(host, wanted); ok {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		addr, err := netip.ParseAddr(fields[0])
		if err != nil {
			continue
		}
		unmapped := addr.Unmap()
		for _, host := range fields[1:] {
			if key, ok := lookupWantedHost(host, wanted); ok {
				if _, seen := first[key]; !seen {
					first[key] = unmapped
				}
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
	if backupDir == "" {
		return false, errors.New("backupDir must not be empty")
	}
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
	var changed bool
	err = withHostsLock(hostsPath, func() error {
		var opErr error
		changed, opErr = updateDomainIPsLocked(hostsPath, backupDir, cleanIP, mergedDomains, cleanOverrides, managedHosts, keepBackups, force)
		return opErr
	})
	return changed, err
}

func updateDomainIPsLocked(hostsPath, backupDir, cleanIP string, mergedDomains []string, cleanOverrides map[string]string, managedHosts []string, keepBackups int, force bool) (bool, error) {
	raw, perm, err := readHostsFile(hostsPath)
	if err != nil {
		return false, err
	}
	body, hasBOM := stripBOM(string(raw))
	eol := detectEOL(body)
	lines := splitLines(body)
	if !force {
		defaultAddr, _ := netip.ParseAddr(cleanIP)
		expected, order, _ := buildExpectedAddrMap(defaultAddr, mergedDomains, cleanOverrides)
		if linesMatchDomainMap(lines, defaultAddr, expected, order, managedHosts) {
			return false, nil
		}
	}
	out, err := buildUpdatedHostsFromLines(lines, eol, hasBOM, cleanIP, mergedDomains, cleanOverrides, managedHosts)
	if err != nil {
		return false, err
	}
	if err := ensureBackups(backupDir, raw); err != nil {
		return false, err
	}
	if err := writeRotatingBackup(backupDir, raw, time.Now().UTC(), keepBackups); err != nil {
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
	keys := sortedKeys(overrides)
	cleanOverrides := make(map[string]string, len(overrides))
	seenOverride := make(map[string]string, len(overrides))
	merged := slices.Clone(cleanDomains)
	for _, rawKey := range keys {
		key := strings.ToLower(strings.TrimSpace(rawKey))
		if err := validateHostname(key); err != nil {
			return nil, nil, fmt.Errorf("invalid override domain %q: %w", rawKey, err)
		}
		if prev, dup := seenOverride[key]; dup {
			return nil, nil, fmt.Errorf("duplicate override domain %q (conflicts with %q)", rawKey, prev)
		}
		seenOverride[key] = rawKey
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

func buildUpdatedHostsMap(raw []byte, cleanIP string, cleanDomains []string, overrides map[string]string, managedHosts []string) ([]byte, error) {
	body, hasBOM := stripBOM(string(raw))
	eol := detectEOL(body)
	return buildUpdatedHostsFromLines(splitLines(body), eol, hasBOM, cleanIP, cleanDomains, overrides, managedHosts)
}

func buildUpdatedHostsFromLines(lines []string, eol string, hasBOM bool, cleanIP string, cleanDomains []string, overrides map[string]string, managedHosts []string) ([]byte, error) {
	kept, expected, _ := stripManagedLines(lines, managedHosts)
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
	return joinHostsOutput(outLines, eol, hasBOM), nil
}
