package fsutil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

// DefaultRetryDelays provides bounded backoff for transient sharing or access
// violations during atomic rename (e.g., Windows Defender/AV scanning).
var DefaultRetryDelays = []time.Duration{
	50 * time.Millisecond,
	100 * time.Millisecond,
	150 * time.Millisecond,
	200 * time.Millisecond,
	300 * time.Millisecond,
}

// AtomicWriteOptions configures AtomicWriteFile.
type AtomicWriteOptions struct {
	// Perm specifies the target file mode on non-Windows platforms (defaults to 0600 when 0).
	Perm os.FileMode
	// TempPrefix prefixes the temporary sibling file name (defaults to ".tmp-").
	TempPrefix string
	// RetryDelays overrides backoff delays between rename attempts.
	// A nil slice uses DefaultRetryDelays; a non-nil empty slice disables retries.
	RetryDelays []time.Duration
	// PreserveDACL copies the existing target's Windows DACL onto the temp file before rename.
	PreserveDACL bool
	// RestoreReadOnly clears read-only to replace a read-only target and restores it afterward.
	RestoreReadOnly bool
	// Ctx cancels pending rename retries when done.
	Ctx context.Context
}

// OpenRegularFileLimited opens path after checking that neither path nor any
// ancestor is a symlink/redirecting reparse point, verifying via os.SameFile
// that the opened descriptor matches the Lstat target, is regular, and does not
// exceed maxBytes.
func OpenRegularFileLimited(path string, maxBytes int64) (*os.File, os.FileInfo, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil, errors.New("path must not be empty")
	}
	if maxBytes < 0 {
		return nil, nil, fmt.Errorf("invalid maxBytes %d", maxBytes)
	}
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return nil, nil, fmt.Errorf("validate path %s: %w", path, err)
	}
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if err := checkRegularInfo(path, linfo, maxBytes); err != nil {
		return nil, nil, err
	}
	return openAndVerifySameRegular(path, linfo, maxBytes)
}

func openAndVerifySameRegular(path string, linfo os.FileInfo, maxBytes int64) (*os.File, os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, nil, fmt.Errorf("file changed during open: %s", path)
	}
	if err := checkRegularInfo(path, finfo, maxBytes); err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, finfo, nil
}

func checkRegularInfo(path string, info os.FileInfo, maxBytes int64) error {
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("refusing non-regular or symlink file %s", path)
	}
	if info.Size() > maxBytes {
		return fmt.Errorf("file %s exceeds maximum allowed size (%d > %d bytes)", path, info.Size(), maxBytes)
	}
	return nil
}

// ReadRegularFileLimited reads path safely up to maxBytes using
// OpenRegularFileLimited and guards against concurrent growth past maxBytes.
func ReadRegularFileLimited(path string, maxBytes int64) ([]byte, os.FileInfo, error) {
	f, info, err := OpenRegularFileLimited(path, maxBytes)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", path, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, nil, fmt.Errorf("file %s exceeds maximum allowed size (%d bytes)", path, maxBytes)
	}
	return data, info, nil
}

// WriteSyncClose writes all of data to f, calls Sync, and closes f.
// On write or sync error, f is always closed before returning.
func WriteSyncClose(f *os.File, data []byte) error {
	if f == nil {
		return errors.New("file handle is nil")
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write temp file %s: %w", f.Name(), err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync temp file %s: %w", f.Name(), err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temp file %s: %w", f.Name(), err)
	}
	return nil
}

// CheckReplaceTarget verifies that path and all its ancestors contain no
// symlinks or redirecting reparse points, and that an existing target is a
// regular file. It calls CheckNoSymlinkAncestors once (which already inspects
// path itself on iteration 0).
func CheckReplaceTarget(path string) error {
	_, _, err := inspectReplaceTarget(path)
	return err
}

