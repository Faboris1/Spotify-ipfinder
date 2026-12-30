//go:build windows

package elevate

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const (
	sddlRevision1             = 1
	seFileObject              = 1
	daclSecurityInformation   = 0x00000004
	protectedDACLSecurityInfo = 0x80000000
	fileAttributeReparsePoint = 0x00000400
	tokenUserClass            = 1
	maxWindowsSIDLen          = 184
	maxTokenUserBytes         = 4096
	errorInsufficientBuffer   = syscall.Errno(122)
)

var (
	procConvertStringSecurityDescriptorToSDW = advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	procConvertSidToStringSidW               = advapi32.NewProc("ConvertSidToStringSidW")
	procGetSecurityDescriptorDacl            = advapi32.NewProc("GetSecurityDescriptorDacl")
	procSetNamedSecurityInfoW                = advapi32.NewProc("SetNamedSecurityInfoW")
	procLocalFree                            = kernel32.NewProc("LocalFree")
)

type sidAndAttributes struct {
	Sid        uintptr
	Attributes uint32
}

type tokenUser struct {
	User sidAndAttributes
}

func isReparsePoint(info os.FileInfo) bool {
	attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok || attrs == nil {
		return false
	}
	return attrs.FileAttributes&fileAttributeReparsePoint != 0
}

func isValidWindowsSID(sid string) bool {
	if len(sid) > maxWindowsSIDLen || !strings.HasPrefix(sid, "S-1-") {
		return false
	}
	parts := strings.Split(sid[len("S-1-"):], "-")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if len(part) == 0 {
			return false
		}
		for i := 0; i < len(part); i++ {
			if part[i] < '0' || part[i] > '9' {
				return false
			}
		}
	}
	return true
}

func buildHelperDirSDDL(userSID string) (string, error) {
	if !isValidWindowsSID(userSID) {
		return "", fmt.Errorf("invalid Windows SID %q", userSID)
	}
	return "D:P(A;OICI;GA;;;SY)(A;OICI;GA;;;BA)(A;OICI;GA;;;" + userSID + ")", nil
}

func currentUserSID() (string, error) {
	processHandle, _, _ := procGetCurrentProcess.Call()
	var token syscall.Handle
	r1, _, callErr := procOpenProcessToken.Call(
		processHandle,
		uintptr(tokenQuery),
		uintptr(unsafe.Pointer(&token)),
	)
	if r1 == 0 {
		return "", fmt.Errorf("OpenProcessToken: %w", callErr)
	}
	defer func() { _ = syscall.CloseHandle(token) }()

	return tokenUserSID(token)
}

func tokenUserSID(token syscall.Handle) (string, error) {
	var retLen uint32
	r1, _, callErr := procGetTokenInformation.Call(
		uintptr(token),
		uintptr(tokenUserClass),
		0,
		0,
		uintptr(unsafe.Pointer(&retLen)),
	)
	if r1 != 0 || callErr != errorInsufficientBuffer || retLen < uint32(unsafe.Sizeof(tokenUser{})) || retLen > maxTokenUserBytes {
		return "", fmt.Errorf("GetTokenInformation size query: %w", callErr)
	}
	wordSize := unsafe.Sizeof(uintptr(0))
	buf := make([]uintptr, (uintptr(retLen)+wordSize-1)/wordSize)
	bufBytes := uintptr(len(buf)) * wordSize
	r1, _, callErr = procGetTokenInformation.Call(
		uintptr(token),
		uintptr(tokenUserClass),
		uintptr(unsafe.Pointer(&buf[0])),
		bufBytes,
		uintptr(unsafe.Pointer(&retLen)),
	)
	if r1 == 0 {
		return "", fmt.Errorf("GetTokenInformation: %w", callErr)
	}
	sidPtr := (*tokenUser)(unsafe.Pointer(&buf[0])).User.Sid
	if sidPtr == 0 {
		return "", errors.New("token user SID pointer is nil")
	}
	defer runtime.KeepAlive(buf)
	return sidPtrToString(sidPtr)
}

func sidPtrToString(sidPtr uintptr) (string, error) {
	var strPtr *uint16
	r1, _, callErr := procConvertSidToStringSidW.Call(
		sidPtr,
		uintptr(unsafe.Pointer(&strPtr)),
	)
	if r1 == 0 || strPtr == nil {
		return "", fmt.Errorf("ConvertSidToStringSidW: %w", callErr)
	}
	defer func() { _, _, _ = procLocalFree.Call(uintptr(unsafe.Pointer(strPtr))) }()

	sid, ok := utf16PtrToBoundedString(strPtr, maxWindowsSIDLen)
	if !ok {
		return "", fmt.Errorf("SID string exceeds %d characters", maxWindowsSIDLen)
	}
	return sid, nil
}

func utf16PtrToBoundedString(ptr *uint16, maxLen int) (string, bool) {
	if ptr == nil || maxLen < 0 {
		return "", false
	}
	for i := 0; i <= maxLen; i++ {
		ch := *(*uint16)(unsafe.Add(unsafe.Pointer(ptr), uintptr(i)*unsafe.Sizeof(uint16(0))))
		if ch == 0 {
			return syscall.UTF16ToString(unsafe.Slice(ptr, i)), true
		}
	}
	return "", false
}

func restrictHelperDir(dir string) error {
	sid, err := currentUserSID()
	if err != nil {
		return fmt.Errorf("resolve current user SID: %w", err)
	}
	sddl, err := buildHelperDirSDDL(sid)
	if err != nil {
		return fmt.Errorf("build helper dir SDDL: %w", err)
	}
	return applyProtectedSDDL(dir, sddl)
}

func applyProtectedSDDL(dir, sddl string) error {
	sddlPtr, err := syscall.UTF16PtrFromString(sddl)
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
