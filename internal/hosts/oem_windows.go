//go:build windows

package hosts

import (
	"syscall"
	"unsafe"
)

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procGetOEMCP            = kernel32.NewProc("GetOEMCP")
	procMultiByteToWideChar = kernel32.NewProc("MultiByteToWideChar")
)

// decodeOEM decodes bytes encoded in the system Windows OEM code page
// (e.g. CP866 on Russian Windows) into a UTF-8 string using Win32 APIs.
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
