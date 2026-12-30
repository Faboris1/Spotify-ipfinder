//go:build !windows

package autostart

import "context"

func platformSupported() bool {
	return false
}

func schtasksPath() string {
	return ""
}

// ProtectedExePath returns an empty string on non-Windows platforms.
func ProtectedExePath() string {
	return ""
}

func defaultRunner(_ context.Context, _ string, _ ...string) ([]byte, error) {
	return nil, ErrUnsupported
}

func decodeOEM(b []byte) string {
	return string(b)
}
