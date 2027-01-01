package winutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var (
	// ErrNotElevated indicates an operation requires Windows Administrator privileges.
	ErrNotElevated = errors.New("administrator privileges required")
	// ErrReparsePoint indicates a path or ancestor is a symlink or NTFS reparse point.
	ErrReparsePoint = errors.New("path is a symlink or reparse point")
	// ErrUntrustedOwner indicates an existing protected path is not owned by SYSTEM or Administrators.
	ErrUntrustedOwner = errors.New("path is owned by an untrusted security principal")
)

func cleanNonEmptyPath(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", errors.New("path must not be empty")
	}
	if strings.IndexByte(trimmed, 0) >= 0 {
		return "", errors.New("path contains NUL byte")
	}
	return filepath.Clean(trimmed), nil
}

// IsUNCPath reports whether p uses a UNC/device prefix (`\\` or `//`).
func IsUNCPath(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`)
}

// HasControlChars reports whether s contains ASCII C0 (<=0x1f), DEL (0x7f),
// or Unicode C1 (0x80..0x9f) control characters.
func HasControlChars(s string) bool {
	for _, r := range s {
		if r <= 0x1f || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}

// JoinWindowsPath joins base and elems using backslashes, trimming outer
// whitespace and duplicate separators.
func JoinWindowsPath(base string, elems ...string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(base), `\/`)
	parts := make([]string, 0, len(elems)+1)
	if trimmed != "" {
		parts = append(parts, trimmed)
	}
	for _, elem := range elems {
		if e := strings.Trim(strings.TrimSpace(elem), `\/`); e != "" {
			parts = append(parts, e)
		}
	}
	return strings.Join(parts, `\`)
}

// ResolveSystemDir returns the System32 directory from getSysDir, falling back
// to <systemRoot>\System32 (or C:\Windows\System32 when systemRoot is empty).
func ResolveSystemDir(getSysDir func() (string, error), systemRoot string) string {
	if getSysDir != nil {
		if dir, err := getSysDir(); err == nil && strings.TrimSpace(dir) != "" {
			return strings.TrimRight(strings.TrimSpace(dir), `\/`)
		}
	}
	if strings.TrimSpace(systemRoot) == "" {
		systemRoot = `C:\Windows`
	}
	return JoinWindowsPath(systemRoot, "System32")
}

// PathsEqual compares two cleaned filesystem paths (case-insensitively on Windows).
func PathsEqual(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// CheckNoSymlinkAncestors walks path and all existing ancestor directories up
// to the filesystem root, rejecting symlinks and Windows reparse points.
func CheckNoSymlinkAncestors(path string) error {
	return checkNoSymlinkAncestorsWith(path, IsReparsePoint)
}

func checkNoSymlinkAncestorsWith(path string, check func(string) (bool, error)) error {
	clean, err := cleanNonEmptyPath(path)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(clean)
	if err != nil {
		return fmt.Errorf("resolve absolute path %q: %w", clean, err)
	}
	cur := filepath.Clean(abs)
	for {
		rp, err := check(cur)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("inspect path %q: %w", cur, err)
			}
		} else if rp {
			return fmt.Errorf("%q: %w", cur, ErrReparsePoint)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil
		}
		cur = parent
	}
}
