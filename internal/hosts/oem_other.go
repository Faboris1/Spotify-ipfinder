//go:build !windows

package hosts

func decodeOEM(b []byte) string {
	return string(b)
}
