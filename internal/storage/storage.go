package storage

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/fsutil"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

const maxIPsBytes = 10 << 20

// ResultEntry stores the probe outcome for a single candidate IP.
// Note: intentionally has no json struct tags to preserve PascalCase serialization in results.json.
type ResultEntry struct {
	IP            string
	PassedCount   int
	TotalDomains  int
	Latency       time.Duration
	LatencyFailed bool
	Working       bool
	PassedDomains []string
	FailedDomains []string
}

type workingItem struct {
	ip     string
	passed int
	total  int
	ping   string
}

func parsePublicIPv4Token(raw string) (string, bool) {
	addr, ok := iputil.ParseIPv4(raw)
	if !ok || !iputil.IsPublicIPv4(addr) {
		return "", false
	}
	return addr.String(), true
}

// FormatLatency formats a probe latency duration for reports and console output.
func FormatLatency(d time.Duration, failed bool) string {
	if failed {
		return i18n.T("storage.latency.error")
	}
	if d < 0 {
		d = 0
	}
	if d > 0 && d < time.Millisecond {
		return i18n.T("storage.latency.subms")
	}
	return i18n.Tf("storage.latency.ms", d.Milliseconds())
}

func filterUniquePublicIPv4(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		ip, ok := parsePublicIPv4Token(strings.TrimSpace(raw))
		if !ok {
			continue
		}
		if _, dup := seen[ip]; dup {
			continue
		}
		seen[ip] = struct{}{}
		out = append(out, ip)
	}
	return out
}

// LoadIPs reads public IPv4 addresses from path, stripping a leading UTF-8 BOM
// and # comments, extracting the first whitespace-delimited token per line,
// filtering non-public RFC ranges, and deduplicating while preserving order.
// A missing file returns an empty slice with a nil error.
func LoadIPs(path string) ([]string, error) {
	f, _, err := fsutil.OpenRegularFileLimited(path, maxIPsBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("open ips file %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	ips, err := iputil.ParseIPv4CandidatesErr(f)
	if err != nil {
		return nil, fmt.Errorf("read ips file %s: %w", path, err)
	}
	if ips == nil {
		return []string{}, nil
	}
	return ips, nil
}

// SaveIPs atomically writes deduplicated public IPv4 addresses to path.
// When working contains no valid IPs, existing is preserved and path is never wiped.
// When pruneDead is true and working has valid IPs, path is replaced with working.
// When pruneDead is false, new valid working IPs are appended to existing.
func SaveIPs(path string, existing, working []string, pruneDead bool) error {
	target := mergeIPTargets(existing, working, pruneDead)
	if len(target) == 0 {
		return nil
	}
	var buf bytes.Buffer
	buf.Grow(len(target) * 16)
	for _, ip := range target {
		buf.WriteString(ip)
		buf.WriteByte('\n')
	}
	return writeStorageFile(path, buf.Bytes())
}

func mergeIPTargets(existing, working []string, pruneDead bool) []string {
	validExisting := filterUniquePublicIPv4(existing)
	validWorking := filterUniquePublicIPv4(working)
	if len(validWorking) == 0 {
		return validExisting
	}
	if pruneDead {
		return validWorking
	}
	seen := make(map[string]struct{}, len(validExisting)+len(validWorking))
	target := make([]string, 0, len(validExisting)+len(validWorking))
	for _, ip := range validExisting {
		seen[ip] = struct{}{}
		target = append(target, ip)
	}
	for _, ip := range validWorking {
		if _, dup := seen[ip]; dup {
			continue
		}
		seen[ip] = struct{}{}
		target = append(target, ip)
	}
	return target
}

// WriteResults atomically writes a UTF-8 report of all checked IPs and a
// summary of working IPs.
func WriteResults(path string, generatedAt time.Time, results []ResultEntry, totalDomains int, minPass int) error {
	var buf bytes.Buffer
	buf.Grow(256 + len(results)*80)
	working := writeResultsTable(&buf, generatedAt, results, totalDomains, minPass)
	writeWorkingSummary(&buf, working)
	return writeStorageFile(path, buf.Bytes())
}

func writeResultsTable(buf *bytes.Buffer, generatedAt time.Time, results []ResultEntry, totalDomains int, minPass int) []workingItem {
	buf.WriteString(i18n.T("storage.results.title"))
	buf.WriteString(i18n.Tf("storage.results.date", generatedAt.Format("2006-01-02 15:04:05")))
	buf.WriteString(i18n.Tf("storage.results.summary", len(results), totalDomains, minPass))
	buf.WriteByte('\n')
	fmt.Fprintf(buf, "%-17s | %-7s | %-9s | %s\n",
		i18n.T("storage.results.col_ip"),
		i18n.T("storage.results.col_domains"),
		i18n.T("storage.results.col_ping"),
		i18n.T("storage.results.col_status"),
	)
	buf.WriteString("------------------|---------|-----------|-------------\n")

	statusFailed := i18n.T("storage.results.status_failed")
	statusWorking := i18n.T("storage.results.status_working")
	working := make([]workingItem, 0)
	for _, r := range results {
		total := r.TotalDomains
		if total == 0 {
			total = totalDomains
		}
		ping := FormatLatency(r.Latency, r.LatencyFailed)
		status := statusFailed
		if r.Working {
			status = statusWorking
			working = append(working, workingItem{ip: r.IP, passed: r.PassedCount, total: total, ping: ping})
		}
		fmt.Fprintf(buf, "%-17s | %2d/%-4d | %-9s | %s\n", r.IP, r.PassedCount, total, ping, status)
	}
	return working
}

func writeWorkingSummary(buf *bytes.Buffer, working []workingItem) {
	buf.WriteString(i18n.T("storage.results.working_header"))
	if len(working) == 0 {
		buf.WriteString(i18n.T("storage.results.none"))
		return
	}
	for _, w := range working {
		buf.WriteString(i18n.Tf("storage.results.working_line", w.ip, w.passed, w.total, w.ping))
	}
}

func writeStorageFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if err := fsutil.CheckReplaceTarget(path); err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create directory %s: %w", dir, err)
		}
	}
	return fsutil.AtomicWriteFile(path, data, fsutil.AtomicWriteOptions{
		Perm:       0o644,
		TempPrefix: ".storage-",
	})
}
