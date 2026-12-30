package hosts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

const (
	// BeginMarker starts the hosts block managed by Spotify-ipfinder.
	BeginMarker = "# BEGIN Spotify-ipfinder"
	// EndMarker ends the hosts block managed by Spotify-ipfinder.
	EndMarker = "# END Spotify-ipfinder"

	legacyBeginMarker = "# BEGIN zapret-spotify-ipfinder"
	legacyEndMarker   = "# END zapret-spotify-ipfinder"

	origBackupName   = "hosts.orig.backup"
	latestBackupName = "hosts.backup"
)

// DefaultHostsPath is the platform default path to the system hosts file.
var DefaultHostsPath = defaultHostsPath()

func defaultHostsPath() string {
	if runtime.GOOS == "windows" {
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		return filepath.Join(root, "System32", "drivers", "etc", "hosts")
	}
	return "/etc/hosts"
}

// Update validates ip and passedDomains, backs up hostsPath, removes previous
// managed blocks and non-adblock managed entries, verifies preserved lines,
// and atomically appends a fresh managed block.
func Update(hostsPath, backupDir, ip string, passedDomains []string, managedHosts []string) error {
	cleanIP, err := validateIPv4(ip)
	if err != nil {
		return err
	}

	cleanDomains, err := validateDomains(passedDomains)
	if err != nil {
		return err
	}

	raw, perm, err := readHostsFile(hostsPath)
	if err != nil {
		return err
	}

	if err := ensureBackups(backupDir, raw); err != nil {
		return err
	}

	content := string(raw)
	eol := detectEOL(content)
	kept, expected := stripManagedContent(content, managedHosts)

	// Trim trailing blank lines before appending one separator and the new block.
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}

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
		return err
	}

	out := strings.Join(outLines, eol) + eol
	return atomicWriteFile(hostsPath, []byte(out), perm)
}

// RemoveManaged backs up hostsPath, strips managed marker blocks and exact
// non-adblock entries for managedHosts, verifies preserved lines, and writes
// the result atomically.
func RemoveManaged(hostsPath, backupDir string, managedHosts []string) error {
	raw, perm, err := readHostsFile(hostsPath)
	if err != nil {
		return err
	}

	if err := ensureBackups(backupDir, raw); err != nil {
		return err
	}

	content := string(raw)
	eol := detectEOL(content)
	kept, expected := stripManagedContent(content, managedHosts)

	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}

	if err := verifyPreserved(expected, kept); err != nil {
		return err
	}

	var out string
	if len(kept) > 0 {
		out = strings.Join(kept, eol) + eol
	}
	return atomicWriteFile(hostsPath, []byte(out), perm)
}

