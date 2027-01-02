//go:build windows

package spotify

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
	"golang.org/x/sys/windows"
)

const (
	detachedProcess           = 0x00000008
	fsctlGetReparsePoint      = 0x000900A8
	maxReparseDataBufferBytes = 16384
	shareAll                  = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	appPathsKey               = `Software\Microsoft\Windows\CurrentVersion\App Paths\Spotify.exe`
)

var (
	spotifyExeUTF16    = utf16.Encode([]rune(spotifyExeName))
	isAdminFn          = winutil.IsElevated
	launchDeElevatedFn = winutil.LaunchDeElevated
	isAppExecLinkFn    = isAppExecLink
	readStoreAUMIDFn   = readAppExecLinkAUMID
	windowsDirFn       = windows.GetWindowsDirectory
)

// IsRunning reports whether a Spotify.exe process is currently running in the
// current Windows session.
func IsRunning() bool {
	found := false
	forEachProcessIDUTF16(spotifyExeUTF16, func(uint32) bool {
		found = true
		return false
	})
	return found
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

func matchUTF16FoldASCII(entry, target []uint16) bool {
	n := 0
	for n < len(entry) && entry[n] != 0 {
		n++
	}
	if n != len(target) {
		return false
	}
	for i := 0; i < n; i++ {
		a, b := entry[i], target[i]
		if a == b {
			continue
		}
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if a != b {
			return false
		}
	}
	return true
}

func forEachProcessIDUTF16(targetUTF16 []uint16, visit func(pid uint32) bool) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer func() { _ = windows.CloseHandle(snap) }()

	mySession, hasSession := currentSessionID()
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return
	}
	for {
		if matchUTF16FoldASCII(entry.ExeFile[:], targetUTF16) && sameSession(entry.ProcessID, mySession, hasSession) {
			if !visit(entry.ProcessID) {
				return
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			return
		}
	}
}

// findProcessID returns the ID of the first running process in the current
// session whose image name equals name (case-insensitive).
func findProcessID(name string) (uint32, bool) {
	var found uint32
	var ok bool
	forEachProcessIDUTF16(utf16.Encode([]rune(name)), func(pid uint32) bool {
		found, ok = pid, true
		return false
	})
	return found, ok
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
	var img string
	var ok bool
	forEachProcessIDUTF16(spotifyExeUTF16, func(pid uint32) bool {
		if path, found := processImagePath(pid); found {
			img, ok = path, true
			return false
		}
		return true
	})
	return img, ok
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

func openReparseHandle(path string) (windows.Handle, bool) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	h, err := windows.CreateFile(ptr, 0, shareAll, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, false
	}
	return h, true
}

// isAppExecLink reports whether path is an MSIX App Execution Alias
// (IO_REPARSE_TAG_APPEXECLINK, 0x8000001B) and not a directory.
func isAppExecLink(path string) bool {
	h, ok := openReparseHandle(path)
	if !ok {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return false
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return false
	}
	var buf [maxReparseDataBufferBytes]byte
	var returned uint32
	if err := windows.DeviceIoControl(h, fsctlGetReparsePoint, nil, 0, &buf[0], uint32(len(buf)), &returned, nil); err != nil || returned < 4 {
		return false
	}
	return binary.LittleEndian.Uint32(buf[0:4]) == ioReparseTagAppExecLink
}

func readAppExecLinkAUMID(path string) (string, bool) {
	h, ok := openReparseHandle(path)
	if !ok {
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
	appData := os.Getenv("APPDATA")
	localAppData := os.Getenv("LOCALAPPDATA")
	sources := []pathSource{
		func() (string, bool) { return registryExecutablePathFrom(windows.HKEY_LOCAL_MACHINE) },
		func() (string, bool) { return registryExecutablePathFrom(windows.HKEY_CURRENT_USER) },
		func() (string, bool) {
			if appData == "" {
				return "", false
			}
			return filepath.Join(appData, "Spotify", spotifyExeName), true
		},
		func() (string, bool) {
			if localAppData == "" {
				return "", false
			}
			return filepath.Join(localAppData, "Microsoft", "WindowsApps", spotifyExeName), true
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
	tkPath := taskkillPathFromDir(winutil.EffectiveSystemDir())
	sid, ok := currentSessionID()
	if !ok {
		return errors.New("resolve current Windows session ID")
	}
	return stopWith(ctx, tkPath, sid, defaultRunCmd, IsRunning, defaultGraceTimeout, defaultPollInterval)
}

func defaultRunCmd(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	winutil.HideConsoleCmd(cmd)
	return cmd.Run()
}

func isWindowsAppsPath(exePath string) bool {
	return strings.Contains(strings.ToLower(strings.ReplaceAll(exePath, "/", `\`)), `\program files\windowsapps\`)
}

func defaultLaunchFunc(exePath string) error {
	if isAppExecLinkFn != nil && isAppExecLinkFn(exePath) {
		return launchStoreAlias(exePath)
	}
	if isWindowsAppsPath(exePath) {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			alias := filepath.Join(local, "Microsoft", "WindowsApps", spotifyExeName)
			if isAppExecLinkFn != nil && isAppExecLinkFn(alias) {
				return launchStoreAlias(alias)
			}
		}
		return fmt.Errorf("cannot directly launch packaged Store executable %s", exePath)
	}
	if isAdminFn() {
		return launchDeElevatedFn(exePath, nil, filepath.Dir(exePath))
	}
	return startDetached(exePath, nil, filepath.Dir(exePath))
}

func launchStoreAlias(aliasPath string) error {
	winDir, err := windowsDirFn()
	if err != nil {
		return fmt.Errorf("resolve Windows directory for Store launch: %w", err)
	}
	winDir = strings.TrimSpace(winDir)
	if winDir == "" {
		return errors.New("resolve Windows directory for Store launch: empty path")
	}
	explorerExe := filepath.Join(winDir, "explorer.exe")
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
