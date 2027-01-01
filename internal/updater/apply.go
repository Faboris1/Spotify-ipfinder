package updater

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

var (
	renameFile       = os.Rename
	isReparsePoint   = winutil.IsReparsePoint
	checkNoSymAncest = winutil.CheckNoSymlinkAncestors
)

// VerifyFileSHA256 verifies that path is a regular non-symlink file within
// MaxDownloadBytes whose lowercase SHA-256 hex matches expectedHex.
func VerifyFileSHA256(filePath, expectedHex string) error {
	expected, err := normalizeSHA256Hex(expectedHex)
	if err != nil {
		return fmt.Errorf("invalid expected SHA-256: %w", err)
	}
	f, err := openRegularFileNoSymlink(filePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	hasher := sha256.New()
	n, err := io.Copy(hasher, io.LimitReader(f, MaxDownloadBytes+1))
	if err != nil {
		return fmt.Errorf("hash file: %w", err)
	}
	if n > MaxDownloadBytes {
		return fmt.Errorf("file exceeds %d bytes", MaxDownloadBytes)
	}
	if got := hex.EncodeToString(hasher.Sum(nil)); subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		return fmt.Errorf("SHA-256 mismatch: got %s, want %s", got, expected)
	}
	return nil
}

// ApplyBinary verifies stagedExe against expectedSHA256 and atomically replaces
// targetExe using a verified temp copy in the target directory so stagedExe is
// always preserved for callers applying multiple targets. The previous binary
// is kept at targetExe+".old" and rolled back on error.
func ApplyBinary(targetExe, stagedExe, expectedSHA256 string) error {
	if err := validateTargetExe(targetExe); err != nil {
		return err
	}
	if err := VerifyFileSHA256(stagedExe, expectedSHA256); err != nil {
		return fmt.Errorf("verify staged binary: %w", err)
	}
	if same, err := sameOSFile(targetExe, stagedExe); err != nil || same {
		if err != nil {
			return err
		}
		return errors.New("staged binary must not be the same file as target executable")
	}
	oldExe := targetExe + ".old"
	if err := removeRegularIfExists(oldExe); err != nil {
		return err
	}
	applyPath, err := copyVerifiedTemp(stagedExe, filepath.Dir(targetExe), expectedSHA256)
	if err != nil {
		return err
	}
	return swapBinaryFiles(targetExe, oldExe, applyPath)
}

func copyVerifiedTemp(srcPath, destDir, expectedSHA256 string) (string, error) {
	expected, err := normalizeSHA256Hex(expectedSHA256)
	if err != nil {
		return "", fmt.Errorf("invalid expected SHA-256: %w", err)
	}
	src, err := openRegularFileNoSymlink(srcPath)
	if err != nil {
		return "", fmt.Errorf("open staged binary: %w", err)
	}
	defer func() { _ = src.Close() }()
	tmp, err := os.CreateTemp(destDir, ".spotify-ipfinder-apply-*.exe.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp file in target dir: %w", err)
	}
	tmpPath, keep := tmp.Name(), false
	defer func() {
		if !keep {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(src, MaxDownloadBytes+1))
	if err != nil {
		return "", fmt.Errorf("stage binary in target dir: %w", err)
	}
	if n > MaxDownloadBytes {
		return "", fmt.Errorf("staged binary exceeds %d bytes", MaxDownloadBytes)
	}
	if got := hex.EncodeToString(hasher.Sum(nil)); subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		return "", fmt.Errorf("verify copied binary: SHA-256 mismatch: got %s, want %s", got, expected)
	}
	if err := tmp.Sync(); err != nil {
		return "", fmt.Errorf("sync staged binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close staged binary: %w", err)
	}
	keep = true
	return tmpPath, nil
}

func swapBinaryFiles(targetExe, oldExe, applyPath string) error {
	if err := renameFile(targetExe, oldExe); err != nil {
		_ = os.Remove(applyPath)
		return fmt.Errorf("move current binary aside: %w", err)
	}
	if err := renameFile(applyPath, targetExe); err != nil {
		rbErr := renameFile(oldExe, targetExe)
		_ = os.Remove(applyPath)
		if rbErr != nil {
			return fmt.Errorf("install updated binary: %w (rollback failed: %v)", err, rbErr)
		}
		return fmt.Errorf("install updated binary (rolled back): %w", err)
	}
	return nil
}

// CleanupOldBinary best-effort removes exePath+".old" if it exists as a regular non-symlink file.
func CleanupOldBinary(exePath string) {
	if strings.TrimSpace(exePath) == "" {
		return
	}
	oldPath := exePath + ".old"
	if rp, err := isReparsePoint(oldPath); err != nil || rp {
		return
	}
	if info, err := os.Lstat(oldPath); err == nil && info.Mode().IsRegular() {
		_ = os.Remove(oldPath)
	}
}

// NeedsElevation reports whether the directory containing targetExe appears non-writable.
func NeedsElevation(targetExe string) bool {
	if strings.TrimSpace(targetExe) == "" {
		return true
	}
	f, err := os.CreateTemp(filepath.Dir(targetExe), ".spotify-ipfinder-write-test-*")
	if err != nil {
		return true
	}
	_ = f.Close()
	_ = os.Remove(f.Name())
	return false
}

func validateTargetExe(targetExe string) error {
	if strings.TrimSpace(targetExe) == "" || hasControlChars(targetExe) {
		return errors.New("invalid target executable path")
	}
	if strings.HasPrefix(targetExe, `\\`) || strings.HasPrefix(targetExe, "//") {
		return errors.New("refusing UNC target executable path")
	}
	if !filepath.IsAbs(targetExe) || !strings.EqualFold(filepath.Ext(targetExe), ".exe") {
		return errors.New("target executable must be an absolute .exe path")
	}
	if err := checkNoSymAncest(targetExe); err != nil {
		return fmt.Errorf("target executable path unsafe: %w", err)
	}
	info, err := os.Lstat(targetExe)
	if err != nil {
		return fmt.Errorf("stat target executable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("target executable must be a regular non-symlink file")
	}
	return nil
}

func openRegularFileNoSymlink(filePath string) (*os.File, error) {
	if rp, err := isReparsePoint(filePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect file: %w", err)
	} else if rp {
		return nil, errors.New("refusing non-regular or symlink file")
	}
	linfo, err := os.Lstat(filePath)
	if err != nil {
		return nil, fmt.Errorf("stat file: %w", err)
	}
	if !linfo.Mode().IsRegular() {
		return nil, errors.New("refusing non-regular or symlink file")
	}
	if linfo.Size() > MaxDownloadBytes {
		return nil, fmt.Errorf("file exceeds %d bytes", MaxDownloadBytes)
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("open file: %w", err)
	}
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, errors.New("file changed or replaced during open")
	}
	return f, nil
}

func removeRegularIfExists(filePath string) error {
	if rp, err := isReparsePoint(filePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect backup binary: %w", err)
	} else if rp {
		return errors.New("refusing to remove non-regular or symlink backup binary")
	}
	info, err := os.Lstat(filePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat backup binary: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("refusing to remove non-regular or symlink backup binary")
	}
	return os.Remove(filePath)
}

func sameOSFile(a, b string) (bool, error) {
	ia, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	ib, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(ia, ib), nil
}
