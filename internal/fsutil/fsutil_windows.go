//go:build windows

package fsutil

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func isTransientRenameErr(err error) bool {
	return errors.Is(err, os.ErrPermission) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

func setFileReadOnlyAttr(path string, readOnly bool) error {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fmt.Errorf("encode path %q: %w", path, err)
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		return err
	}
	var next uint32
	if readOnly {
		next = attrs | windows.FILE_ATTRIBUTE_READONLY
	} else {
		next = attrs &^ windows.FILE_ATTRIBUTE_READONLY
	}
	if next == attrs {
		return nil
	}
	return windows.SetFileAttributes(ptr, next)
}

func clearReadOnly(path string, _ os.FileMode) error {
	return setFileReadOnlyAttr(path, false)
}

func restoreReadOnly(path string, _ os.FileMode) error {
	return setFileReadOnlyAttr(path, true)
}
