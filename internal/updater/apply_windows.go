//go:build windows

package updater

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

// RelaunchUpdated starts exePath as a detached hidden process without flashing a console.
func RelaunchUpdated(exePath string, args []string) error {
	if err := validateTargetExe(exePath); err != nil {
		return fmt.Errorf("relaunch target invalid: %w", err)
	}
	if err := winutil.LaunchDetached(exePath, args); err != nil {
		return fmt.Errorf("relaunch updated binary: %w", err)
	}
	return nil
}

func isTransientRenameErr(err error) bool {
	return errors.Is(err, os.ErrPermission) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
