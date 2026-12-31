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

	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
	"golang.org/x/sys/windows"
)

const (
	th32csSnapProcess = 0x00000002
	maxPath           = 260

	processQueryLimitedInformation = 0x1000
	tokenDuplicateAndQuery         = windows.TOKEN_DUPLICATE | windows.TOKEN_QUERY
	maximumAllowed                 = 0x02000000
	securityImpersonation          = 2
	tokenPrimary                   = 1
	logonWithProfile               = 0x00000001
	createNoWindow                 = 0x08000000
	detachedProcess                = 0x00000008
	regSZ                          = 1
	regExpandSZ                    = 2
	appPathsKey                    = `Software\Microsoft\Windows\CurrentVersion\App Paths\Spotify.exe`
)

var (
	kernel32                     = windows.NewLazySystemDLL("kernel32.dll")
	procCreateToolhelp32Snapshot = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW          = kernel32.NewProc("Process32FirstW")
	procProcess32NextW           = kernel32.NewProc("Process32NextW")
	procCloseHandle              = kernel32.NewProc("CloseHandle")
	procOpenProcess              = kernel32.NewProc("OpenProcess")
	procQueryFullProcessImage    = kernel32.NewProc("QueryFullProcessImageNameW")

	user32                       = windows.NewLazySystemDLL("user32.dll")
	procGetShellWindow           = user32.NewProc("GetShellWindow")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")

	advapi32                    = windows.NewLazySystemDLL("advapi32.dll")
	procOpenProcessToken        = advapi32.NewProc("OpenProcessToken")
	procDuplicateTokenEx        = advapi32.NewProc("DuplicateTokenEx")
	procCreateProcessWithTokenW = advapi32.NewProc("CreateProcessWithTokenW")

	isAdminFn = elevate.IsAdmin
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

// IsRunning reports whether a Spotify.exe process is currently running in the
// current Windows session.
func IsRunning() bool {
	_, ok := findProcessID(spotifyExeName)
	return ok
}

func systemDir() string {
	return resolveSystemDir(winutil.SystemDirectory, os.Getenv("SystemRoot"))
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
	snap, _, _ := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snap == 0 || snap == uintptr(syscall.InvalidHandle) {
		return 0, false
	}
	defer func() { _, _, _ = procCloseHandle.Call(snap) }()

	mySession, hasSession := currentSessionID()
	var entry processEntry32W
	entry.Size = uint32(unsafe.Sizeof(entry))

	ret, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	for ret != 0 {
		if strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), name) && sameSession(entry.ProcessID, mySession, hasSession) {
			return entry.ProcessID, true
		}
		ret, _, _ = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	}
	return 0, false
}

// processImagePath returns the full image path of process pid.
func processImagePath(pid uint32) (string, bool) {
	h, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 || h == uintptr(syscall.InvalidHandle) {
		return "", false
	}
	defer func() { _, _, _ = procCloseHandle.Call(h) }()

	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	ret, _, _ := procQueryFullProcessImage.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ret == 0 || size == 0 {
		return "", false
	}
	return windows.UTF16ToString(buf[:size]), true
}

func runningExecutablePath() (string, bool) {
	pid, ok := findProcessID(spotifyExeName)
	if !ok {
		return "", false
	}
	return processImagePath(pid)
}

func readRegistryString(root syscall.Handle, subkey, name string) (string, bool) {
	subPtr, err := windows.UTF16PtrFromString(subkey)
	if err != nil {
		return "", false
	}
	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(root, subPtr, 0, syscall.KEY_READ, &key); err != nil {
		return "", false
	}
	defer func() { _ = syscall.RegCloseKey(key) }()

	var namePtr *uint16
	if name != "" {
		if namePtr, err = windows.UTF16PtrFromString(name); err != nil {
			return "", false
		}
	}
	var valType, size uint32
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &valType, nil, &size); err != nil || size == 0 || size > maxRegStringBytes {
		return "", false
	}
	if valType != regSZ && valType != regExpandSZ {
		return "", false
	}
	firstType := valType
	buf := make([]uint16, size/2+1)
	size = uint32(len(buf)) * 2
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &valType, (*byte)(unsafe.Pointer(&buf[0])), &size); err != nil {
		return "", false
	}
	if valType != firstType || (valType != regSZ && valType != regExpandSZ) || size > maxRegStringBytes {
		return "", false
	}
	count := min(int(size/2), len(buf))
	val := windows.UTF16ToString(buf[:count])
	if valType == regExpandSZ {
		return expandPercentVarsLimited(val, os.Getenv, maxExpandedPathBytes)
	}
	return val, true
}

