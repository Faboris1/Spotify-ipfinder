package autostart

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

var (
	renameFile      = os.Rename
	lockedFileCheck = isLockedFileErr
)

// validateExePath verifies that exePath is an absolute, non-UNC, regular
// non-symlink, non-reparse .exe path without dangerous characters or symlink
// ancestors.
func validateExePath(exePath string) (string, error) {
	p := strings.TrimSpace(exePath)
	if p == "" {
		return "", errors.New("executable path must not be empty")
	}
	if strings.HasSuffix(p, `\`) {
		return "", errors.New("executable path must not end with backslash")
	}
	if winutil.HasControlChars(p) || strings.ContainsAny(p, `"%`) {
		return "", fmt.Errorf("executable path %q contains disallowed character", p)
	}
	if winutil.IsUNCPath(p) || !filepath.IsAbs(p) {
		return "", fmt.Errorf("executable path %q must be a local absolute path", p)
	}
	if !strings.EqualFold(filepath.Ext(p), ".exe") {
		return "", fmt.Errorf("executable path %q must end with .exe", p)
	}
	if err := winutil.CheckNoSymlinkAncestors(p); err != nil {
		return "", fmt.Errorf("executable path %q: %w", p, err)
	}
	info, err := os.Lstat(p)
	if err != nil {
		return "", fmt.Errorf("lstat executable %q: %w", p, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", fmt.Errorf("executable path %q must be a regular non-symlink file", p)
	}
	return filepath.Clean(p), nil
}

func verifyProtectedTarget(target string) error {
	dir := filepath.Dir(target)
	if err := winutil.EnsureAdminOwnedDir(dir, true); err != nil {
		return fmt.Errorf("ensure admin-owned autostart dir %s: %w", dir, err)
	}
	if err := winutil.VerifyAdminOwnedFile(target); err != nil {
		return fmt.Errorf("verify admin-owned autostart executable %s: %w", target, err)
	}
	return nil
}

func isSameExecutable(target, self string) bool {
	if winutil.PathsEqual(target, self) {
		return true
	}
	rt, tErr := filepath.EvalSymlinks(target)
	rs, sErr := filepath.EvalSymlinks(self)
	if tErr == nil && sErr == nil && winutil.PathsEqual(rt, rs) {
		return true
	}
	ti, tStatErr := os.Lstat(target)
	si, sStatErr := os.Lstat(self)
	return tStatErr == nil && sStatErr == nil && os.SameFile(ti, si)
}

func removeOrDeferLockedTarget(path string) error {
	err := removeRegularTarget(path)
	if err == nil || !lockedFileCheck(err) {
		return err
	}
	oldPath := path + ".old"
	if rmErr := removeRegularTarget(oldPath); rmErr == nil {
		if mvErr := renameFile(path, oldPath); mvErr == nil {
			return nil
		}
	}
	// Task Scheduler entry is already deleted; if another running process holds
	// the binary open on Windows, deferring removal avoids a false failure.
	return nil
}

func removeRegularTarget(path string) error {
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return err
	}
	if err := checkLstatRegularOrAbsent(path); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func removeRegularFileBestEffort(path string) {
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular() {
		_ = os.Remove(path)
	}
}

func copyFileAtomic(src, dst string) error {
	if err := winutil.CheckNoSymlinkAncestors(src); err != nil {
		return fmt.Errorf("validate source %s: %w", src, err)
	}
	if err := prepareInstallDir(dst); err != nil {
		return err
	}
	if err := checkLstatRegularOrAbsent(dst); err != nil {
		return err
	}
	in, err := openRegularSource(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	return writeAtomicCopy(in, dst)
}

func prepareInstallDir(dst string) error {
	if err := winutil.CheckNoSymlinkAncestors(dst); err != nil {
		return fmt.Errorf("validate destination %s: %w", dst, err)
	}
	dir := filepath.Dir(dst)
	if prot := ProtectedExePath(); prot != "" && winutil.PathsEqual(dst, prot) {
		return winutil.EnsureAdminOwnedDir(dir, true)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create install dir %s: %w", dir, err)
	}
	return nil
}

func openRegularSource(src string) (*os.File, error) {
	linfo, err := os.Lstat(src)
	if err != nil {
		return nil, fmt.Errorf("lstat source %s: %w", src, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular or symlink source %s", src)
	}
	in, err := os.Open(src)
	if err != nil {
		return nil, err
	}
	finfo, err := in.Stat()
	if err != nil {
		_ = in.Close()
		return nil, err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = in.Close()
		return nil, fmt.Errorf("source %s changed or is not regular during open", src)
	}
	return in, nil
}

func writeAtomicCopy(in io.Reader, dst string) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".autostart-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if err := copySyncClose(in, tmp); err != nil {
		cleanup()
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, 0755); err != nil {
			cleanup()
			return err
		}
	}
	if err := checkNonSymlinkTarget(dst); err != nil {
		cleanup()
		return err
	}
	if err := replaceExeWithOldFallback(tmpPath, dst); err != nil {
		cleanup()
		return err
	}
	info, err := os.Lstat(dst)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("installed file %s failed verification", dst)
	}
	return nil
}

func replaceExeWithOldFallback(tmpPath, dst string) error {
	err := renameFile(tmpPath, dst)
	if err == nil || !lockedFileCheck(err) {
		return err
	}
	oldPath := dst + ".old"
	if rmErr := removeRegularTarget(oldPath); rmErr != nil {
		return fmt.Errorf("prepare backup %s: %w (original error: %v)", oldPath, rmErr, err)
	}
	if mvErr := renameFile(dst, oldPath); mvErr != nil {
		return fmt.Errorf("move running binary aside %s: %w", dst, mvErr)
	}
	if instErr := renameFile(tmpPath, dst); instErr != nil {
		if rbErr := renameFile(oldPath, dst); rbErr != nil {
			return fmt.Errorf("install %s: %w (rollback from %s failed: %v)", dst, instErr, oldPath, rbErr)
		}
		return fmt.Errorf("install %s: %w (rolled back)", dst, instErr)
	}
	return nil
}

func copySyncClose(src io.Reader, dst *os.File) error {
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}

func checkNonSymlinkTarget(dst string) error {
	if rp, err := winutil.IsReparsePoint(dst); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else if rp {
		return fmt.Errorf("refusing reparse target %s", dst)
	}
	return checkLstatRegularOrAbsent(dst)
}

func checkLstatRegularOrAbsent(dst string) error {
	info, err := os.Lstat(dst)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("refusing non-regular or symlink target %s", dst)
	}
	return nil
}
