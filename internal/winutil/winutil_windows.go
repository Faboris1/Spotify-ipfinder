//go:build windows

package winutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                      = windows.NewLazySystemDLL("kernel32.dll")
	procGetOEMCP                  = kernel32.NewProc("GetOEMCP")
	procMultiByteToWideChar       = kernel32.NewProc("MultiByteToWideChar")
	advapi32                      = windows.NewLazySystemDLL("advapi32.dll")
	procLsaOpenPolicy             = advapi32.NewProc("LsaOpenPolicy")
	procLsaQueryInformationPolicy = advapi32.NewProc("LsaQueryInformationPolicy")
	procLsaFreeMemory             = advapi32.NewProc("LsaFreeMemory")
	procLsaClose                  = advapi32.NewProc("LsaClose")
)

const (
	adminOnlyDirSDDL               = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	adminUserROSDDL                = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FRFX;;;BU)"
	shareAll                       = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	policyViewLocalInfo            = 0x00000001
	policyAccountDomainInformation = 5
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
	domainSID  *windows.SID
}

// EnableSafeDLLSearch restricts default DLL loading to System32.
func EnableSafeDLLSearch() error {
	if err := windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32); err != nil {
		return fmt.Errorf("SetDefaultDllDirectories: %w", err)
	}
	return nil
}

// SystemDirectory returns the Windows System32 directory via GetSystemDirectoryW.
func SystemDirectory() (string, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return "", fmt.Errorf("GetSystemDirectory: %w", err)
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("GetSystemDirectory returned empty path")
	}
	return filepath.Clean(dir), nil
}

// KnownFolderProgramFiles resolves FOLDERID_ProgramFiles via SHGetKnownFolderPath.
func KnownFolderProgramFiles() (string, error) {
	return resolveKnownFolder(func() (string, error) {
		return windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, windows.KF_FLAG_DEFAULT)
	}, "ProgramFiles")
}

// KnownFolderProgramData resolves FOLDERID_ProgramData via SHGetKnownFolderPath.
func KnownFolderProgramData() (string, error) {
	return resolveKnownFolder(func() (string, error) {
		return windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT)
	}, "ProgramData")
}

func resolveKnownFolder(fn func() (string, error), name string) (string, error) {
	raw, err := fn()
	if err != nil {
		return "", fmt.Errorf("resolve known folder %s: %w", name, err)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || isUNCPath(trimmed) || !filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("invalid known folder %s path %q", name, raw)
	}
	return filepath.Clean(trimmed), nil
}

// DecodeOEM converts bytes in the active Windows OEM code page to UTF-8.
func DecodeOEM(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	cp, _, _ := procGetOEMCP.Call()
	if cp == 0 {
		return string(raw)
	}
	return decodeWithCodePage(uint32(cp), raw)
}

func decodeWithCodePage(cp uint32, raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	n, _, _ := procMultiByteToWideChar.Call(
		uintptr(cp), 0,
		uintptr(unsafe.Pointer(&raw[0])), uintptr(len(raw)),
		0, 0,
	)
	if n == 0 {
		return string(raw)
	}
	buf := make([]uint16, n)
	written, _, _ := procMultiByteToWideChar.Call(
		uintptr(cp), 0,
		uintptr(unsafe.Pointer(&raw[0])), uintptr(len(raw)),
		uintptr(unsafe.Pointer(&buf[0])), n,
	)
	if written == 0 {
		return string(raw)
	}
	return windows.UTF16ToString(buf[:written])
}

