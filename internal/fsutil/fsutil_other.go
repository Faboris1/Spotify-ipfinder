//go:build !windows

package fsutil

import (
	"errors"
	"os"
)

func isTransientRenameErr(err error) bool {
	return errors.Is(err, os.ErrPermission)
}

func clearReadOnly(path string, origPerm os.FileMode) error {
	return os.Chmod(path, origPerm|0o200)
}

func restoreReadOnly(path string, origPerm os.FileMode) error {
	return os.Chmod(path, origPerm)
}
