//go:build !windows

package hosts

// ProtectedBackupDir returns an empty string on non-Windows platforms.
func ProtectedBackupDir() string {
	return ""
}
