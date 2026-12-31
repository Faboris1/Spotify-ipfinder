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

	entries, found := extractBlockEntries(lines, BeginMarker, EndMarker)
	if !found {
		entries, _ = extractBlockEntries(lines, legacyBeginMarker, legacyEndMarker)
	}
	applyBlockEntries(&st, entries)
	st.Shadowed = hasShadowedEntry(entries, firstOccurrenceMap(lines))
	return st, nil
}

func regularFileExists(path string) bool {
	if rp, err := winutil.IsReparsePoint(path); err != nil || rp {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular()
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
	seen := make(map[string]struct{})
	domainIPs := make(map[string]string, len(entries))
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
		}
	}
	st.IP = primaryBlockIP(entries)
	if len(st.Domains) > 0 {
		st.Active = true
		st.DomainIPs = domainIPs
	}
}

func primaryBlockIP(entries []blockEntry) string {
	byDomain := make(map[string]string)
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
	if ip, ok := byDomain["api.spotify.com"]; ok {
		return ip
	}
	if ip, ok := byDomain["open.spotify.com"]; ok {
		return ip
	}
	bestIP := entries[0].ip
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
