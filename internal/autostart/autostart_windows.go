//go:build windows

package autostart

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
	"golang.org/x/sys/windows"
)

var (
	osMsgOnce      sync.Once
	cachedNotFound []string
	cachedDenied   []string
)

func formatWinErrMsg(code uint32) string {
	var buf [512]uint16
	const flags = windows.FORMAT_MESSAGE_FROM_SYSTEM | windows.FORMAT_MESSAGE_IGNORE_INSERTS
	n, err := windows.FormatMessage(flags, 0, code, 0, buf[:], nil)
	if err != nil || n == 0 {
		return ""
	}
	msg := strings.TrimSpace(windows.UTF16ToString(buf[:n]))
	return strings.ToLower(strings.TrimRight(msg, "."))
}

func initOSMessages() {
	osMsgOnce.Do(func() {
		for _, code := range []uint32{uint32(windows.ERROR_FILE_NOT_FOUND), uint32(windows.ERROR_PATH_NOT_FOUND)} {
			if msg := formatWinErrMsg(code); msg != "" {
				cachedNotFound = append(cachedNotFound, msg)
			}
		}
		if msg := formatWinErrMsg(uint32(windows.ERROR_ACCESS_DENIED)); msg != "" {
			cachedDenied = append(cachedDenied, msg)
		}
	})
}

func osNotFoundMessages() []string {
	initOSMessages()
	return cachedNotFound
}

func osAccessDeniedMessages() []string {
	initOSMessages()
	return cachedDenied
}

func platformSupported() bool {
	return true
}

func schtasksPath() string {
	return filepath.Join(winutil.EffectiveSystemDir(), "schtasks.exe")
}

// ProtectedExePath returns <ProgramFiles>\Spotify-ipfinder\Spotify-ipfinder.exe
// resolved via SHGetKnownFolderPath (never env vars), returning "" on failure.
func ProtectedExePath() string {
	return protectedExePathFrom(winutil.KnownFolderProgramFiles)
}

func protectedExePathFrom(resolve func() (string, error)) string {
	pf, err := resolve()
	if err != nil {
		return ""
	}
	pf = strings.TrimSpace(pf)
	if pf == "" {
		return ""
	}
	return filepath.Join(pf, winutil.AppDirName, "Spotify-ipfinder.exe")
}

func isLockedFileErr(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

func defaultRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	winutil.HideConsoleCmd(cmd)
	return cmd.CombinedOutput()
}
