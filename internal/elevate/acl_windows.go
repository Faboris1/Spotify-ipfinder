//go:build windows

package elevate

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
	helperDirSDDL             = "D:P(A;OICI;GA;;;SY)(A;OICI;GA;;;BA)(A;OICI;GA;;;OW)"
)

var (
	procConvertStringSecurityDescriptorToSDW = advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	procGetSecurityDescriptorDacl            = advapi32.NewProc("GetSecurityDescriptorDacl")
	procSetNamedSecurityInfoW                = advapi32.NewProc("SetNamedSecurityInfoW")
	procLocalFree                            = kernel32.NewProc("LocalFree")
)

func isReparsePoint(info os.FileInfo) bool {
	attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok || attrs == nil {
		return false
	}
	return attrs.FileAttributes&fileAttributeReparsePoint != 0
}

func restrictHelperDir(dir string) error {
	sddlPtr, err := syscall.UTF16PtrFromString(helperDirSDDL)
	if err != nil {
		return fmt.Errorf("encode SDDL: %w", err)
	}
	dirPtr, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return fmt.Errorf("encode helper dir %s: %w", dir, err)
	}
	var sd uintptr
	r1, _, callErr := procConvertStringSecurityDescriptorToSDW.Call(
		uintptr(unsafe.Pointer(sddlPtr)),
		sddlRevision1,
		uintptr(unsafe.Pointer(&sd)),
		0,
	)
	if r1 == 0 || sd == 0 {
		return fmt.Errorf("convert SDDL for %s: %w", dir, callErr)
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
		return fmt.Errorf("extract DACL for %s: %w", dir, callErr)
	}
	ret, _, _ := procSetNamedSecurityInfoW.Call(
		uintptr(unsafe.Pointer(dirPtr)),
		seFileObject,
		daclSecurityInformation|protectedDACLSecurityInfo,
		0, 0, dacl, 0,
	)
	if ret != 0 {
		return fmt.Errorf("SetNamedSecurityInfoW(%s): %w", dir, syscall.Errno(ret))
	}
	return nil
}
