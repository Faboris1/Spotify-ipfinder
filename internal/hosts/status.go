package hosts

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

const likedCoverDomain = "misc.scdn.co"

// Status summarizes the active managed routing block in hosts and backup presence.
type Status struct {
	Active          bool
	IP              string
	Domains         []string
	HasLikedCover   bool
	HasOrigBackup   bool
	HasLatestBackup bool
	HostsPath       string
}

type blockEntry struct {
	ip      string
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
	return st, nil
}

func regularFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func extractBlockEntries(lines []string, beginMarker, endMarker string) ([]blockEntry, bool) {
	var (
		entries []blockEntry
		pending []blockEntry
		inBlock bool
		found   bool
	)
	for _, line := range lines {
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
			if entry, ok := parseBlockEntry(line); ok {
				pending = append(pending, entry)
			}
		}
	}
	return entries, found
}

func parseBlockEntry(line string) (blockEntry, bool) {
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
	return blockEntry{ip: addr.String(), domains: domains}, true
}

func applyBlockEntries(st *Status, entries []blockEntry) {
	if len(entries) == 0 {
		return
	}
	seen := make(map[string]struct{})
	for _, entry := range entries {
		if st.IP == "" {
			st.IP = entry.ip
		}
		for _, domain := range entry.domains {
			if _, ok := seen[domain]; ok {
				continue
			}
			seen[domain] = struct{}{}
			st.Domains = append(st.Domains, domain)
			if domain == likedCoverDomain {
				st.HasLikedCover = true
			}
		}
	}
	if len(st.Domains) > 0 {
		st.Active = true
	}
}
