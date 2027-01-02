//go:build !windows

package autostart

import "context"

func platformSupported() bool {
	return false
}

func osNotFoundMessages() []string     { return nil }
func osAccessDeniedMessages() []string { return nil }

func schtasksPath() string {
	return ""
}

// ProtectedExePath returns an empty string on non-Windows platforms.
func ProtectedExePath() string {
	return ""
}

func isLockedFileErr(error) bool {
	return false
}

func defaultRunner(_ context.Context, _ string, _ ...string) ([]byte, error) {
	return nil, ErrUnsupported
}
