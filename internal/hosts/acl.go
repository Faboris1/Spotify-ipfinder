package hosts

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func resolveSystemDir(getSysDir func() (string, bool), systemRoot string) string {
	if dir, ok := getSysDir(); ok && strings.TrimSpace(dir) != "" {
		return filepath.Clean(strings.TrimSpace(dir))
	}
	if strings.TrimSpace(systemRoot) == "" {
		systemRoot = `C:\Windows`
	}
	return filepath.Join(strings.TrimSpace(systemRoot), "System32")
}

func windowsHostsPathFromDir(sysDir string) string {
	return filepath.Join(sysDir, "drivers", "etc", "hosts")
}

func ipconfigPathFromDir(sysDir string) string {
	return filepath.Join(sysDir, "ipconfig.exe")
}

// EnsureProtectedDir creates dir if missing, verifies it is a regular
// non-symlink/non-reparse directory, and applies a restrictive NTFS DACL on
// Windows (no-op ACL step on other platforms).
func EnsureProtectedDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("protected directory path must not be empty")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create protected directory %s: %w", dir, err)
	}
	if err := verifyNonSymlinkDir(dir); err != nil {
		return err
	}
	return applyProtectedDACL(dir)
}

func verifyNonSymlinkDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("lstat protected directory %s: %w", dir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("protected directory %s is not a regular directory", dir)
	}
	if isReparsePoint(info) {
		return fmt.Errorf("protected directory %s is a reparse point", dir)
	}
	return nil
}