// IsReparsePoint checks FILE_ATTRIBUTE_REPARSE_POINT via GetFileAttributesW.
func IsReparsePoint(path string) (bool, error) {
	clean, err := cleanNonEmptyPath(path)
	if err != nil {
		return false, err
	}
	ptr, err := windows.UTF16PtrFromString(clean)
	if err != nil {
		return false, fmt.Errorf("encode path %q: %w", clean, err)
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		return false, wrapWinPathErr("GetFileAttributes", clean, err)
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

func wrapWinPathErr(op, path string, err error) error {
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return &os.PathError{Op: op, Path: path, Err: os.ErrNotExist}
	}
	return &os.PathError{Op: op, Path: path, Err: err}
}

// IsElevated reports whether the current process token is UAC-elevated.
func IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

type adminDirOps struct {
	checkAncestors func(string) error
	isElevated     func() bool
	mkdir          func(string) (bool, error)
	secureDir      func(dir string, existed, userReadOnly bool) error
}

// EnsureAdminOwnedDir creates dir if needed, rejects reparse points on dir and
// ancestors, refuses pre-existing dirs owned by non-SYSTEM/Administrators SIDs,
// and sets OWNER=BUILTIN\Administrators plus a protected DACL via handle.
func EnsureAdminOwnedDir(dir string, userReadOnly bool) error {
	return ensureAdminOwnedDirWith(dir, userReadOnly, adminDirOps{
		checkAncestors: CheckNoSymlinkAncestors,
		isElevated:     IsElevated,
		mkdir:          mkdirTrackExisted,
		secureDir:      secureAdminDirHandle,
	})
}

func ensureAdminOwnedDirWith(dir string, userReadOnly bool, ops adminDirOps) error {
	clean, err := cleanNonEmptyPath(dir)
	if err != nil {
		return err
	}
	if err := ops.checkAncestors(clean); err != nil {
		return err
	}
	if !ops.isElevated() {
		return fmt.Errorf("ensure admin dir %q: %w", clean, ErrNotElevated)
	}
	existed, err := ops.mkdir(clean)
	if err != nil {
		return fmt.Errorf("create dir %q: %w", clean, err)
	}
	return ops.secureDir(clean, existed, userReadOnly)
}

func mkdirTrackExisted(clean string) (bool, error) {
	return mkdirTrackExistedWith(clean, os.Mkdir)
}

func mkdirTrackExistedWith(clean string, mkdir func(string, os.FileMode) error) (bool, error) {
	err := mkdir(clean, 0o700)
	if err == nil {
		return false, nil
	}
	if errors.Is(err, os.ErrExist) {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		parent := filepath.Dir(clean)
		if parent == clean {
			return false, err
		}
		if _, pErr := mkdirTrackExistedWith(parent, mkdir); pErr != nil {
			return false, pErr
		}
		if mkErr := mkdir(clean, 0o700); mkErr != nil {
			if errors.Is(mkErr, os.ErrExist) {
				return true, nil
			}
			return false, mkErr
		}
		return false, nil
	}
	return false, err
}

func adminDirSDDL(userReadOnly bool) string {
	if userReadOnly {
		return adminUserROSDDL
	}
	return adminOnlyDirSDDL
}

type setSecInfoFunc func(windows.Handle, windows.SE_OBJECT_TYPE, windows.SECURITY_INFORMATION, *windows.SID, *windows.SID, *windows.ACL, *windows.ACL) error

func secureAdminDirHandle(clean string, existed, userReadOnly bool) error {
	return secureAdminDirHandleWith(clean, existed, userReadOnly, windows.SetSecurityInfo)
}

func secureAdminDirHandleWith(clean string, existed, userReadOnly bool, setSecInfo setSecInfoFunc) error {
	const access = windows.READ_CONTROL | windows.WRITE_DAC | windows.WRITE_OWNER | windows.FILE_READ_ATTRIBUTES
	h, err := openDirHandleNoReparse(clean, access)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()

	if existed {
		if err := verifyHandleOwner(h, clean); err != nil {
			return err
		}
	}
	return setAdminOwnerAndProtectedDACL(h, clean, adminDirSDDL(userReadOnly), setSecInfo)
}

func setAdminOwnerAndProtectedDACL(h windows.Handle, path, sddl string, setSecInfo setSecInfoFunc) error {
	adminSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return fmt.Errorf("create administrators SID: %w", err)
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("parse SDDL for %q: %w", path, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("extract DACL for %q: %w", path, err)
	}
	const secInfo = windows.OWNER_SECURITY_INFORMATION |
		windows.DACL_SECURITY_INFORMATION |
		windows.PROTECTED_DACL_SECURITY_INFORMATION
	if err := setSecInfo(h, windows.SE_FILE_OBJECT, secInfo, adminSID, nil, dacl, nil); err != nil {
		return fmt.Errorf("SetSecurityInfo(%q): %w", path, err)
	}
	return nil
}

func localAccountDomainSID() (*windows.SID, error) {
	var policy uintptr
	oa := lsaObjectAttributes{length: uint32(unsafe.Sizeof(lsaObjectAttributes{}))}
	if status, _, _ := procLsaOpenPolicy.Call(0, uintptr(unsafe.Pointer(&oa)), policyViewLocalInfo, uintptr(unsafe.Pointer(&policy))); uint32(status) != 0 || policy == 0 {
		return nil, fmt.Errorf("LsaOpenPolicy: status %#x", uint32(status))
	}
	defer func() { _, _, _ = procLsaClose.Call(policy) }()

	var info *policyAccountDomainInfo
	if status, _, _ := procLsaQueryInformationPolicy.Call(policy, policyAccountDomainInformation, uintptr(unsafe.Pointer(&info))); uint32(status) != 0 || info == nil {
		return nil, fmt.Errorf("LsaQueryInformationPolicy: status %#x", uint32(status))
	}
	defer func() { _, _, _ = procLsaFreeMemory.Call(uintptr(unsafe.Pointer(info))) }()
	if info.domainSID == nil {
		return nil, errors.New("local account domain SID is nil")
	}
	return info.domainSID.Copy()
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
	adminSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return fmt.Errorf("create administrators SID: %w", err)
	}
	systemSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return fmt.Errorf("create SYSTEM SID: %w", err)
	}
	builtinAdminSID := localBuiltinAdminSID()
	if !isTrustedOwnerSID(owner, adminSID, systemSID, builtinAdminSID) {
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

// VerifyAdminOwnedFile verifies path is a regular non-reparse file with clean
// ancestors and an owner SID of BUILTIN\Administrators, NT AUTHORITY\SYSTEM, or
// the local machine's built-in Administrator account (RID -500).
func VerifyAdminOwnedFile(path string) error {
	clean, err := cleanNonEmptyPath(path)
	if err != nil {
		return err
	}
	if err := CheckNoSymlinkAncestors(clean); err != nil {
		return err
	}
	h, err := openFileHandleNoReparse(clean, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return verifyHandleOwner(h, clean)
}

// ApplyProtectedSDDL applies a protected DACL from an SDDL string to path via
// handle, rejecting reparse points and symlink ancestors.
func ApplyProtectedSDDL(path, sddl string) error {
	clean, err := cleanNonEmptyPath(path)
	if err != nil {
		return err
	}
	if err := CheckNoSymlinkAncestors(clean); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("parse SDDL for %q: %w", clean, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("extract DACL for %q: %w", clean, err)
	}
	h, _, err := openPathHandleNoReparse(clean, windows.READ_CONTROL|windows.WRITE_DAC|windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	const secInfo = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	if err := windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT, secInfo, nil, nil, dacl, nil); err != nil {
		return fmt.Errorf("SetSecurityInfo(%q): %w", clean, err)
	}
	return nil
}

// CopyFileDACL copies the DACL (including protected flag) from src to dst via
// handles opened with FILE_FLAG_OPEN_REPARSE_POINT.
func CopyFileDACL(src, dst string) error {
	srcClean, err := cleanNonEmptyPath(src)
	if err != nil {
		return err
	}
	dstClean, err := cleanNonEmptyPath(dst)
	if err != nil {
		return err
	}
	srcH, err := openFileHandleNoReparse(srcClean, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(srcH) }()

	sd, err := windows.GetSecurityInfo(srcH, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read DACL(%q): %w", srcClean, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("extract DACL(%q): %w", srcClean, err)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		return fmt.Errorf("read SD control(%q): %w", srcClean, err)
	}
	secInfo := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	if ctrl&windows.SE_DACL_PROTECTED != 0 {
		secInfo |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	dstH, err := openFileHandleNoReparse(dstClean, windows.READ_CONTROL|windows.WRITE_DAC|windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(dstH) }()
	if err := windows.SetSecurityInfo(dstH, windows.SE_FILE_OBJECT, secInfo, nil, nil, dacl, nil); err != nil {
		return fmt.Errorf("write DACL(%q): %w", dstClean, err)
	}
	return nil
}

func openPathHandleNoReparse(path string, access uint32) (windows.Handle, uint32, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, fmt.Errorf("encode path %q: %w", path, err)
	}
	const flags = windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT
	h, err := windows.CreateFile(ptr, access, shareAll, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return 0, 0, wrapWinPathErr("CreateFile", path, err)
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return 0, 0, fmt.Errorf("GetFileInformationByHandle(%q): %w", path, err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = windows.CloseHandle(h)
		return 0, 0, fmt.Errorf("%q: %w", path, ErrReparsePoint)
	}
	return h, info.FileAttributes, nil
}

func openDirHandleNoReparse(path string, access uint32) (windows.Handle, error) {
	h, attrs, err := openPathHandleNoReparse(path, access)
	if err != nil {
		return 0, err
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		_ = windows.CloseHandle(h)
		return 0, fmt.Errorf("%q is not a directory", path)
	}
	return h, nil
}

func openFileHandleNoReparse(path string, access uint32) (windows.Handle, error) {
	h, attrs, err := openPathHandleNoReparse(path, access)
	if err != nil {
		return 0, err
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = windows.CloseHandle(h)
		return 0, fmt.Errorf("%q is a directory, expected regular file", path)
	}
	return h, nil
}
