//go:build windows

package hosts

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	sddlRevision1             = 1
	seFileObject              = 1
	daclSecurityInformation   = 0x00000004
	protectedDACLSecurityInfo = 0x80000000
	fileAttributeReparsePoint = 0x00000400
	protectedBackupDirSDDL    = "D:P(A;OICI;GA;;;SY)(A;OICI;GA;;;BA)(A;OICI;GRGX;;;BU)"
)

var (
	advapi32                                 = syscall.NewLazyDLL("advapi32.dll")
	procConvertStringSecurityDescriptorToSDW = advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	procGetSecurityDescriptorDacl            = advapi32.NewProc("GetSecurityDescriptorDacl")
	procSetNamedSecurityInfoW                = advapi32.NewProc("SetNamedSecurityInfoW")
	procLocalFree                            = kernel32.NewProc("LocalFree")
)

func syscallPtr(p *uint16) unsafe.Pointer {
	return unsafe.Pointer(p)
}

// ProtectedBackupDir returns %ProgramData%\Spotify-ipfinder on Windows
// (falling back to C:\ProgramData\Spotify-ipfinder).
func ProtectedBackupDir() string {
	return windowsProgramDataDir()
}

func isReparsePoint(info os.FileInfo) bool {
	attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok || attrs == nil {
		return false
	}
	return attrs.FileAttributes&fileAttributeReparsePoint != 0
}

func applyProtectedDACL(dir string) error {
	return applySDDLToPath(dir, protectedBackupDirSDDL)
}

func applySDDLToPath(path, sddl string) error {
	sddlPtr, err := syscall.UTF16PtrFromString(sddl)
	if err != nil {
		return fmt.Errorf("encode SDDL: %w", err)
	}
	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return fmt.Errorf("encode path %s: %w", path, err)
	}
	var sd uintptr
	r1, _, callErr := procConvertStringSecurityDescriptorToSDW.Call(
		uintptr(unsafe.Pointer(sddlPtr)),
		sddlRevision1,
		uintptr(unsafe.Pointer(&sd)),
		0,
	)
	if r1 == 0 || sd == 0 {
		return fmt.Errorf("convert SDDL for %s: %w", path, callErr)
	}
	defer func() { _, _, _ = procLocalFree.Call(sd) }()

	var daclPresent, daclDefaulted uint32
	var dacl uintptr
	r1, _, callErr = procGetSecurityDescriptorDacl.Call(
		sd,
		uintptr(unsafe.Pointer(&daclPresent)),
		uintptr(unsafe.Pointer(&dacl)),
		uintptr(unsafe.Pointer(&daclDefaulted)),
	)
	if r1 == 0 || daclPresent == 0 {
		return fmt.Errorf("extract DACL for %s: %w", path, callErr)
	}
	ret, _, _ := procSetNamedSecurityInfoW.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		seFileObject,
		daclSecurityInformation|protectedDACLSecurityInfo,
		0, 0, dacl, 0,
	)
	if ret != 0 {
		return fmt.Errorf("SetNamedSecurityInfoW(%s): %w", path, syscall.Errno(ret))
	}
	return nil
}
