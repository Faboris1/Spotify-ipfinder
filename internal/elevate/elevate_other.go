//go:build !windows

package elevate

import (
	"errors"
	"os"
)

// IsAdmin reports whether the current process is running as root.
func IsAdmin() bool {
	return os.Geteuid() == 0
}

// RelaunchElevated is only supported on Windows.
func RelaunchElevated() error {
	return errors.New("UAC elevation is only supported on Windows")
}

// RelaunchElevatedWithArgs is only supported on Windows.
func RelaunchElevatedWithArgs(_ []string) error {
	return errors.New("UAC elevation is only supported on Windows")
}
