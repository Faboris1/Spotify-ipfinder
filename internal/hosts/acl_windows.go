//go:build windows

package hosts

import (
	"path/filepath"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

// ProtectedBackupDir returns <ProgramData>\Spotify-ipfinder resolved via
// SHGetKnownFolderPath (never env vars), returning "" on resolution failure.
func ProtectedBackupDir() string {
	return protectedBackupDirFrom(winutil.KnownFolderProgramData)
}

func protectedBackupDirFrom(resolve func() (string, error)) string {
	pd, err := resolve()
	if err != nil {
		return ""
	}
	pd = strings.TrimSpace(pd)
	if pd == "" {
		return ""
	}
	return filepath.Join(pd, "Spotify-ipfinder")
}
