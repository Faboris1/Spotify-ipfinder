package hosts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/fsutil"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

var (
	chmodRestoreFn   = os.Chmod
	warnChmodRestore = func(path string, err error) {
		fmt.Fprintf(os.Stderr, "warning: restore read-only mode on %s: %v\n", path, err)
	}
	replaceRetryDelays = fsutil.DefaultRetryDelays
)

func readHostsFile(hostsPath string) ([]byte, os.FileMode, error) {
	data, perm, err := readRegularFileLimited(hostsPath, maxHostsBytes)
	if err != nil {
		return nil, 0, fmt.Errorf("read hosts %s: %w", hostsPath, err)
	}
	return data, perm, nil
}

func readRegularFileLimited(path string, maxBytes int64) ([]byte, os.FileMode, error) {
	data, info, err := fsutil.ReadRegularFileLimited(path, maxBytes)
	if err != nil {
		return nil, 0, err
	}
	return data, info.Mode().Perm(), nil
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	return atomicWriteFileCtx(context.Background(), path, data, perm)
}

func atomicWriteFileCtx(ctx context.Context, path string, data []byte, perm os.FileMode) error {
	origPerm, hadTarget, err := targetPermForRestore(path)
	if err != nil {
		return err
	}
	opts := fsutil.AtomicWriteOptions{
		Perm:            perm,
		TempPrefix:      ".hosts-",
		RetryDelays:     replaceRetryDelays,
		PreserveDACL:    true,
		RestoreReadOnly: true,
		Ctx:             ctx,
	}
	if err := fsutil.AtomicWriteFile(path, data, opts); err != nil {
		return err
	}
	if runtime.GOOS == "windows" && hadTarget && origPerm&0o200 == 0 {
		restoreReadOnlyPerm(path, origPerm)
	}
	return nil
}

func targetPermForRestore(path string) (os.FileMode, bool, error) {
	if runtime.GOOS != "windows" {
		return 0, false, nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, false, nil
		}
		return 0, false, nil
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return 0, false, nil
	}
	return info.Mode().Perm(), true, nil
}

func createTempFileSync(dst string, data []byte, perm os.FileMode) (string, error) {
	if err := fsutil.CheckReplaceTarget(dst); err != nil {
		return "", err
	}
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".hosts-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	if err := writeSyncClose(tmp, data, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, perm); err != nil {
			_ = os.Remove(tmpPath)
			return "", fmt.Errorf("chmod temp file %s: %w", tmpPath, err)
		}
	}
	return tmpPath, nil
}

func restoreReadOnlyPerm(path string, origPerm os.FileMode) {
	if err := chmodRestoreFn(path, origPerm); err != nil && warnChmodRestore != nil {
		warnChmodRestore(path, err)
	}
}

func writeSyncClose(f *os.File, data []byte, _ string) error {
	return fsutil.WriteSyncClose(f, data)
}

func replaceWithRetry(src, dst string) error {
	return replaceWithRetryCtx(context.Background(), src, dst)
}

func replaceWithRetryCtx(ctx context.Context, src, dst string) error {
	var lastErr error
	for attempt := 0; attempt <= len(replaceRetryDelays); attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if err := fsutil.CheckReplaceTarget(dst); err != nil {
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
		if attempt == len(replaceRetryDelays) {
			return lastErr
		}
		if err := sleepCtx(ctx, replaceRetryDelays[attempt]); err != nil {
			return err
		}
	}
	return lastErr
}

func renameReadOnly(src, dst string) (bool, error) {
	if err := winutil.CheckNoSymlinkAncestors(dst); err != nil {
		return false, err
	}
	info, err := os.Lstat(dst)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false, nil
	}
	origMode := info.Mode().Perm()
	if origMode&0o200 != 0 {
		return false, nil
	}
	if err := os.Chmod(dst, origMode|0o200); err != nil {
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
