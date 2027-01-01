package hosts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	// BeginMarker starts the hosts block managed by Spotify-ipfinder.
	BeginMarker = "# BEGIN Spotify-ipfinder"
	// EndMarker ends the hosts block managed by Spotify-ipfinder.
	EndMarker = "# END Spotify-ipfinder"

	// OrigBackupName is the filename of the immutable first-run hosts backup.
	OrigBackupName = "hosts.orig.backup"

	legacyBeginMarker = "# BEGIN zapret-spotify-ipfinder"
	legacyEndMarker   = "# END zapret-spotify-ipfinder"
	latestBackupName  = "hosts.backup"
	utf8BOM           = "\xef\xbb\xbf"
	maxHostsBytes     = 10 << 20
)

// DefaultHostsPath is the platform default path to the system hosts file.
var DefaultHostsPath = defaultHostsPath()

func defaultHostsPath() string {
	if runtime.GOOS == "windows" {
		return windowsHostsPathFromDir(systemDir())
	}
	return "/etc/hosts"
}

// Update validates ip and passedDomains, backs up hostsPath, removes previous
// managed blocks and non-adblock managed entries, verifies preserved lines,
// and atomically appends a fresh managed block. It always rewrites hosts.
func Update(hostsPath, backupDir, ip string, passedDomains []string, managedHosts []string) error {
	_, err := UpdateWithOptions(hostsPath, backupDir, ip, passedDomains, managedHosts, defaultKeepBackups, true)
	return err
}

// RemoveManaged backs up hostsPath, strips managed marker blocks and exact
// non-adblock entries for managedHosts, verifies preserved lines, and writes
// the result atomically.
func RemoveManaged(hostsPath, backupDir string, managedHosts []string) error {
	_, err := RemoveManagedWithResult(hostsPath, backupDir, managedHosts)
	return err
}

// RemoveManagedWithResult behaves like RemoveManaged, but skips backups and
// disk writes and returns (false, nil) when stripping managed content leaves
// hostsPath unchanged.
func RemoveManagedWithResult(hostsPath, backupDir string, managedHosts []string) (bool, error) {
	if backupDir == "" {
		return false, errors.New("backupDir must not be empty")
	}
	raw, perm, err := readHostsFile(hostsPath)
	if err != nil {
		return false, err
	}

	body, hasBOM := stripBOM(string(raw))
	eol := detectEOL(body)
	kept, expected, modified := stripManagedContent(body, managedHosts)
	if !modified {
		return false, nil
	}
	kept = trimTrailingBlankLines(kept)

	if err := verifyPreserved(expected, kept); err != nil {
		return false, err
	}

	var out string
	if len(kept) > 0 {
		out = strings.Join(kept, eol) + eol
	}
	if hasBOM {
		out = utf8BOM + out
	}
	outBytes := []byte(out)
	if bytes.Equal(outBytes, raw) {
		return false, nil
	}
	if err := ensureBackups(backupDir, raw); err != nil {
		return false, err
	}
	if err := atomicWriteFile(hostsPath, outBytes, perm); err != nil {
		return false, err
	}
	return true, nil
}

// Restore validates that backupPath is a regular non-symlink, bounded,
// non-empty text file, saves the current hostsPath to hosts.backup alongside
// backupPath when hostsPath exists and is readable, and atomically overwrites
// hostsPath with the backup contents.
func Restore(hostsPath, backupPath string) error {
	if err := winutil.CheckNoSymlinkAncestors(backupPath); err != nil {
		return fmt.Errorf("validate backup path %s: %w", backupPath, err)
	}
	if winutil.IsElevated() && isProtectedBackupSubpath(backupPath) {
		if err := winutil.VerifyAdminOwnedFile(backupPath); err != nil {
			return fmt.Errorf("verify protected backup %s: %w", backupPath, err)
		}
	}
	data, _, err := readRegularFileLimited(backupPath, maxHostsBytes)
	if err != nil {
		return fmt.Errorf("read backup %s: %w", backupPath, err)
	}
	if err := validateBackupContent(data); err != nil {
		return fmt.Errorf("restore backup %s: %w", backupPath, err)
	}

	perm, targetExists, err := inspectRestoreTarget(hostsPath)
	if err != nil {
		return err
	}
	if targetExists {
		current, _, readErr := readHostsFile(hostsPath)
		if readErr != nil {
			return fmt.Errorf("backup current hosts before restore %s: %w", hostsPath, readErr)
		}
		latestPath := filepath.Join(filepath.Dir(backupPath), latestBackupName)
		if err := atomicWriteFile(latestPath, current, 0600); err != nil {
			return fmt.Errorf("save current hosts backup %s: %w", latestPath, err)
		}
	}
	return atomicWriteFile(hostsPath, data, perm)
}

