//go:build windows

package winutil

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

type fileAttributeTagInfo struct {
	FileAttributes uint32
	ReparseTag     uint32
}

// isAllowedCloudPlaceholderTag allowlists ONLY Microsoft OneDrive Cloud Files
// placeholder tags (IO_REPARSE_TAG_CLOUD through IO_REPARSE_TAG_CLOUD_F).
// Symlinks, mount points/junctions, AppExecLink, and all unknown tags fail closed.
func isAllowedCloudPlaceholderTag(tag uint32) bool {
	return (tag&0xF0000000) == 0x90000000 && (tag&0x0FFF0FFF) == 0x0000001A
}

// IsReparsePoint reports whether path is a redirecting reparse point (symlink,
// junction/mount point, AppExecLink, or unknown tag). Only OneDrive Cloud Files
// placeholder tags are treated as non-redirecting.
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
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return false, nil
	}
	return inspectReparsePointHandle(ptr, clean)
}

func inspectReparsePointHandle(ptr *uint16, clean string) (bool, error) {
	const flags = windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT
	h, err := windows.CreateFile(ptr, windows.FILE_READ_ATTRIBUTES, shareAll, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return true, wrapWinPathErr("CreateFile", clean, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return isHandleRedirectingReparse(h, clean)
}

func isHandleRedirectingReparse(h windows.Handle, clean string) (bool, error) {
	var tagInfo fileAttributeTagInfo
	err := windows.GetFileInformationByHandleEx(
		h,
		windows.FileAttributeTagInfo,
		(*byte)(unsafe.Pointer(&tagInfo)),
		uint32(unsafe.Sizeof(tagInfo)),
	)
	runtime.KeepAlive(&tagInfo)
	if err != nil {
		return true, wrapWinPathErr("GetFileInformationByHandleEx", clean, err)
	}
	if tagInfo.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return false, nil
	}
	return !isAllowedCloudPlaceholderTag(tagInfo.ReparseTag), nil
}

func wrapWinPathErr(op, path string, err error) error {
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return &os.PathError{Op: op, Path: path, Err: os.ErrNotExist}
	}
	return &os.PathError{Op: op, Path: path, Err: err}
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
		rp, rpErr := isHandleRedirectingReparse(h, path)
		if rpErr != nil {
			_ = windows.CloseHandle(h)
			return 0, 0, rpErr
		}
		if rp {
			_ = windows.CloseHandle(h)
			return 0, 0, fmt.Errorf("%q: %w", path, ErrReparsePoint)
		}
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
	ft, err := windows.GetFileType(h)
	if err != nil || ft != windows.FILE_TYPE_DISK {
		_ = windows.CloseHandle(h)
		if err != nil {
			return 0, fmt.Errorf("GetFileType(%q): %w", path, err)
		}
		return 0, fmt.Errorf("%q is not a disk file (type %d)", path, ft)
	}
	return h, nil
}
