//go:build !windows

package ui

import (
	"io"
	"os"
)

// InitConsole is a no-op on non-Windows platforms.
func InitConsole() func() {
	return func() {}
}

// IsTTY reports whether w is backed by a character device terminal.
func IsTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || f == nil {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

// IsStandaloneConsole always returns false on non-Windows platforms.
func IsStandaloneConsole() bool {
	return false
}
