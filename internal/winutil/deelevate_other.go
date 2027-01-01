//go:build !windows

package winutil

// LaunchDeElevated launches exePath using the interactive desktop shell's
// non-elevated token on Windows. On non-Windows platforms it returns an error.
func LaunchDeElevated(_ string, _ []string, _ string) error {
	return errUnsupportedPlatform
}
