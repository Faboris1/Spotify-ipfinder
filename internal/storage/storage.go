package storage

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

const (
	maxIPsBytes  = 10 << 20
	maxLineBytes = 64 << 10
	utf8BOM      = "\xef\xbb\xbf"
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
		return i18n.T("storage.latency.error")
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

func openRegularIPsFile(path string) (*os.File, error) {
	return openRegularFile(path, "ips file", maxIPsBytes)
}

// openRegularFile opens path for reading after verifying it is a regular,
// non-symlink file no larger than limit bytes. label names the file kind in errors.
func openRegularFile(path, label string, limit int64) (*os.File, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular or symlink file %s", path)
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, fmt.Errorf("file %s changed or is not regular during open", path)
	}
	if finfo.Size() > limit {
		_ = f.Close()
		return nil, fmt.Errorf("%s %s exceeds maximum allowed size (%d bytes)", label, path, limit)
	}
	return f, nil
}

func readBoundedLine(r *bufio.Reader, maxLen int) (string, int, error) {
	var buf bytes.Buffer
	for {
		chunk, err := r.ReadSlice('\n')
		if buf.Len()+len(chunk) > maxLen {
			return "", buf.Len() + len(chunk), fmt.Errorf("line exceeds maximum length of %d bytes", maxLen)
		}
		buf.Write(chunk)
		if err != bufio.ErrBufferFull {
			return buf.String(), buf.Len(), err
		}
	}
}

// LoadIPs reads public IPv4 addresses from path, stripping a leading UTF-8 BOM
// and # comments, splitting on any whitespace, filtering non-public RFC ranges,
// and deduplicating while preserving order. A missing file returns an empty
// slice with a nil error.
func LoadIPs(path string) ([]string, error) {
	f, err := openRegularIPsFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("open ips file %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	reader := bufio.NewReaderSize(io.LimitReader(f, maxIPsBytes+1), 4096)
	seen := make(map[string]struct{})
	ips := make([]string, 0)
	totalBytes := int64(0)
	firstLine := true

	for {
		line, n, readErr := readBoundedLine(reader, maxLineBytes)
		totalBytes += int64(n)
		if totalBytes > maxIPsBytes {
			return nil, fmt.Errorf("read ips file %s: exceeds maximum allowed size (%d bytes)", path, maxIPsBytes)
		}
		if len(line) > 0 {
			if firstLine {
				line = strings.TrimPrefix(line, utf8BOM)
				firstLine = false
			}
			if idx := strings.IndexByte(line, '#'); idx >= 0 {
				line = line[:idx]
			}
			if fields := strings.Fields(line); len(fields) > 0 {
				if ip, ok := parsePublicIPv4Token(fields[0]); ok {
					if _, dup := seen[ip]; !dup {
						seen[ip] = struct{}{}
						ips = append(ips, ip)
					}
				}
			}
		} else if firstLine {
			firstLine = false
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
	sb.WriteString(i18n.T("storage.results.title"))
	sb.WriteString(i18n.Tf("storage.results.date", generatedAt.Format("2006-01-02 15:04:05")))
	sb.WriteString(i18n.Tf("storage.results.summary", len(results), totalDomains, minPass))
	sb.WriteString("\n")
	fmt.Fprintf(&sb, "%-17s | %-7s | %-9s | %s\n",
		i18n.T("storage.results.col_ip"),
		i18n.T("storage.results.col_domains"),
		i18n.T("storage.results.col_ping"),
		i18n.T("storage.results.col_status"),
	)
	sb.WriteString("------------------|---------|-----------|-------------\n")

	working := make([]ResultEntry, 0)
	for _, r := range results {
		total := r.TotalDomains
		if total == 0 {
			total = totalDomains
		}
		ping := FormatLatency(r.Latency, r.LatencyFailed)
		status := i18n.T("storage.results.status_failed")
		if r.Working {
			status = i18n.T("storage.results.status_working")
			working = append(working, r)
		}
		fmt.Fprintf(&sb, "%-17s | %2d/%-4d | %-9s | %s\n", r.IP, r.PassedCount, total, ping, status)
	}

	sb.WriteString(i18n.T("storage.results.working_header"))
	if len(working) == 0 {
		sb.WriteString(i18n.T("storage.results.none"))
	} else {
		for _, r := range working {
			total := r.TotalDomains
			if total == 0 {
				total = totalDomains
			}
			ping := FormatLatency(r.Latency, r.LatencyFailed)
			sb.WriteString(i18n.Tf("storage.results.working_line", r.IP, r.PassedCount, total, ping))
		}
	}

	return atomicWriteFile(path, []byte(sb.String()), 0644)
}

func checkReplaceTarget(dst string) error {
	info, err := os.Lstat(dst)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("lstat target %s: %w", dst, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to replace non-regular or symlink target %s", dst)
	}
	return nil
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	if err := checkReplaceTarget(path); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".storage-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }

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
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, perm); err != nil {
			cleanup()
			return fmt.Errorf("chmod temp file %s: %w", tmpPath, err)
		}
	}
	if err := replaceWithRetry(tmpPath, path); err != nil {
		cleanup()
		return fmt.Errorf("rename temp file to %s: %w", path, err)
	}
	return nil
}

func replaceWithRetry(src, dst string) error {
	const attempts = 4
	var lastErr error
	for i := 0; i < attempts; i++ {
		if err := checkReplaceTarget(dst); err != nil {
			return err
		}
		if err := os.Rename(src, dst); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if i < attempts-1 {
			time.Sleep(time.Duration(25*(i+1)) * time.Millisecond)
		}
	}
	return lastErr
}
