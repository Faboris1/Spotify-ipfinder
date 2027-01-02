//go:build windows

package winutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	adminOnlyDirSDDL = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	adminUserROSDDL  = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FRFX;;;BU)"
)

type adminDirOps struct {
	checkAncestors func(string) error
	isElevated     func() bool
	mkdir          func(dir string, userReadOnly bool) error
	secureDir      func(dir string, userReadOnly bool) error
}

// EnsureAdminOwnedDir creates dir if needed with a creation-time protected SD
// (securing any newly created intermediate ancestors), rejects reparse points
// on dir and ancestors, verifies the opened handle is owned by SYSTEM or
// Administrators, and enforces OWNER=BUILTIN\Administrators plus a protected
// DACL via handle.
func EnsureAdminOwnedDir(dir string, userReadOnly bool) error {
	return ensureAdminOwnedDirWith(dir, userReadOnly, adminDirOps{
		checkAncestors: CheckNoSymlinkAncestors,
		isElevated:     IsElevated,
		mkdir:          createAdminDirTree,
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
	if err := ops.mkdir(clean, userReadOnly); err != nil {
		return fmt.Errorf("create dir %q: %w", clean, err)
	}
	return ops.secureDir(clean, userReadOnly)
}

func createAdminDirTree(clean string, userReadOnly bool) error {
	sd, err := windows.SecurityDescriptorFromString(adminDirSDDL(userReadOnly))
	if err != nil {
		return fmt.Errorf("parse SDDL for %q: %w", clean, err)
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}
	err = createDirRecursiveWith(clean, func(p string) error {
		return createDirectoryWithSA(p, sa)
	}, func(p string) error {
		return secureAdminDirHandle(p, userReadOnly)
	})
	runtime.KeepAlive(sd)
	return err
}

func createDirectoryWithSA(path string, sa *windows.SecurityAttributes) error {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fmt.Errorf("encode path %q: %w", path, err)
	}
	if err := windows.CreateDirectory(ptr, sa); err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return os.ErrExist
		}
		if errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return os.ErrNotExist
		}
		return err
	}
	return nil
}

func createDirRecursiveWith(clean string, mkdir func(string) error, secureCreated func(string) error) error {
	_, err := createDirTrackCreated(clean, mkdir, secureCreated)
	return err
}

func createDirTrackCreated(clean string, mkdir func(string) error, secureCreated func(string) error) (bool, error) {
	err := mkdir(clean)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	parent := filepath.Dir(clean)
	if parent == clean {
		return false, err
	}
	parentCreated, pErr := createDirTrackCreated(parent, mkdir, secureCreated)
	if pErr != nil {
		return false, pErr
	}
	if parentCreated && secureCreated != nil {
		if sErr := secureCreated(parent); sErr != nil {
			return false, sErr
		}
	}
	if mkErr := mkdir(clean); mkErr != nil {
		if errors.Is(mkErr, os.ErrExist) {
			return false, nil
		}
		return false, mkErr
	}
	return true, nil
}

func adminDirSDDL(userReadOnly bool) string {
	if userReadOnly {
		return adminUserROSDDL
	}
	return adminOnlyDirSDDL
}

type setSecInfoFunc func(windows.Handle, windows.SE_OBJECT_TYPE, windows.SECURITY_INFORMATION, *windows.SID, *windows.SID, *windows.ACL, *windows.ACL) error

func secureAdminDirHandle(clean string, userReadOnly bool) error {
	return secureAdminDirHandleWith(clean, userReadOnly, verifyHandleOwner, windows.SetSecurityInfo)
}

func secureAdminDirHandleWith(
	clean string,
	userReadOnly bool,
	verifyOwner func(windows.Handle, string) error,
	setSecInfo setSecInfoFunc,
) error {
	const access = windows.READ_CONTROL | windows.WRITE_DAC | windows.WRITE_OWNER | windows.FILE_READ_ATTRIBUTES
	h, err := openDirHandleNoReparse(clean, access)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()

	if verifyOwner == nil {
		return errors.New("owner verifier not configured")
	}
	if err := verifyOwner(h, clean); err != nil {
		return err
	}
	return setAdminOwnerAndProtectedDACL(h, clean, adminDirSDDL(userReadOnly), setSecInfo)
}

func setAdminOwnerAndProtectedDACL(h windows.Handle, path, sddl string, setSecInfo setSecInfoFunc) error {
	sids, err := getTrustedOwnerSIDs()
	if err != nil {
		return err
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
	if err := setSecInfo(h, windows.SE_FILE_OBJECT, secInfo, sids.adminSID, nil, dacl, nil); err != nil {
		return fmt.Errorf("SetSecurityInfo(%q): %w", path, err)
	}
	return nil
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

func isNoDACLSupportErr(err error) bool {
	return errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_INVALID_FUNCTION) ||
		errors.Is(err, windows.ERROR_NOT_SUPPORTED)
}

// CopyFileDACL copies the DACL (including protected flag) from src to dst via
// handles opened with FILE_FLAG_OPEN_REPARSE_POINT, verifying no symlink
// ancestors on either path. Non-NTFS volumes (FAT32/exFAT) lacking DACL support
// are handled gracefully without failing the caller's write.
func CopyFileDACL(src, dst string) error {
	srcClean, err := cleanNonEmptyPath(src)
	if err != nil {
		return err
	}
	dstClean, err := cleanNonEmptyPath(dst)
	if err != nil {
		return err
	}
	if err := CheckNoSymlinkAncestors(srcClean); err != nil {
		return err
	}
	if err := CheckNoSymlinkAncestors(dstClean); err != nil {
		return err
	}
	dacl, secInfo, err := readFileDACL(srcClean)
	if err != nil {
		if isNoDACLSupportErr(err) {
			return nil
		}
		return err
	}
	dstH, err := openFileHandleNoReparse(dstClean, windows.READ_CONTROL|windows.WRITE_DAC|windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(dstH) }()
	if err := windows.SetSecurityInfo(dstH, windows.SE_FILE_OBJECT, secInfo, nil, nil, dacl, nil); err != nil {
		if isNoDACLSupportErr(err) {
			return nil
		}
		return fmt.Errorf("write DACL(%q): %w", dstClean, err)
	}
	return nil
}

func readFileDACL(srcClean string) (*windows.ACL, windows.SECURITY_INFORMATION, error) {
	srcH, err := openFileHandleNoReparse(srcClean, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = windows.CloseHandle(srcH) }()

	sd, err := windows.GetSecurityInfo(srcH, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, 0, fmt.Errorf("read DACL(%q): %w", srcClean, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return nil, 0, fmt.Errorf("extract DACL(%q): %w", srcClean, err)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		return nil, 0, fmt.Errorf("read SD control(%q): %w", srcClean, err)
	}
	secInfo := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	if ctrl&windows.SE_DACL_PROTECTED != 0 {
		secInfo |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	return dacl, secInfo, nil
}