// Restore validates that backupPath exists, is readable, and is non-empty,
// then atomically writes its contents to hostsPath.
func Restore(hostsPath, backupPath string) error {
	data, err := os.ReadFile(backupPath)
	if err != nil {
		return fmt.Errorf("read backup %s: %w", backupPath, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return fmt.Errorf("restore backup %s: backup file is empty", backupPath)
	}

	perm := os.FileMode(0644)
	if info, statErr := os.Stat(hostsPath); statErr == nil {
		perm = info.Mode().Perm()
	}

	return atomicWriteFile(hostsPath, data, perm)
}

// FlushDNS flushes the OS DNS resolver cache on Windows.
// On non-Windows platforms it is a no-op.
func FlushDNS(ctx context.Context) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("flush DNS: %w", err)
	}
	out, err := exec.CommandContext(ctx, "ipconfig", "/flushdns").CombinedOutput()
	if err != nil {
		return fmt.Errorf("flush DNS (output: %s): %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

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
	for i := 0; i < len(host); i++ {
		c := host[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '-' && c != '.' {
			return fmt.Errorf("invalid character %q", c)
		}
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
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

func readHostsFile(hostsPath string) ([]byte, os.FileMode, error) {
	info, err := os.Stat(hostsPath)
	if err != nil {
		return nil, 0, fmt.Errorf("stat hosts %s: %w", hostsPath, err)
	}
	raw, err := os.ReadFile(hostsPath)
	if err != nil {
		return nil, 0, fmt.Errorf("read hosts %s: %w", hostsPath, err)
	}
	return raw, info.Mode().Perm(), nil
}

func ensureBackups(backupDir string, raw []byte) error {
	if backupDir == "" {
		return errors.New("backupDir must not be empty")
	}
	if err := os.MkdirAll(backupDir, 0755); err != nil {
		return fmt.Errorf("create backup directory %s: %w", backupDir, err)
	}

	origPath := filepath.Join(backupDir, origBackupName)
	if err := createOnceFile(origPath, raw, 0644); err != nil {
		return fmt.Errorf("create original backup %s: %w", origPath, err)
	}

	latestPath := filepath.Join(backupDir, latestBackupName)
	if err := atomicWriteFile(latestPath, raw, 0644); err != nil {
		return fmt.Errorf("write backup %s: %w", latestPath, err)
	}
	return nil
}

// createOnceFile atomically creates path with data only if it does not already exist.
func createOnceFile(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func detectEOL(content string) string {
	if strings.Contains(content, "\r\n") {
		return "\r\n"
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
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// stripManagedContent removes paired BEGIN..END marker blocks (including legacy
// zapret-spotify-ipfinder markers; unclosed BEGIN or orphan END marker lines
// are removed individually without swallowing user entries below them) and strips
// non-adblock host entries in managedHosts.
// It returns the kept lines and the multiset list of non-empty lines that must
// be preserved in the final output.
func stripManagedContent(content string, managedHosts []string) (kept []string, expected []string) {
	managed := make(map[string]struct{}, len(managedHosts))
	for _, h := range managedHosts {
		managed[strings.ToLower(strings.TrimSpace(h))] = struct{}{}
	}

	type markerEntry struct {
		idx    int
		legacy bool
	}

	lines := splitLines(content)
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
			matched := -1
			for k := len(stack) - 1; k >= 0; k-- {
				if stack[k].legacy == isLegacy {
					matched = k
					break
				}
			}
			if matched >= 0 {
				start := stack[matched].idx
				for j := start; j <= i; j++ {
					drop[j] = true
				}
				stack = stack[:matched]
			} else {
				drop[i] = true
			}
		}
	}
	// Only drop unclosed BEGIN marker lines themselves so user entries below survive.
	for _, entry := range stack {
		drop[entry.idx] = true
	}

	kept = make([]string, 0, len(lines))
	expected = make([]string, 0, len(lines))
	for i, line := range lines {
		if drop[i] {
			continue
		}
		rewritten, keep := filterManagedLine(line, managed)
		if !keep {
			continue
		}
		kept = append(kept, rewritten)
		if strings.TrimSpace(rewritten) != "" {
			expected = append(expected, rewritten)
		}
	}
	return kept, expected
}

func filterManagedLine(line string, managed map[string]struct{}) (string, bool) {
	if len(managed) == 0 {
		return line, true
	}

	active, comment, hasComment := strings.Cut(line, "#")
	fields := strings.Fields(active)
	if len(fields) < 2 {
		return line, true
	}

	ipToken := fields[0]
	if isSinkholeIP(ipToken) {
		return line, true
	}

	remaining := make([]string, 0, len(fields)-1)
	removedAny := false
	for _, host := range fields[1:] {
		if _, isManaged := managed[strings.ToLower(host)]; isManaged {
			removedAny = true
			continue
		}
		remaining = append(remaining, host)
	}

	if !removedAny {
		return line, true
	}
	if len(remaining) == 0 {
		return "", false
	}

	rebuilt := ipToken + " " + strings.Join(remaining, " ")
	if hasComment {
		rebuilt += " #" + comment
	}
	return rebuilt, true
}

func isSinkholeIP(token string) bool {
	addr, err := netip.ParseAddr(token)
	if err != nil {
		return false
	}
	return addr.IsUnspecified() || addr.IsLoopback()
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

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".hosts-*.tmp")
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
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmpPath, perm)
	}

	if err := replaceWithRetry(tmpPath, path); err != nil {
		cleanup()
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

func replaceWithRetry(src, dst string) error {
	const attempts = 4
	var lastErr error
	for i := 0; i < attempts; i++ {
		if err := os.Rename(src, dst); err == nil {
			return nil
		} else {
			lastErr = err
			if errors.Is(err, os.ErrPermission) {
				if info, statErr := os.Stat(dst); statErr == nil && info.Mode().Perm()&0200 == 0 {
					origMode := info.Mode().Perm()
					_ = os.Chmod(dst, origMode|0200)
					if retryErr := os.Rename(src, dst); retryErr == nil {
						return nil
					} else {
						_ = os.Chmod(dst, origMode)
						lastErr = retryErr
					}
				}
			}
		}
		if i < attempts-1 {
			time.Sleep(time.Duration(25*(i+1)) * time.Millisecond)
		}
	}
	return lastErr
}
