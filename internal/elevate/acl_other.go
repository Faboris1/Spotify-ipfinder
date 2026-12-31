//go:build !windows

package elevate

func restrictHelperDir(_ string) error {
	return nil
}