func inspectReplaceTarget(dst string) (os.FileMode, bool, error) {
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

func tempPattern(prefix string) string {
	if prefix == "" {
		return ".tmp-*.tmp"
	}
	if strings.ContainsRune(prefix, '*') {
		return prefix
	}
	return prefix + "*.tmp"
}

// AtomicWriteFile writes data to a sibling temp file, fsyncs, optionally
// preserves the target's Windows DACL, and atomically renames it into path
// with context-aware backoff retries on transient sharing/access violations.
func AtomicWriteFile(path string, data []byte, opts AtomicWriteOptions) error {
	if opts.Ctx != nil {
		if err := opts.Ctx.Err(); err != nil {
			return err
		}
	}
	origPerm, hadTarget, err := inspectReplaceTarget(path)
	if err != nil {
		return err
	}
	tmpPath, err := createWrittenTemp(path, data, opts, hadTarget)
	if err != nil {
		return err
	}
	cleanup := func() { _ = os.Remove(tmpPath) }

	if err := replaceWithRetry(tmpPath, path, opts); err != nil {
		cleanup()
		return fmt.Errorf("replace %s: %w", path, err)
	}
	if opts.RestoreReadOnly && hadTarget && origPerm&0o200 == 0 {
		_ = restoreReadOnly(path, origPerm)
	}
	return nil
}

func createWrittenTemp(path string, data []byte, opts AtomicWriteOptions, hadTarget bool) (string, error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, tempPattern(opts.TempPrefix))
	if err != nil {
		return "", fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	if err := WriteSyncClose(tmp, data); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := applyTempSecurity(path, tmpPath, opts, hadTarget); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return tmpPath, nil
}

func applyTempSecurity(targetPath, tmpPath string, opts AtomicWriteOptions, hadTarget bool) error {
	perm := opts.Perm
	if perm == 0 {
		perm = 0o600
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, perm); err != nil {
			return fmt.Errorf("chmod temp file %s: %w", tmpPath, err)
		}
		return nil
	}
	if opts.PreserveDACL && hadTarget {
		if err := winutil.CopyFileDACL(targetPath, tmpPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("preserve DACL for %s: %w", targetPath, err)
		}
	}
	return nil
}

func effectiveRetryDelays(opts AtomicWriteOptions) []time.Duration {
	if opts.RetryDelays != nil {
		return opts.RetryDelays
	}
	return DefaultRetryDelays
}

func replaceWithRetry(src, dst string, opts AtomicWriteOptions) error {
	return replaceWithRetryUsing(src, dst, opts, os.Rename)
}

func replaceWithRetryUsing(
	src, dst string,
	opts AtomicWriteOptions,
	renameFn func(string, string) error,
) error {
	delays := effectiveRetryDelays(opts)
	var lastErr error
	for attempt := 0; attempt <= len(delays); attempt++ {
		if opts.Ctx != nil {
			if err := opts.Ctx.Err(); err != nil {
				return err
			}
		}
		if attempt > 0 {
			if err := CheckReplaceTarget(dst); err != nil {
				return err
			}
		}
		err := renameFn(src, dst)
		if err == nil {
			return nil
		}
		lastErr = err
		if opts.RestoreReadOnly && errors.Is(err, os.ErrPermission) {
			done, roErr := renameReadOnly(src, dst, renameFn)
			if done {
				return roErr
			}
			if roErr != nil {
				lastErr = roErr
			}
		}
		if !isTransientRenameErr(err) || attempt == len(delays) {
			return lastErr
		}
		if err := sleepCtx(opts.Ctx, delays[attempt]); err != nil {
			return err
		}
	}
	return lastErr
}

func renameReadOnly(src, dst string, renameFn func(string, string) error) (bool, error) {
	info, err := os.Lstat(dst)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false, nil
	}
	origPerm := info.Mode().Perm()
	if origPerm&0o200 != 0 {
		return false, nil
	}
	if err := clearReadOnly(dst, origPerm); err != nil {
		return false, fmt.Errorf("clear read-only %s: %w", dst, err)
	}
	if retryErr := renameFn(src, dst); retryErr == nil {
		return true, nil
	} else {
		if rbErr := restoreReadOnly(dst, origPerm); rbErr != nil {
			return false, fmt.Errorf("%w (rollback read-only failed: %v)", retryErr, rbErr)
		}
		return false, retryErr
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if ctx == nil {
		time.Sleep(d)
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