func inspectRestoreTarget(hostsPath string) (os.FileMode, bool, error) {
	if err := winutil.CheckNoSymlinkAncestors(hostsPath); err != nil {
		return 0, false, fmt.Errorf("validate hosts path %s: %w", hostsPath, err)
	}
	info, err := os.Lstat(hostsPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0644, false, nil
		}
		return 0, false, fmt.Errorf("stat hosts %s: %w", hostsPath, err)
	}
	if !info.Mode().IsRegular() {
		return 0, false, fmt.Errorf("target hosts %s is not a regular file", hostsPath)
	}
	return info.Mode().Perm(), true, nil
}

func validateBackupContent(data []byte) error {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte(utf8BOM)))
	if len(trimmed) == 0 {
		return errors.New("backup file is empty")
	}
	for _, b := range data {
		if b == 0 {
			return errors.New("backup file contains NUL/binary bytes")
		}
		if b < 0x20 && b != '\t' && b != '\r' && b != '\n' {
			return fmt.Errorf("backup file contains binary control byte 0x%02x", b)
		}
	}
	return nil
}

type cmdRunner func(ctx context.Context, path string, args ...string) ([]byte, error)

func defaultRunIPConfig(ctx context.Context, path string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	hideConsoleCmd(cmd)
	return cmd.CombinedOutput()
}

// FlushDNS flushes the OS DNS resolver cache on Windows.
// On non-Windows platforms it is a no-op.
func FlushDNS(ctx context.Context) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	return flushDNSWith(ctx, ipconfigPathFromDir(systemDir()), defaultRunIPConfig)
}

func flushDNSWith(ctx context.Context, exePath string, runner cmdRunner) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("flush DNS: %w", err)
	}
	out, err := runner(ctx, exePath, "/flushdns")
	if err != nil {
		return fmt.Errorf("flush DNS (output: %s): %w", strings.TrimSpace(winutil.DecodeOEM(out)), err)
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

func readHostsFile(hostsPath string) ([]byte, os.FileMode, error) {
	data, perm, err := readRegularFileLimited(hostsPath, maxHostsBytes)
	if err != nil {
		return nil, 0, fmt.Errorf("read hosts %s: %w", hostsPath, err)
	}
	return data, perm, nil
}

func readRegularFileLimited(path string, maxBytes int64) ([]byte, os.FileMode, error) {
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return nil, 0, err
	}
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("refusing non-regular or symlink file %s", path)
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = f.Close() }()

	finfo, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return nil, 0, fmt.Errorf("file %s changed or is not regular during open", path)
	}
	if finfo.Size() > maxBytes {
		return nil, 0, fmt.Errorf("file %s exceeds maximum allowed size (%d bytes)", path, maxBytes)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, 0, err
	}
	if int64(len(data)) > maxBytes {
		return nil, 0, fmt.Errorf("file %s exceeds maximum allowed size (%d bytes)", path, maxBytes)
	}
	return data, finfo.Mode().Perm(), nil
}

func ensureBackups(backupDir string, raw []byte) error {
	return ensureBackupsWith(backupDir, raw, winutil.IsElevated, isProtectedBackupSubpath, EnsureProtectedDir)
}

func ensureBackupsWith(
	backupDir string,
	raw []byte,
	isElevated func() bool,
	isProtected func(string) bool,
	ensureDir func(string) error,
) error {
	if backupDir == "" {
		return errors.New("backupDir must not be empty")
	}
	if err := winutil.CheckNoSymlinkAncestors(backupDir); err != nil {
		return fmt.Errorf("validate backup directory %s: %w", backupDir, err)
	}
	if isElevated != nil && isElevated() && isProtected != nil && isProtected(backupDir) {
		if err := ensureDir(backupDir); err != nil {
			return fmt.Errorf("secure backup directory %s: %w", backupDir, err)
		}
	} else if err := os.MkdirAll(backupDir, 0700); err != nil {
		return fmt.Errorf("create backup directory %s: %w", backupDir, err)
	}

	origPath := filepath.Join(backupDir, OrigBackupName)
	if err := createOnceFile(origPath, raw, 0600); err != nil {
		return fmt.Errorf("create original backup %s: %w", origPath, err)
	}

	latestPath := filepath.Join(backupDir, latestBackupName)
	if err := atomicWriteFile(latestPath, raw, 0600); err != nil {
		return fmt.Errorf("write backup %s: %w", latestPath, err)
	}
	return nil
}

// createOnceFile atomically creates path with data only if it does not already exist.
func createOnceFile(path string, data []byte, perm os.FileMode) error {
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return err
	}
	err := createExclusiveFile(path, data, perm)
	if errors.Is(err, os.ErrExist) {
		return verifyExistingOrigBackup(path)
	}
	return err
}

