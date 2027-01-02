// Package iputil validates, filters, and parses public IPv4 candidate addresses.
package iputil

import (
	"bufio"
	"bytes"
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

var utf8BOMBytes = []byte(utf8BOM)

// IsPublicIPv4 reports whether addr is a valid, unmapped public IPv4 address.
// IPv6 addresses and IPv4-in-IPv6 mapped addresses are explicitly rejected.
// All 15 IANA RFC 6890 non-globally-reachable IPv4 ranges are rejected.
func IsPublicIPv4(addr netip.Addr) bool {
	if !addr.Is4() {
		return false
	}
	b := addr.As4()
	switch b[0] {
	case 0, 10, 127: // 0.0.0.0/8, 10.0.0.0/8, 127.0.0.0/8
		return false
	case 100:
		return b[1]&0xc0 != 64 // 100.64.0.0/10
	case 169:
		return b[1] != 254 // 169.254.0.0/16
	case 172:
		return b[1]&0xf0 != 16 // 172.16.0.0/12
	case 192:
		if b[1] == 168 { // 192.168.0.0/16
			return false
		}
		if b[1] == 0 && (b[2] == 0 || b[2] == 2) { // 192.0.0.0/24, 192.0.2.0/24
			return false
		}
		return b[1] != 88 || b[2] != 99 // 192.88.99.0/24
	case 198:
		if b[1]&0xfe == 18 { // 198.18.0.0/15
			return false
		}
		return b[1] != 51 || b[2] != 100 // 198.51.100.0/24
	case 203:
		return b[1] != 0 || b[2] != 113 // 203.0.113.0/24
	default:
		return b[0] < 224 // 224.0.0.0/4 multicast, 240.0.0.0/4 reserved incl. 255.255.255.255
	}
}

// ParseIPv4 trims surrounding whitespace and parses a strict unmapped IPv4 address.
func ParseIPv4(s string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || !addr.Is4() {
		return netip.Addr{}, false
	}
	return addr, true
}

// ParseIPv4CandidatesErr reads lines from r (supporting arbitrarily long lines),
// strips a single leading UTF-8 BOM on line 1 and '#' comments, extracts the first
// whitespace-delimited token per line, keeps only valid public IPv4 addresses,
// deduplicates them preserving order, enforces a 10 MB read cap, and returns
// any non-EOF read error.
func ParseIPv4CandidatesErr(r io.Reader) ([]string, error) {
	if r == nil {
		return nil, nil
	}
	br := bufio.NewReader(io.LimitReader(r, maxCandidatesBytes+1))
	seen := make(map[netip.Addr]struct{})
	var out []string
	var overflow []byte
	var totalBytes int64
	firstLine := true
	for {
		line, consumed, err := readCandidateLine(br, &overflow, maxCandidatesBytes-totalBytes)
		totalBytes += consumed
		if totalBytes > maxCandidatesBytes {
			return nil, fmt.Errorf("candidate input exceeds %d bytes", maxCandidatesBytes)
		}
		if len(line) > 0 {
			if firstLine {
				line = bytes.TrimPrefix(line, utf8BOMBytes)
				firstLine = false
			}
			if addr, ok := extractCandidateAddr(line); ok {
				if _, exists := seen[addr]; !exists {
					seen[addr] = struct{}{}
					out = append(out, addr.String())
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return nil, err
		}
	}
}

func readCandidateLine(br *bufio.Reader, overflow *[]byte, remaining int64) ([]byte, int64, error) {
	frag, err := br.ReadSlice('\n')
	if !errors.Is(err, bufio.ErrBufferFull) {
		return frag, int64(len(frag)), err
	}
	consumed := int64(len(frag))
	if consumed > remaining {
		return nil, consumed, nil
	}
	*overflow = append((*overflow)[:0], frag...)
	for errors.Is(err, bufio.ErrBufferFull) {
		frag, err = br.ReadSlice('\n')
		consumed += int64(len(frag))
		if consumed > remaining {
			return nil, consumed, nil
		}
		*overflow = append(*overflow, frag...)
	}
	return *overflow, consumed, err
}

func extractCandidateAddr(line []byte) (netip.Addr, bool) {
	if idx := bytes.IndexByte(line, '#'); idx >= 0 {
		line = line[:idx]
	}
	tok := firstTokenBytes(line)
	if len(tok) == 0 || len(tok) > 15 {
		return netip.Addr{}, false
	}
	addr, ok := parseIPv4Bytes(tok)
	if !ok || !IsPublicIPv4(addr) {
		return netip.Addr{}, false
	}
	return addr, true
}

// parseIPv4Bytes strictly parses dotted-quad IPv4 bytes without allocating.
// Rejects leading zeros, non-ASCII digits, trailing chars, and octets > 255.
func parseIPv4Bytes(b []byte) (netip.Addr, bool) {
	var octets [4]byte
	i := 0
	for part := range 4 {
		if part > 0 {
			if i >= len(b) || b[i] != '.' {
				return netip.Addr{}, false
			}
			i++
		}
		if i >= len(b) || b[i] < '0' || b[i] > '9' {
			return netip.Addr{}, false
		}
		val := int(b[i] - '0')
		i++
		if val == 0 {
			if i < len(b) && b[i] >= '0' && b[i] <= '9' {
				return netip.Addr{}, false
			}
		} else {
			for i < len(b) && b[i] >= '0' && b[i] <= '9' {
				val = val*10 + int(b[i]-'0')
				if val > 255 {
					return netip.Addr{}, false
				}
				i++
			}
		}
		octets[part] = byte(val)
	}
	if i != len(b) {
		return netip.Addr{}, false
	}
	return netip.AddrFrom4(octets), true
}

// firstTokenBytes returns the first Unicode-whitespace-delimited token in b
// without allocating.
func firstTokenBytes(b []byte) []byte {
	start := 0
	for start < len(b) {
		c := b[start]
		if c < utf8.RuneSelf {
			if !isASCIISpace(c) {
				break
			}
			start++
			continue
		}
		r, size := utf8.DecodeRune(b[start:])
		if !unicode.IsSpace(r) {
			break
		}
		start += size
	}
	if start >= len(b) {
		return nil
	}
	end := start
	for end < len(b) {
		c := b[end]
		if c < utf8.RuneSelf {
			if isASCIISpace(c) {
				break
			}
			end++
			continue
		}
		r, size := utf8.DecodeRune(b[end:])
		if unicode.IsSpace(r) {
			break
		}
		end += size
	}
	return b[start:end]
}

func isASCIISpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
}
