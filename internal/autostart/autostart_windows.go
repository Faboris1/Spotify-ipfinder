//go:build windows

package autostart

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const createNoWindow = 0x08000000

func platformSupported() bool {
	return true
}

func systemDir() string {
	return resolveSystemDir(winutil.SystemDirectory, os.Getenv("SystemRoot"))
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
