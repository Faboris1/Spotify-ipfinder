package elevate

import (
	"errors"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

// ErrUACCancelled is returned when the user declines the Windows UAC prompt.
var ErrUACCancelled = errors.New("uac cancelled")

// ErrWaitTimeout is returned when waiting for an elevated helper process times out.
var ErrWaitTimeout = errors.New("elevated helper timed out")

// FormatArgs quotes and escapes args according to Windows CommandLineToArgvW
// rules so arguments containing spaces, tabs, quotes, or trailing backslashes
// round-trip losslessly without invoking a shell.
func FormatArgs(args []string) string {
	return winutil.FormatCommandLine(args)
}
