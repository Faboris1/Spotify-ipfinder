//go:build windows

package hosts

import (
	"os/exec"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

// hideConsoleCmd prevents a console window from flashing for child processes.
func hideConsoleCmd(cmd *exec.Cmd) {
	winutil.HideConsoleCmd(cmd)
}
