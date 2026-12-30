package hosts

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"
)

// AlreadyMatches reports whether hostsPath exists, is readable, and every
// domain in passedDomains resolves (by Windows first-occurrence semantics) to ip.
func AlreadyMatches(hostsPath, ip string, passedDomains []string) bool {
	want, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil || len(passedDomains) == 0 {
		return false
	}
	raw, _, err := readRegularFileLimited(hostsPath, maxHostsBytes)
	if err != nil {
		return false
	}
	body, _ := stripBOM(string(raw))
	first := firstOccurrenceMap(splitLines(body))
	for _, domain := range passedDomains {
		got, ok := first[strings.ToLower(strings.TrimSpace(domain))]
		if !ok || got != want.Unmap() {
			return false
		}
	}
	return true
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
// to ip. Otherwise it writes the immutable, latest and rotating backups (keeping
// the newest keepBackups rotating files) before the atomic rewrite.
func UpdateWithOptions(hostsPath, backupDir, ip string, passedDomains, managedHosts []string, keepBackups int, force bool) (bool, error) {
	cleanIP, err := validateIPv4(ip)
	if err != nil {
		return false, err
	}
	cleanDomains, err := validateDomains(passedDomains)
	if err != nil {
		return false, err
	}
	if !force && AlreadyMatches(hostsPath, cleanIP, cleanDomains) {
		return false, nil
	}
	raw, perm, err := readHostsFile(hostsPath)
	if err != nil {
		return false, err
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

// Conflict describes a non-sinkhole hosts line outside the managed block that
// maps one of the managed hostnames.
type Conflict struct {
	Line int
	IP   string
	Host string
}

// FindConflicts returns non-sinkhole entries for managedHosts found outside the
// Spotify-ipfinder (and legacy) marker blocks. A missing hosts file yields no
// conflicts.
func FindConflicts(hostsPath string, managedHosts []string) ([]Conflict, error) {
	raw, _, err := readRegularFileLimited(hostsPath, maxHostsBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read hosts %s: %w", hostsPath, err)
	}
	managed := make(map[string]struct{}, len(managedHosts))
	for _, h := range managedHosts {
		managed[strings.ToLower(strings.TrimSpace(h))] = struct{}{}
	}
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
	return out, nil
}

func lineConflicts(lineNo int, line string, managed map[string]struct{}) []Conflict {
	active, _, _ := strings.Cut(line, "#")
	fields := strings.Fields(active)
	if len(fields) < 2 || isSinkholeIP(fields[0]) {
		return nil
	}
	var out []Conflict
	for _, host := range fields[1:] {
		if _, ok := managed[strings.ToLower(host)]; ok {
			out = append(out, Conflict{Line: lineNo, IP: fields[0], Host: strings.ToLower(host)})
		}
	}
	return out
}
