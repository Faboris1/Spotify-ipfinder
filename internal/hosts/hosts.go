package hosts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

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
	utf8BOM           = winutil.UTF8BOM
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
	var changed bool
	err := withHostsLock(hostsPath, func() error {
		var opErr error
		changed, opErr = removeManagedLocked(hostsPath, backupDir, managedHosts)
		return opErr
	})
	return changed, err
}

func removeManagedLocked(hostsPath, backupDir string, managedHosts []string) (bool, error) {
	raw, perm, err := readHostsFile(hostsPath)
	if err != nil {
		return false, err
	}
	body, hasBOM := stripBOM(string(raw))
	eol := detectEOL(body)
	kept, expected, modified := stripManagedLines(splitLines(body), managedHosts)
	if !modified {
		return false, nil
	}
	kept = trimTrailingBlankLines(kept)
	if err := verifyPreserved(expected, kept); err != nil {
		return false, err
	}
	outBytes := joinHostsOutput(kept, eol, hasBOM)
	if bytes.Equal(outBytes, raw) {
		return false, nil
	}
	if err := ensureBackups(backupDir, raw); err != nil {
		return false, err
	}
	if err := writeRotatingBackup(backupDir, raw, time.Now().UTC(), defaultKeepBackups); err != nil {
		return false, err
	}
	if err := atomicWriteFile(hostsPath, outBytes, perm); err != nil {
		return false, err
	}
	return true, nil
}

func joinHostsOutput(lines []string, eol string, hasBOM bool) []byte {
	var out string
	if len(lines) > 0 {
		out = strings.Join(lines, eol) + eol
	}
	if hasBOM {
		out = utf8BOM + out
	}
	return []byte(out)
}

// Restore validates that backupPath is a regular non-symlink, bounded text file
// (allowing empty/whitespace-only only for hosts.orig.backup), stages the
// current hostsPath to a temp sibling alongside backupPath when hostsPath exists,
// atomically overwrites hostsPath, and commits hosts.backup only after the
// target replace succeeds.
func Restore(hostsPath, backupPath string) error {
	return withHostsLock(hostsPath, func() error {
		return restoreLocked(hostsPath, backupPath)
	})
}

func restoreLocked(hostsPath, backupPath string) error {
	data, err := readValidatedBackup(backupPath)
	if err != nil {
		return err
	}
	perm, targetExists, err := inspectRestoreTarget(hostsPath)
	if err != nil {
		return err
	}
	var latestPath, tmpLatestPath string
	if targetExists {
		latestPath, tmpLatestPath, err = stagePreRestoreBackup(hostsPath, backupPath)
		if err != nil {
			return err
		}
		defer func() {
			if tmpLatestPath != "" {
				_ = os.Remove(tmpLatestPath)
			}
		}()
	}
	if err := atomicWriteFile(hostsPath, data, perm); err != nil {
		return err
	}
	if tmpLatestPath != "" {
		if err := replaceWithRetry(tmpLatestPath, latestPath); err != nil {
			return fmt.Errorf("save current hosts backup %s: %w", latestPath, err)
		}
		tmpLatestPath = ""
	}
	return nil
}

func readValidatedBackup(backupPath string) ([]byte, error) {
	if err := winutil.CheckNoSymlinkAncestors(backupPath); err != nil {
		return nil, fmt.Errorf("validate backup path %s: %w", backupPath, err)
	}
	if winutil.IsElevated() && isProtectedBackupSubpath(backupPath) {
		if err := winutil.VerifyAdminOwnedFile(backupPath); err != nil {
			return nil, fmt.Errorf("verify protected backup %s: %w", backupPath, err)
		}
	}
	data, _, err := readRegularFileLimited(backupPath, maxHostsBytes)
	if err != nil {
		return nil, fmt.Errorf("read backup %s: %w", backupPath, err)
	}
	allowEmpty := strings.EqualFold(filepath.Base(backupPath), OrigBackupName)
	if err := validateBackupContent(data, allowEmpty); err != nil {
		return nil, fmt.Errorf("restore backup %s: %w", backupPath, err)
	}
	return data, nil
}

func stagePreRestoreBackup(hostsPath, backupPath string) (string, string, error) {
	current, _, err := readHostsFile(hostsPath)
	if err != nil {
		return "", "", fmt.Errorf("backup current hosts before restore %s: %w", hostsPath, err)
	}
	latestPath := filepath.Join(filepath.Dir(backupPath), latestBackupName)
	tmpPath, err := createTempFileSync(latestPath, current, 0o600)
	if err != nil {
		return "", "", fmt.Errorf("stage current hosts backup %s: %w", latestPath, err)
	}
	return latestPath, tmpPath, nil
}

func inspectRestoreTarget(hostsPath string) (os.FileMode, bool, error) {
	if err := winutil.CheckNoSymlinkAncestors(hostsPath); err != nil {
		return 0, false, fmt.Errorf("validate hosts path %s: %w", hostsPath, err)
	}
	info, err := os.Lstat(hostsPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0o644, false, nil
		}
		return 0, false, fmt.Errorf("stat hosts %s: %w", hostsPath, err)
	}
	if !info.Mode().IsRegular() {
		return 0, false, fmt.Errorf("target hosts %s is not a regular file", hostsPath)
	}
	return info.Mode().Perm(), true, nil
}

func validateBackupContent(data []byte, allowEmpty bool) error {
	if !allowEmpty {
		trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte(utf8BOM)))
		if len(trimmed) == 0 {
			return errors.New("backup file is empty")
		}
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
