package hosts

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const likedCoverDomain = "misc.scdn.co"

// Status summarizes the active managed routing block in hosts and backup presence.
type Status struct {
	Active          bool
	IP              string
	Domains         []string
	DomainIPs       map[string]string
	HasLikedCover   bool
	HasOrigBackup   bool
	HasLatestBackup bool
	Shadowed        bool
	MixedIPs        bool
	HostsPath       string
}

type blockEntry struct {
	line    int
	ip      string
	addr    netip.Addr
	domains []string
}

// ReadStatus inspects backupDir and hostsPath and returns the active managed
// routing status without modifying either location.
func ReadStatus(hostsPath, backupDir string) (Status, error) {
	st := Status{HostsPath: hostsPath}
	if backupDir != "" {
		st.HasOrigBackup = regularFileExists(filepath.Join(backupDir, OrigBackupName))
		st.HasLatestBackup = regularFileExists(filepath.Join(backupDir, latestBackupName))
	}

	raw, _, err := readRegularFileLimited(hostsPath, maxHostsBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st, nil
		}
		return st, fmt.Errorf("read hosts %s: %w", hostsPath, err)
	}

	body, _ := stripBOM(string(raw))
	lines := splitLines(body)
	modern, foundModern := extractBlockEntries(lines, BeginMarker, EndMarker)
	legacy, foundLegacy := extractBlockEntries(lines, legacyBeginMarker, legacyEndMarker)
	entries := modern
	if !foundModern {
		entries = legacy
	}
	applyBlockEntries(&st, entries)
	if foundModern && foundLegacy && hasMixedAcrossBlocks(modern, legacy) {
		st.MixedIPs = true
	}
	if len(st.Domains) > 0 {
		wanted := makeDomainSet(st.Domains)
		st.Shadowed = hasShadowedEntry(entries, firstOccurrenceMapFiltered(lines, wanted))
	}
	return st, nil
}

func hasMixedAcrossBlocks(modern, legacy []blockEntry) bool {
	if len(modern) == 0 || len(legacy) == 0 {
		return false
	}
	base := modern[0].addr
	for _, e := range legacy {
		if e.addr != base {
			return true
		}
	}
	return false
}

func regularFileExists(path string) bool {
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular()
}

func extractAllManagedBlockEntries(lines []string) (entries []blockEntry, hasModern, hasLegacy bool) {
	modern, foundModern := extractBlockEntries(lines, BeginMarker, EndMarker)
	legacy, foundLegacy := extractBlockEntries(lines, legacyBeginMarker, legacyEndMarker)
	if foundModern {
		entries = append(entries, modern...)
	}
	if foundLegacy {
		entries = append(entries, legacy...)
	}
	return entries, foundModern, foundLegacy
}

func extractBlockEntries(lines []string, beginMarker, endMarker string) ([]blockEntry, bool) {
	var (
		entries []blockEntry
		pending []blockEntry
		inBlock bool
		found   bool
	)
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch trimmed {
		case beginMarker:
			inBlock = true
			pending = nil
		case endMarker:
			if inBlock {
				entries = append(entries, pending...)
				pending = nil
				inBlock = false
				found = true
			}
		default:
			if !inBlock {
				continue
			}
			if entry, ok := parseBlockEntry(i+1, line); ok {
				pending = append(pending, entry)
			}
		}
	}
	return entries, found
}

func parseBlockEntry(lineNo int, line string) (blockEntry, bool) {
	active, _, _ := strings.Cut(line, "#")
	fields := strings.Fields(active)
	if len(fields) < 2 {
		return blockEntry{}, false
	}
	addr, err := netip.ParseAddr(fields[0])
	if err != nil {
		return blockEntry{}, false
	}
	domains := make([]string, 0, len(fields)-1)
	for _, d := range fields[1:] {
		domains = append(domains, strings.ToLower(d))
	}
	return blockEntry{line: lineNo, ip: addr.String(), addr: addr.Unmap(), domains: domains}, true
}

func applyBlockEntries(st *Status, entries []blockEntry) {
	if len(entries) == 0 {
		return
	}
	var firstAddr netip.Addr
	hasFirstAddr := false
	seen := make(map[string]struct{}, len(entries))
	domainIPs := make(map[string]string, len(entries))
	counts := make(map[string]int)
	var ipOrder []string
	for _, entry := range entries {
		if !hasFirstAddr {
			firstAddr = entry.addr
			hasFirstAddr = true
		} else if entry.addr != firstAddr {
			st.MixedIPs = true
		}
		for _, domain := range entry.domains {
			if _, ok := seen[domain]; ok {
				continue
			}
			seen[domain] = struct{}{}
			st.Domains = append(st.Domains, domain)
			domainIPs[domain] = entry.ip
			if domain == likedCoverDomain {
				st.HasLikedCover = true
			}
			if counts[entry.ip] == 0 {
				ipOrder = append(ipOrder, entry.ip)
			}
			counts[entry.ip]++
		}
	}
	st.IP = selectPrimaryIP(entries[0].ip, domainIPs, ipOrder, counts)
	if len(st.Domains) > 0 {
		st.Active = true
		st.DomainIPs = domainIPs
	}
}

func primaryBlockIP(entries []blockEntry) string {
	byDomain := make(map[string]string, len(entries))
	counts := make(map[string]int)
	var ipOrder []string
	for _, entry := range entries {
		for _, domain := range entry.domains {
			if _, seen := byDomain[domain]; seen {
				continue
			}
			byDomain[domain] = entry.ip
			if counts[entry.ip] == 0 {
				ipOrder = append(ipOrder, entry.ip)
			}
			counts[entry.ip]++
		}
	}
	return selectPrimaryIP(entries[0].ip, byDomain, ipOrder, counts)
}

func selectPrimaryIP(fallback string, byDomain map[string]string, ipOrder []string, counts map[string]int) string {
	if ip, ok := byDomain["api.spotify.com"]; ok {
		return ip
	}
	if ip, ok := byDomain["open.spotify.com"]; ok {
		return ip
	}
	bestIP := fallback
	bestCount := 0
	for _, ip := range ipOrder {
		if counts[ip] > bestCount {
			bestIP = ip
			bestCount = counts[ip]
		}
	}
	return bestIP
}

func hasShadowedEntry(entries []blockEntry, first map[string]netip.Addr) bool {
	for _, entry := range entries {
		for _, domain := range entry.domains {
			if got, ok := first[domain]; ok && got != entry.addr {
				return true
			}
		}
	}
	return false
}
