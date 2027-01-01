//go:build windows

package spotify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
	"golang.org/x/sys/windows"
)

const (
	createNoWindow            = 0x08000000
	detachedProcess           = 0x00000008
	fsctlGetReparsePoint      = 0x000900A8
	maxReparseDataBufferBytes = 16384
	shareAll                  = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	appPathsKey               = `Software\Microsoft\Windows\CurrentVersion\App Paths\Spotify.exe`
)

var (
	isAdminFn          = winutil.IsElevated
	launchDeElevatedFn = winutil.LaunchDeElevated
	isAppExecLinkFn    = isAppExecLink
	readStoreAUMIDFn   = readAppExecLinkAUMID
	windowsDirFn       = windows.GetWindowsDirectory
)

// IsRunning reports whether a Spotify.exe process is currently running in the
// current Windows session.
func IsRunning() bool {
	_, ok := findProcessID(spotifyExeName)
	return ok
}

func systemDir() string {
	return winutil.ResolveSystemDir(winutil.SystemDirectory, os.Getenv("SystemRoot"))
}

func currentSessionID() (int, bool) {
	var sid uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sid); err != nil {
		return -1, false
	}
	return int(sid), true
}

func sameSession(pid uint32, mySession int, hasMySession bool) bool {
	if !hasMySession {
		return true
	}
	var procSession uint32
	if err := windows.ProcessIdToSessionId(pid, &procSession); err != nil {
		return false
	}
	return int(procSession) == mySession
}

// findProcessID returns the ID of the first running process in the current
// session whose image name equals name (case-insensitive).
func findProcessID(name string) (uint32, bool) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, false
	}
	defer func() { _ = windows.CloseHandle(snap) }()

	mySession, hasSession := currentSessionID()
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))

	if err := windows.Process32First(snap, &entry); err != nil {
		return 0, false
	}
	for {
		if strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), name) && sameSession(entry.ProcessID, mySession, hasSession) {
			return entry.ProcessID, true
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			return 0, false
		}
	}
}

// processImagePath returns the full image path of process pid using a growing buffer.
func processImagePath(pid uint32) (string, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false
	}
	defer func() { _ = windows.CloseHandle(h) }()

	img, err := winutil.QueryProcessImagePath(h)
	if err != nil {
		return "", false
	}
	return img, true
}

func runningExecutablePath() (string, bool) {
	pid, ok := findProcessID(spotifyExeName)
	if !ok {
		return "", false
	}
	return processImagePath(pid)
}

func readRegistryString(root windows.Handle, subkey, name string) (string, bool) {
	subPtr, err := windows.UTF16PtrFromString(subkey)
	if err != nil {
		return "", false
	}
	var key windows.Handle
	if err := windows.RegOpenKeyEx(root, subPtr, 0, windows.KEY_READ, &key); err != nil {
		return "", false
	}
	defer func() { _ = windows.RegCloseKey(key) }()

	var namePtr *uint16
	if name != "" {
		if namePtr, err = windows.UTF16PtrFromString(name); err != nil {
			return "", false
		}
	}
	var valType, size uint32
	if err := windows.RegQueryValueEx(key, namePtr, nil, &valType, nil, &size); err != nil || size == 0 || size > maxRegStringBytes {
		return "", false
	}
	if valType != windows.REG_SZ && valType != windows.REG_EXPAND_SZ {
		return "", false
	}
	firstType := valType
	buf := make([]uint16, size/2+1)
	size = uint32(len(buf)) * 2
	if err := windows.RegQueryValueEx(key, namePtr, nil, &valType, (*byte)(unsafe.Pointer(&buf[0])), &size); err != nil {
		return "", false
	}
	if valType != firstType || (valType != windows.REG_SZ && valType != windows.REG_EXPAND_SZ) || size > maxRegStringBytes {
		return "", false
	}
	count := min(int(size/2), len(buf))
	val := windows.UTF16ToString(buf[:count])
	if valType == windows.REG_EXPAND_SZ {
		return expandPercentVarsLimited(val, os.Getenv, maxExpandedPathBytes)
	}
	return val, true
}

