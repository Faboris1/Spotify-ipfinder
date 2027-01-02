package hosts

import (
	"errors"
	"fmt"
	"net/netip"
	"runtime"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

func validateIPv4(ip string) (string, error) {
	if ip == "" {
		return "", errors.New("invalid ip: empty string")
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return "", fmt.Errorf("invalid ip %q: %w", ip, err)
	}
	if !addr.Is4() {
		return "", fmt.Errorf("invalid ip %q: must be IPv4", ip)
	}
	if !iputil.IsPublicIPv4(addr) {
		return "", fmt.Errorf("invalid ip %q: must be a public IPv4 address", ip)
	}
	return addr.String(), nil
}

func validateDomains(domains []string) ([]string, error) {
	if len(domains) == 0 {
		return nil, errors.New("passedDomains must not be empty")
	}
	seen := make(map[string]struct{}, len(domains))
	out := make([]string, 0, len(domains))
	for _, d := range domains {
		if err := validateHostname(d); err != nil {
			return nil, fmt.Errorf("invalid domain %q: %w", d, err)
		}
		lower := strings.ToLower(d)
		if _, ok := seen[lower]; ok {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, lower)
	}
	return out, nil
}

func validateHostname(host string) error {
	if host == "" {
		return errors.New("empty hostname")
	}
	if len(host) > 253 {
		return errors.New("hostname exceeds 253 characters")
	}
	if host[0] == '.' || host[len(host)-1] == '.' {
		return errors.New("leading or trailing dot not allowed")
	}
	if addr, err := netip.ParseAddr(host); err == nil && addr.Is4() {
		return errors.New("IPv4 literal not allowed as hostname")
	}
	for i := range len(host) {
		if !isHostnameChar(host[i]) {
			return fmt.Errorf("invalid character %q", host[i])
		}
	}
	return validateHostnameLabels(host)
}

func isHostnameChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '.'
}

func validateHostnameLabels(host string) error {
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 {
			return errors.New("empty label")
		}
		if len(label) > 63 {
			return errors.New("label exceeds 63 characters")
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return errors.New("label cannot start or end with hyphen")
		}
	}
	return nil
}

func stripBOM(content string) (string, bool) {
	if strings.HasPrefix(content, utf8BOM) {
		return content[len(utf8BOM):], true
	}
	return content, false
}

func detectEOL(content string) string {
	if strings.Contains(content, "\r\n") {
		return "\r\n"
	}
	if strings.Contains(content, "\n") {
		return "\n"
	}
	if runtime.GOOS == "windows" {
		return "\r\n"
	}
	return "\n"
}

