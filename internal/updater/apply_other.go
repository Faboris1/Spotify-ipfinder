//go:build !windows

package updater

import "errors"

// RelaunchUpdated is only supported on Windows.
func RelaunchUpdated(exePath string, args []string) error {
	return errors.New("self-update relaunch is only supported on Windows")
}
