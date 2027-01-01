// Package iputil validates, filters, and parses public IPv4 candidate addresses.
package iputil

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	utf8BOM            = "\xef\xbb\xbf"
	maxCandidatesBytes = 10 << 20 // 10 MB
)

// nonPublicIPv4Prefixes lists all IPv4 ranges that must never be probed as public hosts.
var nonPublicIPv4Prefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "This network" (RFC 1122)
	netip.MustParsePrefix("10.0.0.0/8"),      // Private-Use (RFC 1918)
	netip.MustParsePrefix("100.64.0.0/10"),   // Shared Address Space / CGNAT (RFC 6598)
	netip.MustParsePrefix("127.0.0.0/8"),     // Loopback (RFC 1122)
	netip.MustParsePrefix("169.254.0.0/16"),  // Link-Local (RFC 3927)
	netip.MustParsePrefix("172.16.0.0/12"),   // Private-Use (RFC 1918)
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF Protocol Assignments (RFC 6890)
	netip.MustParsePrefix("192.0.2.0/24"),    // Documentation TEST-NET-1 (RFC 5737)
	netip.MustParsePrefix("192.88.99.0/24"),  // 6to4 Relay Anycast deprecated (RFC 7526)
	netip.MustParsePrefix("192.168.0.0/16"),  // Private-Use (RFC 1918)
	netip.MustParsePrefix("198.18.0.0/15"),   // Benchmarking (RFC 2544)
	netip.MustParsePrefix("198.51.100.0/24"), // Documentation TEST-NET-2 (RFC 5737)
	netip.MustParsePrefix("203.0.113.0/24"),  // Documentation TEST-NET-3 (RFC 5737)
	netip.MustParsePrefix("224.0.0.0/4"),     // Multicast (RFC 5771)
	netip.MustParsePrefix("240.0.0.0/4"),     // Reserved for Future Use, incl. 255.255.255.255/32 (RFC 1112)
}

// IsPublicIPv4 reports whether addr is a valid, unmapped public IPv4 address.
// IPv6 addresses and IPv4-in-IPv6 mapped addresses are explicitly rejected.
func IsPublicIPv4(addr netip.Addr) bool {
	if !addr.Is4() {
		return false
	}
	for _, prefix := range nonPublicIPv4Prefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

// ParseIPv4 trims surrounding whitespace and parses a strict unmapped IPv4 address.
func ParseIPv4(s string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || !addr.Is4() {
		return netip.Addr{}, false
	}
	return addr, true
}

// ParseIPv4Candidates reads lines from r (supporting arbitrarily long lines),
// strips a single leading UTF-8 BOM on line 1 and '#' comments, extracts the first
// whitespace-delimited token per line, keeps only valid public IPv4 addresses,
// and deduplicates them preserving order.
// Errors and inputs exceeding 10 MB are ignored; use ParseIPv4CandidatesErr to inspect them.
func ParseIPv4Candidates(r io.Reader) []string {
	ips, _ := ParseIPv4CandidatesErr(r)
	return ips
}

// ParseIPv4CandidatesErr is like ParseIPv4Candidates but enforces a 10 MB read cap
// and returns any non-EOF read error.
func ParseIPv4CandidatesErr(r io.Reader) ([]string, error) {
	if r == nil {
		return nil, nil
	}

	br := bufio.NewReader(io.LimitReader(r, maxCandidatesBytes+1))
	seen := make(map[netip.Addr]struct{})
	var out []string
	var totalBytes int64
	firstLine := true

	for {
		line, err := br.ReadString('\n')
		totalBytes += int64(len(line))
		if totalBytes > maxCandidatesBytes {
			return nil, fmt.Errorf("candidate input exceeds %d bytes", maxCandidatesBytes)
		}
		if len(line) > 0 {
			if firstLine {
				line = strings.TrimPrefix(line, utf8BOM)
				firstLine = false
			}
			if idx := strings.IndexByte(line, '#'); idx >= 0 {
				line = line[:idx]
			}
			if tok := firstToken(line); tok != "" {
				if addr, ok := ParseIPv4(tok); ok && IsPublicIPv4(addr) {
					if _, exists := seen[addr]; !exists {
						seen[addr] = struct{}{}
						out = append(out, addr.String())
					}
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
	}

	return out, nil
}

// firstToken returns the first Unicode-whitespace-delimited token in s without
// allocating a slice like strings.Fields does.
func firstToken(s string) string {
	start := 0
	for start < len(s) {
		b := s[start]
		if b < utf8.RuneSelf {
			if b != ' ' && b != '\t' && b != '\n' && b != '\r' && b != '\v' && b != '\f' {
				break
			}
			start++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[start:])
		if !unicode.IsSpace(r) {
			break
		}
		start += size
	}
	if start >= len(s) {
		return ""
	}
	end := start
	for end < len(s) {
		b := s[end]
		if b < utf8.RuneSelf {
			if b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f' {
				break
			}
			end++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[end:])
		if unicode.IsSpace(r) {
			break
		}
		end += size
	}
	return s[start:end]
}