func registryExecutablePathFrom(root windows.Handle) (string, bool) {
	path, ok := readRegistryString(root, appPathsKey, "")
	if !ok || strings.TrimSpace(path) == "" {
		return "", false
	}
	return path, true
}

// isAppExecLink reports whether path is an MSIX App Execution Alias
// (IO_REPARSE_TAG_APPEXECLINK, 0x8000001B) and not a directory.
func isAppExecLink(path string) bool {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	var data windows.Win32finddata
	h, err := windows.FindFirstFile(ptr, &data)
	if err != nil {
		return false
	}
	_ = windows.FindClose(h)
	return data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 &&
		data.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 &&
		data.Reserved0 == ioReparseTagAppExecLink
}

func readAppExecLinkAUMID(path string) (string, bool) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", false
	}
	h, err := windows.CreateFile(ptr, 0, shareAll, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", false
	}
	defer func() { _ = windows.CloseHandle(h) }()

	buf := make([]byte, maxReparseDataBufferBytes)
	var returned uint32
	if err := windows.DeviceIoControl(h, fsctlGetReparsePoint, nil, 0, &buf[0], uint32(len(buf)), &returned, nil); err != nil {
		return "", false
	}
	_, aumid, _, ok := parseAppExecLinkBuffer(buf[:returned])
	if !ok || !isSafeAUMID(aumid) {
		return "", false
	}
	return aumid, true
}

// FindExecutable locates Spotify.exe with priority:
// (1) HKLM App Paths, (2) HKCU App Paths,
// (3) %APPDATA%\Spotify\Spotify.exe / %LOCALAPPDATA%\Microsoft\WindowsApps\Spotify.exe,
// (4) running Spotify.exe process image in the current session.
func FindExecutable() (string, bool) {
	sources := []pathSource{
		func() (string, bool) { return registryExecutablePathFrom(windows.HKEY_LOCAL_MACHINE) },
		func() (string, bool) { return registryExecutablePathFrom(windows.HKEY_CURRENT_USER) },
		func() (string, bool) {
			return findExecutableIn(os.Getenv("APPDATA"), os.Getenv("LOCALAPPDATA"), os.Lstat)
		},
		runningExecutablePath,
	}
	return findExecutableFrom(sources, os.Lstat)
}

// Restart stops Spotify (gracefully with forced fallback, restricted to the
// current Windows session) and starts it detached. When running elevated,
// Restart launches Spotify de-elevated via Explorer's non-elevated token.
func Restart(ctx context.Context) error {
	return restartWith(ctx, defaultStopFunc, FindExecutable, defaultLaunchFunc)
}

func defaultStopFunc(ctx context.Context) error {
	tkPath := taskkillPathFromDir(systemDir())
	sid, ok := currentSessionID()
	if !ok {
		return errors.New("resolve current Windows session ID")
	}
	return stopWith(ctx, tkPath, sid, defaultRunCmd, IsRunning, defaultGraceTimeout, defaultPollInterval)
}

func defaultRunCmd(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	return cmd.Run()
}

func defaultLaunchFunc(exePath string) error {
	if isAppExecLinkFn != nil && isAppExecLinkFn(exePath) {
		return launchStoreAlias(exePath)
	}
	if isAdminFn() {
		return launchDeElevatedFn(exePath, nil, filepath.Dir(exePath))
	}
	return startDetached(exePath, nil, filepath.Dir(exePath))
}

func launchStoreAlias(aliasPath string) error {
	winDir, err := windowsDirFn()
	if err != nil || strings.TrimSpace(winDir) == "" {
		return fmt.Errorf("resolve Windows directory for Store launch: %w", err)
	}
	explorerExe := filepath.Join(strings.TrimSpace(winDir), "explorer.exe")
	target := aliasPath
	if readStoreAUMIDFn != nil {
		if aumid, ok := readStoreAUMIDFn(aliasPath); ok && isSafeAUMID(aumid) {
			target = `shell:AppsFolder\` + aumid
		}
	}
	if isAdminFn() {
		return launchDeElevatedFn(explorerExe, []string{target}, winDir)
	}
	return startDetached(explorerExe, []string{target}, winDir)
}

func startDetached(exePath string, args []string, cwd string) error {
	cmd := exec.Command(exePath, args...)
	cmd.Dir = cwd
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
