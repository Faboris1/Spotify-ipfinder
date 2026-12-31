//go:build windows

package hosts

import (
	"os"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

func systemDir() string {
	return resolveSystemDir(winutil.SystemDirectory, os.Getenv("SystemRoot"))
}
