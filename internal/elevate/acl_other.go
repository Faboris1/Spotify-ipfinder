//go:build !windows

package elevate

import "os"

func isReparsePoint(_ os.FileInfo) bool {
	return false
}

func restrictHelperDir(_ string) error {
	return nil
}
