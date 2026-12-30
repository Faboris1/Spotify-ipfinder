//go:build windows

package spotify

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

const (
	th32csSnapProcess = 0x00000002
	maxPath           = 260

	processQueryLimitedInformation = 0x1000
	createNoWindow                 = 0x08000000
	detachedProcess                = 0x00000008
	regSZ                          = 1
	regExpandSZ                    = 2
	appPathsKey                    = `Software\Microsoft\Windows\CurrentVersion\App Paths\Spotify.exe`
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateToolhelp32Snapshot = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW          = kernel32.NewProc("Process32FirstW")
	procProcess32NextW           = kernel32.NewProc("Process32NextW")
	procCloseHandle              = kernel32.NewProc("CloseHandle")
	procOpenProcess              = kernel32.NewProc("OpenProcess")
	procQueryFullProcessImage    = kernel32.NewProc("QueryFullProcessImageNameW")
)

type processEntry32W struct {
	Size            uint32
	CntUsage        uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	CntThreads      uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [maxPath]uint16
}

// IsRunning reports whether a Spotify.exe process is currently running.
func IsRunning() bool {
	_, ok := findProcessID(spotifyExeName)
	return ok
}

// findProcessID returns the ID of the first running process whose image name
// equals name (case-insensitive).
func findProcessID(name string) (uint32, bool) {
	snap, _, _ := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snap == 0 || snap == uintptr(syscall.InvalidHandle) {
		return 0, false
	}
	defer procCloseHandle.Call(snap)

	var entry processEntry32W
	entry.Size = uint32(unsafe.Sizeof(entry))

	ret, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	for ret != 0 {
		if strings.EqualFold(syscall.UTF16ToString(entry.ExeFile[:]), name) {
			return entry.ProcessID, true
		}
		ret, _, _ = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	}
	return 0, false
}

// processImagePath returns the full image path of process pid.
func processImagePath(pid uint32) (string, bool) {
	h, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		return "", false
	}
	defer procCloseHandle.Call(h)

	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	ret, _, _ := procQueryFullProcessImage.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ret == 0 || size == 0 {
		return "", false
	}
	return syscall.UTF16ToString(buf[:size]), true
}

func runningExecutablePath() (string, bool) {
	pid, ok := findProcessID(spotifyExeName)
	if !ok {
		return "", false
	}
	return processImagePath(pid)
}

// readRegistryString reads value name (empty = default value) of a REG_SZ or
// REG_EXPAND_SZ value under root\subkey.
func readRegistryString(root syscall.Handle, subkey, name string) (string, bool) {
	subPtr, err := syscall.UTF16PtrFromString(subkey)
	if err != nil {
		return "", false
	}
	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(root, subPtr, 0, syscall.KEY_READ, &key); err != nil {
		return "", false
	}
	defer syscall.RegCloseKey(key)

	var namePtr *uint16
	if name != "" {
		if namePtr, err = syscall.UTF16PtrFromString(name); err != nil {
			return "", false
		}
	}
	var valType, size uint32
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &valType, nil, &size); err != nil || size == 0 {
		return "", false
	}
	if valType != regSZ && valType != regExpandSZ {
		return "", false
	}
	buf := make([]uint16, size/2+1)
	size = uint32(len(buf)) * 2
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &valType, (*byte)(unsafe.Pointer(&buf[0])), &size); err != nil {
		return "", false
	}
	return syscall.UTF16ToString(buf), true
}

func registryExecutablePath() (string, bool) {
	for _, root := range []syscall.Handle{syscall.HKEY_CURRENT_USER, syscall.HKEY_LOCAL_MACHINE} {
		if path, ok := readRegistryString(root, appPathsKey, ""); ok && strings.TrimSpace(path) != "" {
			return path, true
		}
	}
	return "", false
}

// FindExecutable locates Spotify.exe: the running process image first, then the
// App Paths registry entry (HKCU, HKLM), then the standard user install
// directory and the Windows Store alias directory.
func FindExecutable() (string, bool) {
	sources := []pathSource{runningExecutablePath, registryExecutablePath}
	return findExecutableFrom(sources, os.Getenv("APPDATA"), os.Getenv("LOCALAPPDATA"), os.Stat)
}

// Restart stops Spotify (gracefully with forced fallback) and starts it detached.
func Restart(ctx context.Context) error {
	return restartWith(ctx, defaultStopFunc, FindExecutable, defaultLaunchFunc)
}

func defaultStopFunc(ctx context.Context) error {
	tkPath := taskkillPath(os.Getenv("SystemRoot"))
	return stopWith(ctx, tkPath, defaultRunCmd, IsRunning, defaultGraceTimeout, defaultPollInterval)
}

func defaultRunCmd(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	return cmd.Run()
}

func defaultLaunchFunc(exePath string) error {
	cmd := exec.Command(exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
