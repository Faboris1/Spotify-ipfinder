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
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateToolhelp32Snapshot = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW          = kernel32.NewProc("Process32FirstW")
	procProcess32NextW           = kernel32.NewProc("Process32NextW")
	procCloseHandle              = kernel32.NewProc("CloseHandle")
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
	snap, _, _ := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snap == 0 || snap == uintptr(syscall.InvalidHandle) {
		return false
	}
	defer procCloseHandle.Call(snap)

	var entry processEntry32W
	entry.Size = uint32(unsafe.Sizeof(entry))

	ret, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	for ret != 0 {
		name := syscall.UTF16ToString(entry.ExeFile[:])
		if strings.EqualFold(name, spotifyExeName) {
			return true
		}
		ret, _, _ = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	}
	return false
}

// FindExecutable locates Spotify.exe in the standard user install directory
// or the Windows Store alias directory.
func FindExecutable() (string, bool) {
	return findExecutableIn(os.Getenv("APPDATA"), os.Getenv("LOCALAPPDATA"), os.Stat)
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
	return exec.CommandContext(ctx, name, args...).Run()
}

func defaultLaunchFunc(exePath string) error {
	return exec.Command(exePath).Start()
}
