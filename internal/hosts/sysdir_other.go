//go:build !windows

package hosts

func systemDir() string {
	return ""
}
