//go:build !windows

package winutil

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
)

var errUnsupportedPlatform = errors.New("operation supported only on Windows")

// EnableSafeDLLSearch is a no-op on non-Windows platforms.
func EnableSafeDLLSearch() error { return nil }

// SystemDirectory returns an empty string on non-Windows platforms.
func SystemDirectory() (string, error) { return "", nil }

// EffectiveSystemDir returns ResolveSystemDir using SystemDirectory and SystemRoot.
func EffectiveSystemDir() string {
	return ResolveSystemDir(SystemDirectory, os.Getenv("SystemRoot"))
}

// KnownFolderProgramFiles returns an error on non-Windows platforms.
func KnownFolderProgramFiles() (string, error) { return "", errUnsupportedPlatform }

// KnownFolderProgramData returns an error on non-Windows platforms.
func KnownFolderProgramData() (string, error) { return "", errUnsupportedPlatform }

// CurrentUserSID returns an error on non-Windows platforms.
func CurrentUserSID() (string, error) { return "", errUnsupportedPlatform }

// DecodeOEM returns raw as a string on non-Windows platforms.
func DecodeOEM(raw []byte) string { return string(raw) }

// HideConsoleCmd is a no-op on non-Windows platforms.
func HideConsoleCmd(_ *exec.Cmd) {}

// LaunchDetached returns errUnsupportedPlatform on non-Windows platforms.
func LaunchDetached(_ string, _ []string) error { return errUnsupportedPlatform }

// IsReparsePoint reports whether path is a symlink on non-Windows platforms.
func IsReparsePoint(path string) (bool, error) {
	clean, err := cleanNonEmptyPath(path)
	if err != nil {
		return false, err
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return false, err
	}
	return info.Mode()&os.ModeSymlink != 0, nil
}

// IsElevated reports whether the current effective user ID is root.
func IsElevated() bool { return os.Geteuid() == 0 }

// EnsureAdminOwnedDir creates dir and verifies no symlink ancestors on non-Windows.
// It intentionally skips IsElevated() on non-Windows so non-root Unix tests pass.
func EnsureAdminOwnedDir(dir string, userReadOnly bool) error {
	clean, err := cleanNonEmptyPath(dir)
	if err != nil {
		return err
	}
	if err := CheckNoSymlinkAncestors(clean); err != nil {
		return err
	}
	mode := os.FileMode(0o700)
	if userReadOnly {
		mode = 0o755
	}
	if err := os.MkdirAll(clean, mode); err != nil {
		return fmt.Errorf("create dir %q: %w", clean, err)
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%q is not a regular directory", clean)
	}
	return nil
}

// VerifyAdminOwnedFile verifies path is a regular non-symlink file on non-Windows.
func VerifyAdminOwnedFile(path string) error {
	clean, err := cleanNonEmptyPath(path)
	if err != nil {
		return err
	}
	if err := CheckNoSymlinkAncestors(clean); err != nil {
		return err
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("%q is not a regular file", clean)
	}
	return nil
}

// ApplyProtectedSDDL validates path and is otherwise a no-op on non-Windows platforms.
func ApplyProtectedSDDL(path, _ string) error {
	_, err := cleanNonEmptyPath(path)
	return err
}

// CopyFileDACL validates src and dst and is otherwise a no-op on non-Windows platforms.
func CopyFileDACL(src, dst string) error {
	if _, err := cleanNonEmptyPath(src); err != nil {
		return err
	}
	_, err := cleanNonEmptyPath(dst)
	return err
}
