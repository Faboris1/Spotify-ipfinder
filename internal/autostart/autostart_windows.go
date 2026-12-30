//go:build windows

package autostart

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const createNoWindow = 0x08000000

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procGetOEMCP            = kernel32.NewProc("GetOEMCP")
	procMultiByteToWideChar = kernel32.NewProc("MultiByteToWideChar")
	procGetSystemDirectoryW = kernel32.NewProc("GetSystemDirectoryW")
)

func platformSupported() bool {
	return true
}

func systemDir() string {
	return resolveSystemDir(callGetSystemDirectoryW, os.Getenv("SystemRoot"))
}

func callGetSystemDirectoryW() (string, bool) {
	buf := make([]uint16, 260)
	n, _, _ := procGetSystemDirectoryW.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return "", false
	}
	if int(n) >= len(buf) {
		larger := make([]uint16, n+1)
		n2, _, _ := procGetSystemDirectoryW.Call(uintptr(unsafe.Pointer(&larger[0])), uintptr(len(larger)))
		if n2 == 0 || int(n2) >= len(larger) {
			return "", false
		}
		return syscall.UTF16ToString(larger[:n2]), true
	}
	return syscall.UTF16ToString(buf[:n]), true
}

func schtasksPath() string {
	return filepath.Join(systemDir(), "schtasks.exe")
}

// ProtectedExePath returns %ProgramFiles%\Spotify-ipfinder\Spotify-ipfinder.exe
// on Windows (falling back to C:\Program Files\Spotify-ipfinder\Spotify-ipfinder.exe).
func ProtectedExePath() string {
	pf := strings.TrimSpace(os.Getenv("ProgramFiles"))
	if pf == "" {
		pf = `C:\Program Files`
	}
	return filepath.Join(pf, "Spotify-ipfinder", "Spotify-ipfinder.exe")
}

func defaultRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	return cmd.CombinedOutput()
}

// decodeOEM decodes bytes encoded in the Windows OEM code page (e.g. CP866)
// into UTF-8.
func decodeOEM(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	cp, _, _ := procGetOEMCP.Call()
	if cp == 0 {
		return string(b)
	}
	return decodeWithCodePage(uint32(cp), b)
}

func decodeWithCodePage(cp uint32, b []byte) string {
	if len(b) == 0 {
		return ""
	}
	n, _, _ := procMultiByteToWideChar.Call(
		uintptr(cp),
		0,
		uintptr(unsafe.Pointer(&b[0])),
		uintptr(len(b)),
		0,
		0,
	)
	if n == 0 {
		return string(b)
	}
	buf := make([]uint16, n)
	written, _, _ := procMultiByteToWideChar.Call(
		uintptr(cp),
		0,
		uintptr(unsafe.Pointer(&b[0])),
		uintptr(len(b)),
		uintptr(unsafe.Pointer(&buf[0])),
		n,
	)
	if written == 0 {
		return string(b)
	}
	return syscall.UTF16ToString(buf[:written])
}
