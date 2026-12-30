package hosts

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"
)

var coreSpotifyDomains = map[string]struct{}{
	"open.spotify.com":     {},
	"api.spotify.com":      {},
	"accounts.spotify.com": {},
	"misc.scdn.co":         {},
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
	want, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil || len(passedDomains) == 0 {
		return false
	}
	raw, _, err := readRegularFileLimited(hostsPath, maxHostsBytes)
	if err != nil {
		return false
	}
	body, _ := stripBOM(string(raw))
	return linesMatchDomains(splitLines(body), want.Unmap(), passedDomains, managedHosts)
}

func linesMatchDomains(lines []string, want netip.Addr, passedDomains, managedHosts []string) bool {
	first := firstOccurrenceMap(lines)
	blockMap, mixed := managedBlockEffectiveMap(lines)
	if mixed {
		return false
	}
	drop := markManagedBlocks(lines)
	checkSet := makeDomainSet(passedDomains)
	for _, h := range managedHosts {
		checkSet[strings.ToLower(strings.TrimSpace(h))] = struct{}{}
	}
	if hasNonSinkholeConflictOutside(lines, drop, checkSet, want) {
		return false
	}
	for _, domain := range passedDomains {
		key := strings.ToLower(strings.TrimSpace(domain))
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

func hasNonSinkholeConflictOutside(lines []string, drop []bool, domains map[string]struct{}, want netip.Addr) bool {
	for i, line := range lines {
		if drop[i] {
			continue
		}
		for _, c := range lineNonSinkholeConflicts(i+1, line, domains) {
			if addr, err := netip.ParseAddr(c.IP); err != nil || addr.Unmap() != want {
				return true
			}
		}
	}
	return false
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
	cleanIP, err := validateIPv4(ip)
	if err != nil {
		return false, err
	}
	cleanDomains, err := validateDomains(passedDomains)
	if err != nil {
		return false, err
	}
	raw, perm, err := readHostsFile(hostsPath)
	if err != nil {
		return false, err
	}
	if !force {
		want, _ := netip.ParseAddr(cleanIP)
		body, _ := stripBOM(string(raw))
		if linesMatchDomains(splitLines(body), want.Unmap(), cleanDomains, managedHosts) {
			return false, nil
		}
	}
	if err := ensureBackups(backupDir, raw); err != nil {
		return false, err
	}
	if err := writeRotatingBackup(backupDir, raw, time.Now(), keepBackups); err != nil {
		return false, err
	}
	out, err := buildUpdatedHosts(raw, cleanIP, cleanDomains, managedHosts)
	if err != nil {
		return false, err
	}
	if err := atomicWriteFile(hostsPath, out, perm); err != nil {
		return false, err
	}
	return true, nil
}

func buildUpdatedHosts(raw []byte, cleanIP string, cleanDomains, managedHosts []string) ([]byte, error) {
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
		outLines = append(outLines, cleanIP+" "+domain)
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
	baseAddr := entries[0].addr
	var out []Conflict
	for _, e := range entries[1:] {
		if e.addr == baseAddr {
			continue
		}
		for _, host := range e.domains {
			out = append(out, Conflict{Line: e.line, IP: e.ip, Host: host})
		}
	}
	return out
}
