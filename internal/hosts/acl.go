package hosts

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

func joinWindowsPath(base string, elems ...string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(base), `\/`)
	parts := make([]string, 0, len(elems)+1)
	if trimmed != "" {
		parts = append(parts, trimmed)
	}
	for _, elem := range elems {
		if e := strings.Trim(strings.TrimSpace(elem), `\/`); e != "" {
			parts = append(parts, e)
		}
	}
	return strings.Join(parts, `\`)
}

func resolveSystemDir(getSysDir func() (string, error), systemRoot string) string {
	if dir, err := getSysDir(); err == nil && strings.TrimSpace(dir) != "" {
		return strings.TrimRight(strings.TrimSpace(dir), `\/`)
	}
	if strings.TrimSpace(systemRoot) == "" {
		systemRoot = `C:\Windows`
	}
	return joinWindowsPath(systemRoot, "System32")
}

func windowsHostsPathFromDir(sysDir string) string {
	return joinWindowsPath(sysDir, "drivers", "etc", "hosts")
}

func ipconfigPathFromDir(sysDir string) string {
	return joinWindowsPath(sysDir, "ipconfig.exe")
}

// ProtectedIPCDir returns the Admin-owned IPC subdirectory beneath
// ProtectedBackupDir, or an empty string if ProtectedBackupDir is unavailable.
func ProtectedIPCDir() string {
	base := ProtectedBackupDir()
	if base == "" {
		return ""
	}
	return filepath.Join(base, "ipc")
}

// EnsureProtectedDir creates dir if missing, verifies it and any existing
// backups/ subdir and hosts.orig.backup have no reparse points or untrusted
// owners, and enforces Admin ownership plus a protected DACL on Windows.
func EnsureProtectedDir(dir string) error {
	return ensureProtectedDirWith(dir, winutil.EnsureAdminOwnedDir, winutil.VerifyAdminOwnedFile)
}

func ensureProtectedDirWith(
	dir string,
	ensureDir func(string, bool) error,
	verifyFile func(string) error,
) error {
	clean := strings.TrimSpace(dir)
	if clean == "" {
		return errors.New("protected directory path must not be empty")
	}
	if err := ensureDir(clean, true); err != nil {
		return fmt.Errorf("ensure protected directory %s: %w", clean, err)
	}
	rotDir := filepath.Join(clean, RotatingBackupsDir)
	if _, err := os.Lstat(rotDir); err == nil {
		if err := ensureDir(rotDir, true); err != nil {
			return fmt.Errorf("ensure protected backups directory %s: %w", rotDir, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect backups directory %s: %w", rotDir, err)
	}
	origPath := filepath.Join(clean, OrigBackupName)
	if _, err := os.Lstat(origPath); err == nil {
		if err := verifyFile(origPath); err != nil {
			return fmt.Errorf("verify original backup %s: %w", origPath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect original backup %s: %w", origPath, err)
	}
	return nil
}

func isProtectedBackupSubpath(path string) bool {
	base := ProtectedBackupDir()
	if base == "" || strings.TrimSpace(path) == "" {
		return false
	}
	cleanBase := filepath.Clean(base)
	cleanPath := filepath.Clean(path)
	if runtime.GOOS == "windows" {
		cleanBase = strings.ToLower(cleanBase)
		cleanPath = strings.ToLower(cleanPath)
	}
	rel, err := filepath.Rel(cleanBase, cleanPath)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}
