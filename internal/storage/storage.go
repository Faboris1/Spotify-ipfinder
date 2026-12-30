package storage

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Faboris1/zapret-spotify-ipfinder-go/internal/iputil"
)

// ResultEntry stores the probe outcome for a single candidate IP.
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
		return "ошибка"
	}
	if d > 0 && d < time.Millisecond {
		return "<1 мс"
	}
	return fmt.Sprintf("%d мс", d.Milliseconds())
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

// LoadIPs reads public IPv4 addresses from path, stripping # comments,
// splitting on any whitespace, filtering non-public RFC ranges, and
// deduplicating while preserving order. A missing file returns an empty
// slice with a nil error.
func LoadIPs(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("open ips file %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	reader := bufio.NewReader(f)
	seen := make(map[string]struct{})
	ips := make([]string, 0)

	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			if idx := strings.IndexByte(line, '#'); idx >= 0 {
				line = line[:idx]
			}
			fields := strings.Fields(line)
			if len(fields) > 0 {
				if ip, ok := parsePublicIPv4Token(fields[0]); ok {
					if _, dup := seen[ip]; !dup {
						seen[ip] = struct{}{}
						ips = append(ips, ip)
					}
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, fmt.Errorf("read ips file %s: %w", path, readErr)
		}
	}

	return ips, nil
}

// SaveIPs atomically writes deduplicated public IPv4 addresses to path.
// When working contains no valid IPs, existing is preserved and path is never wiped.
// When pruneDead is true and working has valid IPs, path is replaced with working.
// When pruneDead is false, new valid working IPs are appended to existing.
func SaveIPs(path string, existing, working []string, pruneDead bool) error {
	validExisting := filterUniquePublicIPv4(existing)
	validWorking := filterUniquePublicIPv4(working)

	var target []string
	switch {
	case len(validWorking) == 0:
		if len(validExisting) == 0 {
			return nil
		}
		target = validExisting
	case pruneDead:
		target = validWorking
	default:
		seen := make(map[string]struct{}, len(validExisting)+len(validWorking))
		target = make([]string, 0, len(validExisting)+len(validWorking))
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
	}

	var sb strings.Builder
	for _, ip := range target {
		sb.WriteString(ip)
		sb.WriteByte('\n')
	}
	return atomicWriteFile(path, []byte(sb.String()), 0644)
}

// WriteResults atomically writes a UTF-8 report of all checked IPs and a
// summary of working IPs.
func WriteResults(path string, generatedAt time.Time, results []ResultEntry, totalDomains int, minPass int) error {
	var sb strings.Builder
	sb.WriteString("=== Результаты проверки Spotify IP ===\n")
	fmt.Fprintf(&sb, "Дата: %s\n", generatedAt.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&sb, "Проверено IP: %d | Доменов: %d | Минимум для статуса РАБОТАЕТ: %d\n", len(results), totalDomains, minPass)
	sb.WriteString("\n")
	sb.WriteString("IP                | Домены  | Пинг      | Статус\n")
	sb.WriteString("------------------|---------|-----------|-------------\n")

	working := make([]ResultEntry, 0)
	for _, r := range results {
		total := r.TotalDomains
		if total == 0 {
			total = totalDomains
		}
		ping := FormatLatency(r.Latency, r.LatencyFailed)
		status := "не подходит"
		if r.Working {
			status = "РАБОТАЕТ"
			working = append(working, r)
		}
		fmt.Fprintf(&sb, "%-17s | %2d/%-4d | %-9s | %s\n", r.IP, r.PassedCount, total, ping, status)
	}

	sb.WriteString("\n=== Рабочие IP ===\n")
	if len(working) == 0 {
		sb.WriteString("Рабочие IP не найдены.\n")
	} else {
		for _, r := range working {
			total := r.TotalDomains
			if total == 0 {
				total = totalDomains
			}
			ping := FormatLatency(r.Latency, r.LatencyFailed)
			fmt.Fprintf(&sb, "%s (%d/%d, пинг: %s)\n", r.IP, r.PassedCount, total, ping)
		}
	}

	return atomicWriteFile(path, []byte(sb.String()), 0644)
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".storage-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = os.Remove(tmpPath)
	}

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("write temp file %s: %w", tmpPath, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("sync temp file %s: %w", tmpPath, err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close temp file %s: %w", tmpPath, err)
	}
	_ = os.Chmod(tmpPath, perm)

	if err := os.Rename(tmpPath, path); err != nil {
		cleanup()
		return fmt.Errorf("rename temp file to %s: %w", path, err)
	}
	return nil
}