func createExclusiveFile(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if err := writeSyncClose(f, data, path); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func verifyExistingOrigBackup(path string) error {
	if rp, err := winutil.IsReparsePoint(path); err != nil {
		return err
	} else if rp {
		return fmt.Errorf("%s: %w", path, winutil.ErrReparsePoint)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("existing backup %s is not a regular file", path)
	}
	if winutil.IsElevated() && isProtectedBackupSubpath(path) {
		return winutil.VerifyAdminOwnedFile(path)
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
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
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
			matched := -1
			for k := len(stack) - 1; k >= 0; k-- {
				if stack[k].legacy == isLegacy {
					matched = k
					break
				}
			}
			if matched >= 0 {
				for j := stack[matched].idx; j <= i; j++ {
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
	return drop
}

// stripManagedContent removes paired BEGIN..END marker blocks (including legacy
// zapret-spotify-ipfinder markers; unclosed BEGIN or orphan END marker lines
// are removed individually without swallowing user entries below them) and strips
// non-adblock host entries in managedHosts.
func stripManagedContent(content string, managedHosts []string) (kept []string, expected []string, modified bool) {
	content, _ = stripBOM(content)
	managed := make(map[string]struct{}, len(managedHosts))
	for _, h := range managedHosts {
		managed[strings.ToLower(strings.TrimSpace(h))] = struct{}{}
	}

	lines := splitLines(content)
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
	if len(fields) < 2 {
		return line, true, false
	}

	ipToken := fields[0]
	if isSinkholeIP(ipToken) {
		return line, true, false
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
		return line, true, false
	}
	if len(remaining) == 0 {
		return "", false, true
	}

	rebuilt := ipToken + " " + strings.Join(remaining, " ")
	if hasComment {
		rebuilt += " #" + comment
	}
	return rebuilt, true, true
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

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	origPerm, hadTarget, err := checkReplaceTarget(path)
	if err != nil {
		return err
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".hosts-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }

	if err := writeSyncClose(tmp, data, tmpPath); err != nil {
		cleanup()
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, perm); err != nil {
			cleanup()
			return fmt.Errorf("chmod temp file %s: %w", tmpPath, err)
		}
	} else if hadTarget {
		if err := winutil.CopyFileDACL(path, tmpPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanup()
			return fmt.Errorf("preserve DACL for %s: %w", path, err)
		}
	}
	if err := replaceWithRetry(tmpPath, path); err != nil {
		cleanup()
		return fmt.Errorf("replace %s: %w", path, err)
	}
	if runtime.GOOS == "windows" && hadTarget && origPerm&0200 == 0 {
		restoreReadOnlyPerm(path, origPerm)
	}
	return nil
}

var (
	chmodRestoreFn   = os.Chmod
	warnChmodRestore = func(path string, err error) {
		fmt.Fprintf(os.Stderr, "warning: restore read-only mode on %s: %v\n", path, err)
	}
	replaceRetryDelays = []time.Duration{
		50 * time.Millisecond,
		100 * time.Millisecond,
		150 * time.Millisecond,
		200 * time.Millisecond,
		300 * time.Millisecond,
	}
)

func restoreReadOnlyPerm(path string, origPerm os.FileMode) {
	if err := chmodRestoreFn(path, origPerm); err != nil && warnChmodRestore != nil {
		warnChmodRestore(path, err)
	}
}

func writeSyncClose(f *os.File, data []byte, tmpPath string) error {
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write temp file %s: %w", tmpPath, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync temp file %s: %w", tmpPath, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temp file %s: %w", tmpPath, err)
	}
	return nil
}

func checkReplaceTarget(dst string) (os.FileMode, bool, error) {
	if err := winutil.CheckNoSymlinkAncestors(dst); err != nil {
		return 0, false, fmt.Errorf("validate target %s: %w", dst, err)
	}
	info, err := os.Lstat(dst)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("lstat target %s: %w", dst, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return 0, false, fmt.Errorf("refusing to replace non-regular or symlink target %s", dst)
	}
	return info.Mode().Perm(), true, nil
}

func replaceWithRetry(src, dst string) error {
	attempts := len(replaceRetryDelays) + 1
	var lastErr error
	for i := 0; i < attempts; i++ {
		if _, _, err := checkReplaceTarget(dst); err != nil {
			return err
		}
		err := os.Rename(src, dst)
		if err == nil {
			return nil
		}
		lastErr = err
		if errors.Is(err, os.ErrPermission) {
			if done, retryErr := renameReadOnly(src, dst); done {
				return retryErr
			} else if retryErr != nil {
				lastErr = retryErr
			}
		}
		if i < len(replaceRetryDelays) {
			time.Sleep(replaceRetryDelays[i])
		}
	}
	return lastErr
}

func renameReadOnly(src, dst string) (bool, error) {
	if rp, err := winutil.IsReparsePoint(dst); err != nil {
		return false, err
	} else if rp {
		return false, fmt.Errorf("refusing to modify reparse point %s: %w", dst, winutil.ErrReparsePoint)
	}
	info, err := os.Lstat(dst)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false, nil
	}
	origMode := info.Mode().Perm()
	if origMode&0200 != 0 {
		return false, nil
	}
	if err := os.Chmod(dst, origMode|0200); err != nil {
		return false, fmt.Errorf("chmod writable %s: %w", dst, err)
	}
	if retryErr := os.Rename(src, dst); retryErr == nil {
		return true, nil
	} else {
		if rbErr := os.Chmod(dst, origMode); rbErr != nil {
			return false, fmt.Errorf("%w (rollback chmod failed: %v)", retryErr, rbErr)
		}
		return false, retryErr
	}
}
