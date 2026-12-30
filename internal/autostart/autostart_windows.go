//go:build windows

package autostart

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

const createNoWindow = 0x08000000

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procGetOEMCP            = kernel32.NewProc("GetOEMCP")
	procMultiByteToWideChar = kernel32.NewProc("MultiByteToWideChar")
)

func platformSupported() bool {
	return true
}

func schtasksPath() string {
	return defaultWindowsSchtasks(os.Getenv("SystemRoot"))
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