func registryExecutablePathFrom(root syscall.Handle) (string, bool) {
	path, ok := readRegistryString(root, appPathsKey, "")
	if !ok || strings.TrimSpace(path) == "" {
		return "", false
	}
	return path, true
}

// FindExecutable locates Spotify.exe with priority:
// (1) HKLM App Paths, (2) HKCU App Paths,
// (3) %APPDATA%\Spotify\Spotify.exe / %LOCALAPPDATA%\Microsoft\WindowsApps\Spotify.exe,
// (4) running Spotify.exe process image in the current session.
func FindExecutable() (string, bool) {
	sources := []pathSource{
		func() (string, bool) { return registryExecutablePathFrom(syscall.HKEY_LOCAL_MACHINE) },
		func() (string, bool) { return registryExecutablePathFrom(syscall.HKEY_CURRENT_USER) },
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
	if isAdminFn() {
		return launchDeElevated(exePath)
	}
	cmd := exec.Command(exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

type deElevateOps struct {
	getShellWindow  func() uintptr
	getWindowPID    func(hwnd uintptr) uint32
	verifyShellProc func(pid uint32) error
	openProcess     func(pid uint32) (uintptr, error)
	openToken       func(proc uintptr) (uintptr, error)
	isTokenElevated func(token uintptr) (bool, error)
	dupToken        func(token uintptr) (uintptr, error)
	createProcess   func(token uintptr, exePath string) error
	closeHandle     func(h uintptr)
}

var defaultDeElevateOps = deElevateOps{
	getShellWindow: func() uintptr {
		h, _, _ := procGetShellWindow.Call()
		return h
	},
	getWindowPID: func(hwnd uintptr) uint32 {
		var pid uint32
		_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		return pid
	},
	verifyShellProc: verifyExplorerProcess,
	openProcess:     openProcessLimited,
	openToken:       openProcessTokenDuplicate,
	isTokenElevated: tokenIsElevated,
	dupToken:        duplicatePrimaryToken,
	createProcess: func(token uintptr, exePath string) error {
		return createProcessWithToken(token, exePath)
	},
	closeHandle: func(h uintptr) {
		if h != 0 && h != uintptr(syscall.InvalidHandle) {
			_, _, _ = procCloseHandle.Call(h)
		}
	},
}

func verifyExplorerProcess(pid uint32) error {
	img, ok := processImagePath(pid)
	if !ok || !strings.EqualFold(filepath.Base(img), "explorer.exe") {
		return fmt.Errorf("shell window process %d is not explorer.exe", pid)
	}
	return nil
}

func tokenIsElevated(token uintptr) (bool, error) {
	var elevation uint32
	var retLen uint32
	err := windows.GetTokenInformation(
		windows.Token(token),
		windows.TokenElevation,
		(*byte)(unsafe.Pointer(&elevation)),
		uint32(unsafe.Sizeof(elevation)),
		&retLen,
	)
	if err != nil {
		return false, fmt.Errorf("GetTokenInformation(TokenElevation): %w", err)
	}
	if retLen < uint32(unsafe.Sizeof(elevation)) {
		return false, errors.New("short TokenElevation result")
	}
	return elevation != 0, nil
}

func launchDeElevated(exePath string) error {
	return launchDeElevatedWith(defaultDeElevateOps, exePath)
}

func launchDeElevatedWith(ops deElevateOps, exePath string) error {
	hwnd := ops.getShellWindow()
	if hwnd == 0 {
		return errors.New("de-elevate Spotify launch: shell window not found")
	}
	pid := ops.getWindowPID(hwnd)
	if pid == 0 {
		return errors.New("de-elevate Spotify launch: explorer process ID not found")
	}
	if ops.verifyShellProc != nil {
		if err := ops.verifyShellProc(pid); err != nil {
			return fmt.Errorf("de-elevate Spotify launch: %w", err)
		}
	}
	hProc, err := ops.openProcess(pid)
	if err != nil {
		return fmt.Errorf("de-elevate Spotify launch: open explorer process: %w", err)
	}
	defer ops.closeHandle(hProc)

	procToken, err := ops.openToken(hProc)
	if err != nil {
		return fmt.Errorf("de-elevate Spotify launch: open explorer token: %w", err)
	}
	defer ops.closeHandle(procToken)

	if err := ensureNonElevatedToken(ops.isTokenElevated, procToken); err != nil {
		return err
	}
	primaryToken, err := ops.dupToken(procToken)
	if err != nil {
		return fmt.Errorf("de-elevate Spotify launch: duplicate explorer token: %w", err)
	}
	defer ops.closeHandle(primaryToken)

	if err := ops.createProcess(primaryToken, exePath); err != nil {
		return fmt.Errorf("de-elevate Spotify launch: create process: %w", err)
	}
	return nil
}

func ensureNonElevatedToken(check func(uintptr) (bool, error), token uintptr) error {
	if check == nil {
		return errors.New("de-elevate Spotify launch: token elevation verifier not configured")
	}
	elevated, err := check(token)
	if err != nil {
		return fmt.Errorf("de-elevate Spotify launch: verify explorer token: %w", err)
	}
	if elevated {
		return errors.New("de-elevate Spotify launch: explorer token is elevated")
	}
	return nil
}

func openProcessLimited(pid uint32) (uintptr, error) {
	h, _, callErr := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 || h == uintptr(syscall.InvalidHandle) {
		return 0, nonZeroErr(callErr, "OpenProcess failed")
	}
	return h, nil
}

func openProcessTokenDuplicate(proc uintptr) (uintptr, error) {
	var token uintptr
	r1, _, callErr := procOpenProcessToken.Call(proc, tokenDuplicateAndQuery, uintptr(unsafe.Pointer(&token)))
	if r1 == 0 || token == 0 {
		return 0, nonZeroErr(callErr, "OpenProcessToken failed")
	}
	return token, nil
}

func duplicatePrimaryToken(token uintptr) (uintptr, error) {
	var primary uintptr
	r1, _, callErr := procDuplicateTokenEx.Call(
		token,
		maximumAllowed,
		0,
		securityImpersonation,
		tokenPrimary,
		uintptr(unsafe.Pointer(&primary)),
	)
	if r1 == 0 || primary == 0 {
		return 0, nonZeroErr(callErr, "DuplicateTokenEx failed")
	}
	return primary, nil
}

func createProcessWithToken(token uintptr, exePath string) error {
	exePtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return fmt.Errorf("encode exe path: %w", err)
	}
	cmdPtr, err := windows.UTF16PtrFromString(elevate.FormatArgs([]string{exePath}))
	if err != nil {
		return fmt.Errorf("encode command line: %w", err)
	}
	cwdPtr, err := windows.UTF16PtrFromString(filepath.Dir(exePath))
	if err != nil {
		return fmt.Errorf("encode working dir: %w", err)
	}
	var si syscall.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi syscall.ProcessInformation
	r1, _, callErr := procCreateProcessWithTokenW.Call(
		token,
		logonWithProfile,
		uintptr(unsafe.Pointer(exePtr)),
		uintptr(unsafe.Pointer(cmdPtr)),
		detachedProcess,
		0,
		uintptr(unsafe.Pointer(cwdPtr)),
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	if r1 == 0 {
		return nonZeroErr(callErr, "CreateProcessWithTokenW failed")
	}
	if pi.Process != 0 && pi.Process != syscall.InvalidHandle {
		_ = syscall.CloseHandle(pi.Process)
	}
	if pi.Thread != 0 && pi.Thread != syscall.InvalidHandle {
		_ = syscall.CloseHandle(pi.Thread)
	}
	return nil
}

func nonZeroErr(err error, fallback string) error {
	var errno syscall.Errno
	if err != nil && (!errors.As(err, &errno) || errno != 0) {
		return err
	}
	return errors.New(fallback)
}
