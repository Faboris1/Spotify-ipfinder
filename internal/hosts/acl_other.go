//go:build !windows

package hosts

import "os"

// ProtectedBackupDir returns an empty string on non-Windows platforms.
func ProtectedBackupDir() string {
	return ""
}

func isReparsePoint(_ os.FileInfo) bool {
	return false
}

func applyProtectedDACL(_ string) error {
	return nil
}
