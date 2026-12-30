//go:build !windows

package hosts

import "os/exec"

// hideConsoleCmd is a no-op on non-Windows platforms.
func hideConsoleCmd(_ *exec.Cmd) {}
