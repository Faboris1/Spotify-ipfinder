//go:build windows

package tray

import (
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
	"golang.org/x/sys/windows"
)

const swHide = 0

// HideConsoleWindow hides the process console window when one is attached.
func HideConsoleWindow() {
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd != 0 {
		procShowWindow.Call(hwnd, swHide)
	}
}

// LaunchTrayDetached starts exePath with args as a detached windowless process.
func LaunchTrayDetached(exePath string, args []string) error {
	return winutil.LaunchDetached(exePath, args)
}

func buildDetachedCmd(exePath string, args []string) *exec.Cmd {
	cmd := exec.Command(exePath, args...)
	cmd.Dir = filepath.Dir(exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
	return cmd
}
