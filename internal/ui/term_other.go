//go:build !windows

package ui

import (
	"io"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

// InitConsole is a no-op on non-Windows platforms.
func InitConsole() func() {
	return func() {}
}

// IsTTY reports whether w is backed by an interactive terminal device.
func IsTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || f == nil {
		return false
	}
	_, err := unix.IoctlGetTermios(int(f.Fd()), ioctlReadTermios)
	runtime.KeepAlive(f)
	return err == nil
}

// IsStandaloneConsole always returns false on non-Windows platforms.
func IsStandaloneConsole() bool {
	return false
}
