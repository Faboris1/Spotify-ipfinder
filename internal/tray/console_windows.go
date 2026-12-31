//go:build windows

package tray

import (
	"fmt"
	"os/exec"
	"syscall"
)

const (
	swHide          = 0
	createNoWindow  = 0x08000000
	detachedProcess = 0x00000008
)

// HideConsoleWindow hides the process console window when one is attached.
func HideConsoleWindow() {
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd != 0 {
		procShowWindow.Call(hwnd, swHide)
	}
}

// LaunchTrayDetached starts exePath with args as a detached windowless process.
func LaunchTrayDetached(exePath string, args []string) error {
	if exePath == "" {
		return fmt.Errorf("tray: empty executable path")
	}
	cmd := buildDetachedCmd(exePath, args)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func buildDetachedCmd(exePath string, args []string) *exec.Cmd {
	cmd := exec.Command(exePath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow | detachedProcess,
	}
	return cmd
}
