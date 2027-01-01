package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	maxLogBytes           = 2 << 20
	logRotateRetryBackoff = 30 * time.Second
	trayLogDirName        = "logs"
	trayLogFileName       = "spotify-ipfinder.log"
)

type rotatingLog struct {
	mu               sync.Mutex
	path             string
	maxSize          int64
	file             *os.File
	size             int64
	closed           bool
	rotateRetryAfter time.Time
	writeErrs        int
	errOut           io.Writer
}

func logFilePath(dataDir string) string {
	return filepath.Join(dataDir, trayLogDirName, trayLogFileName)
}

func openRegularAppend(path string) (*os.File, int64, error) {
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return nil, 0, errors.New(i18n.Tf("cli.err.log_not_regular", path))
	}
	if rp, rpErr := winutil.IsReparsePoint(path); rpErr != nil && !errors.Is(rpErr, os.ErrNotExist) {
		return nil, 0, rpErr
	} else if rp {
		return nil, 0, errors.New(i18n.Tf("cli.err.log_not_regular", path))
	}
	linfo, lerr := os.Lstat(path)
	if lerr == nil {
		if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
			return nil, 0, errors.New(i18n.Tf("cli.err.log_not_regular", path))
		}
	} else if !errors.Is(lerr, os.ErrNotExist) {
		return nil, 0, lerr
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, 0, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	if !finfo.Mode().IsRegular() || (lerr == nil && !os.SameFile(linfo, finfo)) {
		_ = f.Close()
		return nil, 0, errors.New(i18n.Tf("cli.err.log_changed", path))
	}
	return f, finfo.Size(), nil
}

func openRotatingLog(path string, maxSize int64) (*rotatingLog, error) {
	if maxSize <= 0 {
		maxSize = maxLogBytes
	}
	dir := filepath.Dir(path)
	if err := winutil.CheckNoSymlinkAncestors(dir); err != nil {
		return nil, errors.New(i18n.Tf("cli.err.log_not_regular", dir))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, size, err := openRegularAppend(path)
	if err != nil {
		return nil, err
	}
	return &rotatingLog{path: path, maxSize: maxSize, file: f, size: size, errOut: os.Stderr}, nil
}

func checkBackupRegularOrAbsent(path string) error {
	if rp, rpErr := winutil.IsReparsePoint(path); rpErr != nil && !errors.Is(rpErr, os.ErrNotExist) {
		return rpErr
	} else if rp {
		return errors.New(i18n.Tf("cli.err.log_not_regular", path))
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New(i18n.Tf("cli.err.log_not_regular", path))
	}
	return nil
}

func (l *rotatingLog) rotateLocked(now time.Time) error {
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	backup := l.path + ".1"
	if err := checkBackupRegularOrAbsent(backup); err == nil {
		if err := os.Rename(l.path, backup); err == nil {
			f, openErr := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
			if openErr == nil {
				l.file = f
				l.size = 0
				l.rotateRetryAfter = time.Time{}
				return nil
			}
		}
	}
	l.rotateRetryAfter = now.Add(logRotateRetryBackoff)
	f, size, err := openRegularAppend(l.path)
	if err != nil {
		return err
	}
	l.file = f
	l.size = size
	return nil
}

func (l *rotatingLog) Printf(format string, args ...any) {
	if l == nil {
		return
	}
	now := time.Now()
	clean := ui.SanitizeText(fmt.Sprintf(format, args...))
	line := fmt.Sprintf("%s %s\n", now.Format(time.RFC3339), clean)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if l.file == nil {
		f, size, err := openRegularAppend(l.path)
		if err != nil {
			l.reportWriteErrLocked(err)
			return
		}
		l.file = f
		l.size = size
	}
	if l.size+int64(len(line)) > l.maxSize && (l.rotateRetryAfter.IsZero() || !now.Before(l.rotateRetryAfter)) {
		if err := l.rotateLocked(now); err != nil {
			l.reportWriteErrLocked(err)
			return
		}
	}
	n, err := l.file.WriteString(line)
	if err != nil {
		l.reportWriteErrLocked(err)
		_ = l.file.Close()
		l.file = nil
		return
	}
	l.writeErrs = 0
	l.size += int64(n)
}

func (l *rotatingLog) reportWriteErrLocked(err error) {
	l.writeErrs++
	if l.writeErrs == 1 && l.errOut != nil {
		_, _ = fmt.Fprintf(l.errOut, "warning: tray log write failed (%q): %v\n", l.path, err)
	}
}

func (l *rotatingLog) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}
