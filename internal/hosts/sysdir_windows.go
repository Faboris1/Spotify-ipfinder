//go:build windows

package hosts

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var procGetSystemDirectoryW = kernel32.NewProc("GetSystemDirectoryW")

func systemDir() string {
	return resolveSystemDir(callGetSystemDirectoryW, os.Getenv("SystemRoot"))
}

func callGetSystemDirectoryW() (string, bool) {
	buf := make([]uint16, 260)
	return getSystemDirWithBuf(buf)
}

func getSystemDirWithBuf(buf []uint16) (string, bool) {
	if len(buf) == 0 {
		return "", false
	}
	n, _, _ := procGetSystemDirectoryW.Call(
		uintptr(syscallPtr(&buf[0])),
		uintptr(len(buf)),
	)
	if n == 0 {
		return "", false
	}
	if int(n) >= len(buf) {
		larger := make([]uint16, n+1)
		n2, _, _ := procGetSystemDirectoryW.Call(
			uintptr(syscallPtr(&larger[0])),
			uintptr(len(larger)),
		)
		if n2 == 0 || int(n2) >= len(larger) {
			return "", false
		}
		return syscall.UTF16ToString(larger[:n2]), true
	}
	return syscall.UTF16ToString(buf[:n]), true
}

func windowsProgramDataDir() string {
	pd := strings.TrimSpace(os.Getenv("ProgramData"))
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, "Spotify-ipfinder")
}
