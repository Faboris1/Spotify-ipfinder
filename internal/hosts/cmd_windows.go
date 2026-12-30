//go:build windows

package hosts

import (
	"os/exec"
	"syscall"
)

// hideConsoleCmd prevents a console window from flashing for child processes.
func hideConsoleCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}
