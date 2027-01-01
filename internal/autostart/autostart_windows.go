//go:build windows

package autostart

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
	"golang.org/x/sys/windows"
)

const createNoWindow = 0x08000000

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
	return strings.ToLower(strings.TrimSpace(windows.UTF16ToString(buf[:n])))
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

func systemDir() string {
	return winutil.ResolveSystemDir(winutil.SystemDirectory, os.Getenv("SystemRoot"))
}

func schtasksPath() string {
	return filepath.Join(systemDir(), "schtasks.exe")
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
	return filepath.Join(pf, "Spotify-ipfinder", "Spotify-ipfinder.exe")
}

func defaultRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	return cmd.CombinedOutput()
}
