//go:build windows

package winutil

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                = windows.NewLazySystemDLL("kernel32.dll")
	procGetOEMCP            = kernel32.NewProc("GetOEMCP")
	procMultiByteToWideChar = kernel32.NewProc("MultiByteToWideChar")
	advapi32                = windows.NewLazySystemDLL("advapi32.dll")
)

type cachedString struct {
	mu   sync.Mutex
	done atomic.Bool
	val  string
}

func (c *cachedString) get(fn func() (string, error)) (string, error) {
	if c.done.Load() {
		return c.val, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done.Load() {
		return c.val, nil
	}
	val, err := fn()
	if err != nil {
		return "", err
	}
	c.val = val
	c.done.Store(true)
	return val, nil
}

var (
	cachedSysDir       cachedString
	cachedProgramFiles cachedString
	cachedProgramData  cachedString
	cachedOEMCP        atomic.Uint32
)

// EnableSafeDLLSearch restricts default DLL loading to System32.
func EnableSafeDLLSearch() error {
	if err := windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32); err != nil {
		return fmt.Errorf("SetDefaultDllDirectories: %w", err)
	}
	return nil
}

// SystemDirectory returns the Windows System32 directory via GetSystemDirectoryW,
// caching successful resolutions while retrying transient failures.
func SystemDirectory() (string, error) {
	return cachedSysDir.get(fetchSystemDirectory)
}

func fetchSystemDirectory() (string, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return "", fmt.Errorf("GetSystemDirectory: %w", err)
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("GetSystemDirectory returned empty path")
	}
	return filepath.Clean(dir), nil
}

// EffectiveSystemDir returns the resolved Windows System32 directory, falling
// back to SystemRoot or C:\Windows\System32 when needed.
func EffectiveSystemDir() string {
	return ResolveSystemDir(SystemDirectory, os.Getenv("SystemRoot"))
}

// KnownFolderProgramFiles resolves FOLDERID_ProgramFiles via SHGetKnownFolderPath,
// caching successful resolutions while retrying transient failures.
func KnownFolderProgramFiles() (string, error) {
	return cachedProgramFiles.get(func() (string, error) {
		return resolveKnownFolder(func() (string, error) {
			return windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, windows.KF_FLAG_DEFAULT)
		}, "ProgramFiles")
	})
}

// KnownFolderProgramData resolves FOLDERID_ProgramData via SHGetKnownFolderPath,
// caching successful resolutions while retrying transient failures.
func KnownFolderProgramData() (string, error) {
	return cachedProgramData.get(func() (string, error) {
		return resolveKnownFolder(func() (string, error) {
			return windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT)
		}, "ProgramData")
	})
}

func resolveKnownFolder(fn func() (string, error), name string) (string, error) {
	raw, err := fn()
	if err != nil {
		return "", fmt.Errorf("resolve known folder %s: %w", name, err)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || IsUNCPath(trimmed) || !filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("invalid known folder %s path %q", name, raw)
	}
	return filepath.Clean(trimmed), nil
}

// CurrentUserSID returns the current process token user's Windows SID string.
func CurrentUserSID() (string, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("GetTokenUser: %w", err)
	}
	if tu == nil || tu.User.Sid == nil {
		return "", errors.New("token user SID is nil")
	}
	return tu.User.Sid.String(), nil
}

func getOEMCP() uint32 {
	if cp := cachedOEMCP.Load(); cp != 0 {
		return cp
	}
	cp, _, _ := procGetOEMCP.Call()
	if cp != 0 {
		cachedOEMCP.Store(uint32(cp))
	}
	return uint32(cp)
}

// DecodeOEM converts bytes in the active Windows OEM code page to UTF-8.
func DecodeOEM(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	cp := getOEMCP()
	if cp == 0 {
		return string(raw)
	}
	return decodeWithCodePage(cp, raw)
}

func decodeWithCodePage(cp uint32, raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if len(raw) > math.MaxInt32 {
		return string(raw)
	}
	n, _, _ := procMultiByteToWideChar.Call(
		uintptr(cp), 0,
		uintptr(unsafe.Pointer(&raw[0])), uintptr(len(raw)),
		0, 0,
	)
	runtime.KeepAlive(raw)
	if n == 0 || n > math.MaxInt32 {
		return string(raw)
	}
	buf := make([]uint16, n)
	written, _, _ := procMultiByteToWideChar.Call(
		uintptr(cp), 0,
		uintptr(unsafe.Pointer(&raw[0])), uintptr(len(raw)),
		uintptr(unsafe.Pointer(&buf[0])), n,
	)
	runtime.KeepAlive(raw)
	runtime.KeepAlive(buf)
	if written == 0 {
		return string(raw)
	}
	return windows.UTF16ToString(buf[:written])
}

// IsElevated reports whether the current process token is UAC-elevated.
func IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// HideConsoleCmd configures cmd so it runs without flashing a console window.
func HideConsoleCmd(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}

func validateDetachedExe(exePath string, args []string) (string, error) {
	trimmed := strings.TrimSpace(exePath)
	if trimmed == "" {
		return "", errors.New("launch detached: executable path must not be empty")
	}
	if HasControlChars(trimmed) {
		return "", errors.New("launch detached: executable path contains control characters")
	}
	if IsUNCPath(trimmed) || !filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("launch detached: executable path %q must be absolute and non-UNC", trimmed)
	}
	for i, arg := range args {
		if strings.IndexByte(arg, 0) >= 0 {
			return "", fmt.Errorf("launch detached: argument %d contains NUL byte", i)
		}
	}
	return filepath.Clean(trimmed), nil
}

// LaunchDetached starts exePath with args in a detached hidden process group
// and releases its process handle immediately.
func LaunchDetached(exePath string, args []string) error {
	clean, err := validateDetachedExe(exePath, args)
	if err != nil {
		return err
	}
	cmd := exec.Command(clean, args...)
	cmd.Dir = filepath.Dir(clean)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch detached %q: %w", clean, err)
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}
