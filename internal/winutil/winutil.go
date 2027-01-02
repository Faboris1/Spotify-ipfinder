package winutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// AppDirName is the canonical application directory name under Program Files,
	// ProgramData, and LocalAppData.
	AppDirName = "Spotify-ipfinder"
	// UTF8BOM is the three-byte UTF-8 byte order mark.
	UTF8BOM = "\xef\xbb\xbf"

	maxWindowsSIDLen = 184
)

var (
	// ErrNotElevated indicates an operation requires Windows Administrator privileges.
	ErrNotElevated = errors.New("administrator privileges required")
	// ErrReparsePoint indicates a path or ancestor is a symlink or redirecting NTFS reparse point.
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

// IsUNCPath reports whether p uses any UNC/device prefix (`\\`, `//`, `\/`, or `/\`).
func IsUNCPath(p string) bool {
	return len(p) >= 2 && (p[0] == '\\' || p[0] == '/') && (p[1] == '\\' || p[1] == '/')
}

// IsValidSID reports whether sid is a syntactically valid Windows SID string
// matching S-1-<digits>-<digits>... up to 184 bytes.
func IsValidSID(sid string) bool {
	if len(sid) == 0 || len(sid) > maxWindowsSIDLen || !strings.HasPrefix(sid, "S-1-") {
		return false
	}
	parts := strings.Split(sid[len("S-1-"):], "-")
	if len(parts) < 2 {
		return false
	}
	for _, p := range parts {
		if len(p) == 0 {
			return false
		}
		for i := 0; i < len(p); i++ {
			if p[i] < '0' || p[i] > '9' {
				return false
			}
		}
	}
	return true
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
// to <systemRoot>\System32 when systemRoot is a clean, non-empty, absolute,
// non-UNC path (or C:\Windows\System32 otherwise).
func ResolveSystemDir(getSysDir func() (string, error), systemRoot string) string {
	if getSysDir != nil {
		if dir, err := getSysDir(); err == nil && isValidSystemRoot(dir) {
			return strings.TrimRight(strings.TrimSpace(dir), `\/`)
		}
	}
	trimmed := strings.TrimSpace(systemRoot)
	if !isValidSystemRoot(trimmed) {
		trimmed = `C:\Windows`
	}
	return JoinWindowsPath(trimmed, "System32")
}

func isValidSystemRoot(root string) bool {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" || IsUNCPath(trimmed) || HasControlChars(trimmed) {
		return false
	}
	if !isAbsWindowsOrNative(trimmed) {
		return false
	}
	norm := strings.ReplaceAll(trimmed, "/", `\`)
	for _, seg := range strings.Split(norm, `\`) {
		if seg == ".." {
			return false
		}
	}
	return true
}

func isAbsWindowsOrNative(p string) bool {
	if filepath.IsAbs(p) {
		return true
	}
	if len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		c := p[0]
		return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
	}
	return false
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

// CheckNoSymlinkAncestors walks path itself (on iteration 0) and all existing
// ancestor directories up to the filesystem root, rejecting symlinks and
// redirecting Windows reparse points. Callers do not need a redundant leaf
// IsReparsePoint(path) check immediately after this returns nil.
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
