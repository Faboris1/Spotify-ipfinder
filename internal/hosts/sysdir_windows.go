//go:build windows

package hosts

import "github.com/Faboris1/Spotify-ipfinder/internal/winutil"

func systemDir() string {
	return winutil.EffectiveSystemDir()
}
