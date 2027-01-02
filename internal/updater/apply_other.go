//go:build !windows

package updater

import (
	"errors"
	"os"
)

// RelaunchUpdated is only supported on Windows.
func RelaunchUpdated(exePath string, args []string) error {
	return errors.New("self-update relaunch is only supported on Windows")
}

func isTransientRenameErr(err error) bool {
	return errors.Is(err, os.ErrPermission)
}