func splitLines(content string) []string {
	if content == "" {
		return nil
	}
	est := strings.Count(content, "\n") + 1
	lines := make([]string, 0, est)
	lines = appendLines(lines, content)
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func appendLines(dst []string, content string) []string {
	start := 0
	for i := 0; i < len(content); i++ {
		switch content[i] {
		case '\r':
			dst = append(dst, content[start:i])
			if i+1 < len(content) && content[i+1] == '\n' {
				i++
			}
			start = i + 1
		case '\n':
			dst = append(dst, content[start:i])
			start = i + 1
		}
	}
	return append(dst, content[start:])
}

func trimTrailingBlankLines(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func markManagedBlocks(lines []string) []bool {
	type markerEntry struct {
		idx    int
		legacy bool
	}
	drop := make([]bool, len(lines))
	stack := make([]markerEntry, 0, 2)
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch trimmed {
		case BeginMarker:
			stack = append(stack, markerEntry{idx: i, legacy: false})
		case legacyBeginMarker:
			stack = append(stack, markerEntry{idx: i, legacy: true})
		case EndMarker, legacyEndMarker:
			isLegacy := trimmed == legacyEndMarker
			stack = closeMarker(drop, stack, i, isLegacy)
		}
	}
	// Only drop unclosed BEGIN marker lines themselves so user entries below survive.
	for _, entry := range stack {
		drop[entry.idx] = true
	}
	return drop
}

func closeMarker[T interface {
	~struct {
		idx    int
		legacy bool
	}
}](drop []bool, stack []T, endIdx int, isLegacy bool) []T {
	type marker = struct {
		idx    int
		legacy bool
	}
	for k := len(stack) - 1; k >= 0; k-- {
		m := marker(stack[k])
		if m.legacy == isLegacy {
			for j := m.idx; j <= endIdx; j++ {
				drop[j] = true
			}
			return stack[:k]
		}
	}
	drop[endIdx] = true
	return stack
}

// stripManagedContent removes paired BEGIN..END marker blocks (including legacy
// zapret-spotify-ipfinder markers; unclosed BEGIN or orphan END marker lines
// are removed individually without swallowing user entries below them) and strips
// non-adblock host entries in managedHosts.
func stripManagedContent(content string, managedHosts []string) (kept []string, expected []string, modified bool) {
	content, _ = stripBOM(content)
	return stripManagedLines(splitLines(content), managedHosts)
}

func stripManagedLines(lines []string, managedHosts []string) (kept []string, expected []string, modified bool) {
	managed := makeDomainSet(managedHosts)
	drop := markManagedBlocks(lines)

	kept = make([]string, 0, len(lines))
	expected = make([]string, 0, len(lines))
	for i, line := range lines {
		if drop[i] {
			modified = true
			continue
		}
		rewritten, keep, removed := filterManagedLine(line, managed)
		if removed {
			modified = true
		}
		if !keep {
			continue
		}
		kept = append(kept, rewritten)
		if strings.TrimSpace(rewritten) != "" {
			expected = append(expected, rewritten)
		}
	}
	return kept, expected, modified
}

func filterManagedLine(line string, managed map[string]struct{}) (string, bool, bool) {
	if len(managed) == 0 {
		return line, true, false
	}
	active, comment, hasComment := strings.Cut(line, "#")
	fields := strings.Fields(active)
	if len(fields) < 2 || isSinkholeIP(fields[0]) {
		return line, true, false
	}
	remaining := make([]string, 0, len(fields)-1)
	removedAny := false
	for _, host := range fields[1:] {
		if _, isManaged := lookupWantedHost(host, managed); isManaged {
			removedAny = true
			continue
		}
		remaining = append(remaining, host)
	}
	if !removedAny {
		return line, true, false
	}
	if len(remaining) == 0 {
		return "", false, true
	}
	rebuilt := fields[0] + " " + strings.Join(remaining, " ")
	if hasComment {
		rebuilt += " #" + comment
	}
	return rebuilt, true, true
}

func lookupWantedHost(host string, wanted map[string]struct{}) (string, bool) {
	if len(host) == 0 || len(wanted) == 0 {
		return "", false
	}
	if len(host) <= 253 {
		var buf [253]byte
		upper := false
		for i := range len(host) {
			c := host[i]
			if c >= 0x80 {
				lower := strings.ToLower(host)
				_, ok := wanted[lower]
				return lower, ok
			}
			if c >= 'A' && c <= 'Z' {
				buf[i] = c + ('a' - 'A')
				upper = true
			} else {
				buf[i] = c
			}
		}
		if !upper {
			_, ok := wanted[host]
			return host, ok
		}
		if _, ok := wanted[string(buf[:len(host)])]; ok {
			return string(buf[:len(host)]), true
		}
		return "", false
	}
	lower := strings.ToLower(host)
	_, ok := wanted[lower]
	return lower, ok
}

var (
	sinkholeV4Zero = netip.MustParseAddr("0.0.0.0")
	sinkholeV4Loop = netip.MustParseAddr("127.0.0.1")
	sinkholeV6Zero = netip.MustParseAddr("::")
	sinkholeV6Loop = netip.MustParseAddr("::1")
)

func isSinkholeAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr == sinkholeV4Zero || addr == sinkholeV4Loop || addr == sinkholeV6Zero || addr == sinkholeV6Loop
}

func isSinkholeIP(token string) bool {
	addr, err := netip.ParseAddr(token)
	if err != nil {
		return false
	}
	return isSinkholeAddr(addr)
}

func verifyPreserved(expected, output []string) error {
	if len(expected) == 0 {
		return nil
	}
	counts := make(map[string]int, len(output))
	for _, line := range output {
		if strings.TrimSpace(line) != "" {
			counts[line]++
		}
	}
	for _, line := range expected {
		if counts[line] <= 0 {
			return fmt.Errorf("sanity check failed: expected preserved line missing: %q", line)
		}
		counts[line]--
	}
	return nil
}
