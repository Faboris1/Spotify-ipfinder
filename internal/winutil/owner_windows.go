//go:build windows

package winutil

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procLsaOpenPolicy             = advapi32.NewProc("LsaOpenPolicy")
	procLsaQueryInformationPolicy = advapi32.NewProc("LsaQueryInformationPolicy")
	procLsaFreeMemory             = advapi32.NewProc("LsaFreeMemory")
	procLsaClose                  = advapi32.NewProc("LsaClose")
)

const (
	policyViewLocalInfo            = 0x00000001
	policyAccountDomainInformation = 5
	securityMaxSIDSize             = 68 // 8-byte header + up to 15 * 4-byte sub-authorities
)

type lsaObjectAttributes struct {
	length                   uint32
	rootDirectory            uintptr
	objectName               uintptr
	attributes               uint32
	securityDescriptor       uintptr
	securityQualityOfService uintptr
}

type lsaUnicodeString struct {
	length        uint16
	maximumLength uint16
	buffer        uintptr
}

type policyAccountDomainInfo struct {
	domainName lsaUnicodeString
	domainSID  uintptr
}

type trustedOwnerSIDs struct {
	adminSID        *windows.SID
	systemSID       *windows.SID
	builtinAdminSID *windows.SID
}

var (
	ownerSIDsMu  sync.Mutex
	ownerSIDsVal trustedOwnerSIDs
)

// getTrustedOwnerSIDs resolves trusted owner SIDs without permanently caching
// transient errors or a nil builtinAdminSID from LSA failures.
func getTrustedOwnerSIDs() (trustedOwnerSIDs, error) {
	ownerSIDsMu.Lock()
	defer ownerSIDsMu.Unlock()

	if ownerSIDsVal.adminSID == nil {
		adminSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
		if err != nil {
			return trustedOwnerSIDs{}, fmt.Errorf("create administrators SID: %w", err)
		}
		ownerSIDsVal.adminSID = adminSID
	}
	if ownerSIDsVal.systemSID == nil {
		systemSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
		if err != nil {
			return trustedOwnerSIDs{}, fmt.Errorf("create SYSTEM SID: %w", err)
		}
		ownerSIDsVal.systemSID = systemSID
	}
	if ownerSIDsVal.builtinAdminSID == nil {
		ownerSIDsVal.builtinAdminSID = localBuiltinAdminSID()
	}
	return ownerSIDsVal, nil
}

func readSelfMemory(addr uintptr, dst []byte) error {
	var read uintptr
	return windows.ReadProcessMemory(windows.CurrentProcess(), addr, &dst[0], uintptr(len(dst)), &read)
}

func localAccountDomainSID() (*windows.SID, error) {
	var policy uintptr
	oa := lsaObjectAttributes{length: uint32(unsafe.Sizeof(lsaObjectAttributes{}))}
	status, _, _ := procLsaOpenPolicy.Call(0, uintptr(unsafe.Pointer(&oa)), policyViewLocalInfo, uintptr(unsafe.Pointer(&policy)))
	runtime.KeepAlive(&oa)
	if uint32(status) != 0 || policy == 0 {
		return nil, fmt.Errorf("LsaOpenPolicy: status %#x", uint32(status))
	}
	defer func() { _, _, _ = procLsaClose.Call(policy) }()

	var infoPtr uintptr
	status, _, _ = procLsaQueryInformationPolicy.Call(policy, policyAccountDomainInformation, uintptr(unsafe.Pointer(&infoPtr)))
	if uint32(status) != 0 || infoPtr == 0 {
		return nil, fmt.Errorf("LsaQueryInformationPolicy: status %#x", uint32(status))
	}
	defer func() { _, _, _ = procLsaFreeMemory.Call(infoPtr) }()

	return decodeAccountDomainSID(infoPtr)
}

func decodeAccountDomainSID(infoPtr uintptr) (*windows.SID, error) {
	var raw [unsafe.Sizeof(policyAccountDomainInfo{})]byte
	if err := readSelfMemory(infoPtr, raw[:]); err != nil {
		return nil, fmt.Errorf("read policyAccountDomainInfo: %w", err)
	}
	sidOffset := unsafe.Offsetof(policyAccountDomainInfo{}.domainSID)
	sidAddr := *(*uintptr)(unsafe.Pointer(&raw[sidOffset]))
	if sidAddr == 0 {
		return nil, errors.New("local account domain SID is nil")
	}
	return copySIDFromAddr(sidAddr)
}

func copySIDFromAddr(sidAddr uintptr) (*windows.SID, error) {
	var hdr [8]byte
	if err := readSelfMemory(sidAddr, hdr[:]); err != nil {
		return nil, fmt.Errorf("read SID header: %w", err)
	}
	if hdr[0] != 1 || hdr[1] == 0 {
		return nil, errors.New("invalid local account domain SID header")
	}
	sidLen := 8 + int(hdr[1])*4
	if sidLen > securityMaxSIDSize {
		return nil, errors.New("local account domain SID exceeds max size")
	}
	buf := make([]byte, sidLen)
	if err := readSelfMemory(sidAddr, buf); err != nil {
		return nil, fmt.Errorf("read SID bytes: %w", err)
	}
	sid := (*windows.SID)(unsafe.Pointer(&buf[0]))
	if !sid.IsValid() {
		return nil, errors.New("invalid local account domain SID")
	}
	return sid.Copy()
}

func localBuiltinAdminSID() *windows.SID {
	sid, err := localBuiltinAdminSIDWith(localAccountDomainSID, windows.CreateWellKnownDomainSid)
	if err != nil {
		return nil
	}
	return sid
}

func localBuiltinAdminSIDWith(
	getDomainSID func() (*windows.SID, error),
	createDomainSID func(windows.WELL_KNOWN_SID_TYPE, *windows.SID) (*windows.SID, error),
) (*windows.SID, error) {
	domainSID, err := getDomainSID()
	if err != nil || domainSID == nil {
		return nil, fmt.Errorf("resolve local account domain SID: %w", err)
	}
	return createDomainSID(windows.WinAccountAdministratorSid, domainSID)
}

func verifyHandleOwner(h windows.Handle, path string) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("GetSecurityInfo(%q): %w", path, err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("read owner(%q): %w", path, err)
	}
	sids, err := getTrustedOwnerSIDs()
	if err != nil {
		return err
	}
	if !isTrustedOwnerSID(owner, sids.adminSID, sids.systemSID, sids.builtinAdminSID) {
		return fmt.Errorf("%q owner %v: %w", path, owner, ErrUntrustedOwner)
	}
	return nil
}

func isTrustedOwnerSID(owner, adminSID, systemSID, builtinAdminSID *windows.SID) bool {
	if owner == nil {
		return false
	}
	if owner.Equals(adminSID) || owner.Equals(systemSID) {
		return true
	}
	return builtinAdminSID != nil && owner.Equals(builtinAdminSID)
}
