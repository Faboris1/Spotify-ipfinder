//go:build windows

package winutil

import (
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	securityMandatoryHighRID = 0x00003000
	deElevateOpenTokenAccess = windows.TOKEN_DUPLICATE | windows.TOKEN_QUERY
	deElevateDupTokenAccess  = windows.TOKEN_QUERY |
		windows.TOKEN_DUPLICATE |
		windows.TOKEN_ASSIGN_PRIMARY |
		windows.TOKEN_ADJUST_DEFAULT |
		windows.TOKEN_ADJUST_SESSIONID
	initialImageBufChars = 1024
	maxImageBufChars     = 32768
	maxTokenInfoBytes    = 64 << 10
)

var (
	user32                       = windows.NewLazySystemDLL("user32.dll")
	procGetShellWindow           = user32.NewProc("GetShellWindow")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procCreateProcessWithTokenW  = advapi32.NewProc("CreateProcessWithTokenW")
)

type deElevateOps struct {
	getShellWindow   func() uintptr
	getWindowPID     func(hwnd uintptr) uint32
	openProcess      func(pid uint32) (windows.Handle, error)
	processSessionID func(pid uint32) (uint32, error)
	currentSessionID func() (uint32, error)
	queryImagePath   func(h windows.Handle) (string, error)
	windowsDir       func() (string, error)
	openProcessToken func(h windows.Handle) (windows.Token, error)
	verifyToken      func(tok windows.Token) error
	dupPrimaryToken  func(tok windows.Token) (windows.Token, error)
	createProcess    func(tok windows.Token, exePath string, args []string, cwd string) error
	closeHandle      func(h windows.Handle)
}

var defaultDeElevateOps = deElevateOps{
	getShellWindow: func() uintptr {
		h, _, _ := procGetShellWindow.Call()
		return h
	},
	getWindowPID: func(hwnd uintptr) uint32 {
		var pid uint32
		_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		runtime.KeepAlive(&pid)
		return pid
	},
	openProcess: func(pid uint32) (windows.Handle, error) {
		return windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	},
	processSessionID: processSessionID,
	currentSessionID: func() (uint32, error) {
		return processSessionID(windows.GetCurrentProcessId())
	},
	queryImagePath:   QueryProcessImagePath,
	windowsDir:       windows.GetWindowsDirectory,
	openProcessToken: openDeElevateProcessToken,
	verifyToken:      verifyNonElevatedMediumToken,
	dupPrimaryToken:  duplicatePrimaryToken,
	createProcess:    createProcessWithToken,
	closeHandle:      closeWinHandle,
}

func closeWinHandle(h windows.Handle) {
	if h != 0 && h != windows.InvalidHandle {
		_ = windows.CloseHandle(h)
	}
}

func processSessionID(pid uint32) (uint32, error) {
	var sid uint32
	if err := windows.ProcessIdToSessionId(pid, &sid); err != nil {
		return 0, err
	}
	return sid, nil
}

// QueryProcessImagePath queries the full Win32 executable path of process
// handle h using a stack [1024]uint16 fast path, growing up to 32768 code units.
func QueryProcessImagePath(h windows.Handle) (string, error) {
	return queryProcessImagePathWith(h, windows.QueryFullProcessImageName)
}

func queryProcessImagePathWith(
	h windows.Handle,
	query func(windows.Handle, uint32, *uint16, *uint32) error,
) (string, error) {
	if h == 0 || h == windows.InvalidHandle {
		return "", errors.New("invalid process handle")
	}
	var stackBuf [initialImageBufChars]uint16
	size := uint32(len(stackBuf))
	err := query(h, 0, &stackBuf[0], &size)
	if err == nil {
		if size == 0 {
			return "", errors.New("QueryFullProcessImageName returned empty path")
		}
		return windows.UTF16ToString(stackBuf[:size]), nil
	}
	if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		return "", fmt.Errorf("QueryFullProcessImageName: %w", err)
	}
	return queryProcessImagePathGrow(h, query)
}

func queryProcessImagePathGrow(
	h windows.Handle,
	query func(windows.Handle, uint32, *uint16, *uint32) error,
) (string, error) {
	for n := initialImageBufChars * 2; n <= maxImageBufChars; n *= 2 {
		buf := make([]uint16, n)
		size := uint32(len(buf))
		err := query(h, 0, &buf[0], &size)
		if err == nil {
			if size == 0 {
				return "", errors.New("QueryFullProcessImageName returned empty path")
			}
			return windows.UTF16ToString(buf[:size]), nil
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			return "", fmt.Errorf("QueryFullProcessImageName: %w", err)
		}
	}
	return "", errors.New("QueryFullProcessImageName: path exceeds maximum buffer size")
}

// LaunchDeElevated launches exePath with args and working directory cwd under
// the interactive desktop shell's verified non-elevated (< High integrity)
// token. It fails closed and never falls back to an elevated launch.
func LaunchDeElevated(exePath string, args []string, cwd string) error {
	return launchDeElevatedWith(defaultDeElevateOps, exePath, args, cwd)
}

func validateDeElevateParams(exePath string, args []string, cwd string) (string, error) {
	trimmed := strings.TrimSpace(exePath)
	if trimmed == "" {
		return "", errors.New("de-elevate launch: executable path must not be empty")
	}
	if trimmed != exePath {
		return "", errors.New("de-elevate launch: executable path must not have surrounding whitespace")
	}
	if strings.IndexByte(exePath, 0) >= 0 {
		return "", errors.New("de-elevate launch: executable path contains NUL byte")
	}
	if IsUNCPath(exePath) || !filepath.IsAbs(exePath) {
		return "", fmt.Errorf("de-elevate launch: executable path %q must be absolute and non-UNC", exePath)
	}
	for i, arg := range args {
		if strings.IndexByte(arg, 0) >= 0 {
			return "", fmt.Errorf("de-elevate launch: argument %d contains NUL byte", i)
		}
	}
	if strings.IndexByte(cwd, 0) >= 0 {
		return "", errors.New("de-elevate launch: working directory contains NUL byte")
	}
	if strings.TrimSpace(cwd) == "" {
		cwd = filepath.Dir(exePath)
	}
	return cwd, nil
}

func launchDeElevatedWith(ops deElevateOps, exePath string, args []string, cwd string) error {
	effectiveCwd, err := validateDeElevateParams(exePath, args, cwd)
	if err != nil {
		return err
	}
	hProc, pid, err := openShellExplorerProcess(ops)
	if err != nil {
		return err
	}
	defer ops.closeHandle(hProc)

	if err := verifyShellExplorerHandle(ops, hProc, pid); err != nil {
		return err
	}
	primaryTok, err := acquireDeElevatedPrimaryToken(ops, hProc)
	if err != nil {
		return err
	}
	defer ops.closeHandle(windows.Handle(primaryTok))

	if err := ops.createProcess(primaryTok, exePath, args, effectiveCwd); err != nil {
		return fmt.Errorf("de-elevate launch: %w", err)
	}
	return nil
}

func openShellExplorerProcess(ops deElevateOps) (windows.Handle, uint32, error) {
	hwnd := ops.getShellWindow()
	if hwnd == 0 {
		return 0, 0, errors.New("de-elevate launch: shell window not found")
	}
	pid := ops.getWindowPID(hwnd)
	if pid == 0 {
		return 0, 0, errors.New("de-elevate launch: explorer process ID not found")
	}
	hProc, err := ops.openProcess(pid)
	if err != nil {
		return 0, 0, fmt.Errorf("de-elevate launch: open explorer process %d: %w", pid, err)
	}
	return hProc, pid, nil
}

func verifyShellExplorerHandle(ops deElevateOps, hProc windows.Handle, pid uint32) error {
	mySession, err := ops.currentSessionID()
	if err != nil {
		return fmt.Errorf("de-elevate launch: resolve current session ID: %w", err)
	}
	procSession, err := ops.processSessionID(pid)
	if err != nil {
		return fmt.Errorf("de-elevate launch: resolve explorer session ID: %w", err)
	}
	if procSession != mySession {
		return fmt.Errorf("de-elevate launch: explorer session %d does not match current session %d", procSession, mySession)
	}
	winDir, err := ops.windowsDir()
	if err != nil {
		return fmt.Errorf("de-elevate launch: resolve Windows directory: %w", err)
	}
	if strings.TrimSpace(winDir) == "" {
		return errors.New("de-elevate launch: Windows directory is empty")
	}
	imgPath, err := ops.queryImagePath(hProc)
	if err != nil {
		return fmt.Errorf("de-elevate launch: query explorer image path: %w", err)
	}
	canonical := filepath.Join(strings.TrimSpace(winDir), "explorer.exe")
	if !PathsEqual(imgPath, canonical) {
		return fmt.Errorf("de-elevate launch: shell process %d (%q) is not %q", pid, imgPath, canonical)
	}
	return nil
}

func acquireDeElevatedPrimaryToken(ops deElevateOps, hProc windows.Handle) (windows.Token, error) {
	procTok, err := ops.openProcessToken(hProc)
	if err != nil {
		return 0, fmt.Errorf("de-elevate launch: open explorer token: %w", err)
	}
	defer ops.closeHandle(windows.Handle(procTok))

	if ops.verifyToken == nil {
		return 0, errors.New("de-elevate launch: token verifier not configured")
	}
	if err := ops.verifyToken(procTok); err != nil {
		return 0, fmt.Errorf("de-elevate launch: %w", err)
	}
	primaryTok, err := ops.dupPrimaryToken(procTok)
	if err != nil {
		return 0, fmt.Errorf("de-elevate launch: duplicate explorer token: %w", err)
	}
	return primaryTok, nil
}

func openDeElevateProcessToken(hProc windows.Handle) (windows.Token, error) {
	var tok windows.Token
	if err := windows.OpenProcessToken(hProc, deElevateOpenTokenAccess, &tok); err != nil {
		return 0, err
	}
	return tok, nil
}

func duplicatePrimaryToken(procTok windows.Token) (windows.Token, error) {
	var primary windows.Token
	err := windows.DuplicateTokenEx(
		procTok,
		deElevateDupTokenAccess,
		nil,
		windows.SecurityImpersonation,
		windows.TokenPrimary,
		&primary,
	)
	if err != nil {
		return 0, err
	}
	return primary, nil
}

func verifyNonElevatedMediumToken(tok windows.Token) error {
	return verifyNonElevatedMediumTokenWith(tok, tokenElevationFlag, tokenIntegrityRID)
}

func verifyNonElevatedMediumTokenWith(
	tok windows.Token,
	elevFn func(windows.Token) (bool, error),
	ridFn func(windows.Token) (uint32, error),
) error {
	elevated, err := elevFn(tok)
	if err != nil {
		return fmt.Errorf("verify explorer token elevation: %w", err)
	}
	if elevated {
		return errors.New("explorer token is elevated")
	}
	rid, err := ridFn(tok)
	if err != nil {
		return fmt.Errorf("verify explorer token integrity: %w", err)
	}
	if rid >= securityMandatoryHighRID {
		return fmt.Errorf("explorer token integrity level 0x%x is >= High (0x%x)", rid, securityMandatoryHighRID)
	}
	return nil
}

func tokenElevationFlag(tok windows.Token) (bool, error) {
	var elevation uint32
	var retLen uint32
	err := windows.GetTokenInformation(
		tok,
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

func tokenIntegrityRID(tok windows.Token) (uint32, error) {
	var needed uint32
	err := windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, nil, 0, &needed)
	if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		if err == nil {
			return 0, errors.New("GetTokenInformation(TokenIntegrityLevel): unexpected empty buffer success")
		}
		return 0, fmt.Errorf("GetTokenInformation(TokenIntegrityLevel) size: %w", err)
	}
	minSize := uint32(unsafe.Sizeof(windows.Tokenmandatorylabel{}))
	if needed < minSize || needed > maxTokenInfoBytes {
		return 0, fmt.Errorf("GetTokenInformation(TokenIntegrityLevel): invalid buffer size %d", needed)
	}
	ptrSize := uint32(unsafe.Sizeof(uintptr(0)))
	words := make([]uintptr, (needed+ptrSize-1)/ptrSize)
	bufBytes := unsafe.Slice((*byte)(unsafe.Pointer(&words[0])), len(words)*int(ptrSize))
	var retLen uint32
	if err := windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, &bufBytes[0], needed, &retLen); err != nil {
		return 0, fmt.Errorf("GetTokenInformation(TokenIntegrityLevel): %w", err)
	}
	if retLen < minSize || int(retLen) > len(bufBytes) {
		return 0, errors.New("short TokenIntegrityLevel result")
	}
	base := uintptr(unsafe.Pointer(&words[0]))
	sidAddr := words[0]
	if sidAddr < base || sidAddr >= base+uintptr(retLen) {
		return 0, errors.New("integrity SID pointer out of bounds")
	}
	rid, err := parseIntegritySIDBytes(bufBytes[int(sidAddr-base):retLen])
	runtime.KeepAlive(words)
	return rid, err
}

func parseIntegritySIDBytes(sid []byte) (uint32, error) {
	// Binary Windows SID: Revision(1) + SubAuthorityCount(1) +
	// IdentifierAuthority(6, big-endian) + SubAuthority[N](4*N, little-endian).
	if len(sid) < 8 || sid[0] != 1 {
		return 0, errors.New("invalid integrity SID header")
	}
	subCount := int(sid[1])
	if subCount == 0 || len(sid) < 8+subCount*4 {
		return 0, errors.New("invalid integrity SID sub-authority count")
	}
	// SECURITY_MANDATORY_LABEL_AUTHORITY = {0, 0, 0, 0, 0, 16} (S-1-16-*).
	if sid[2] != 0 || sid[3] != 0 || sid[4] != 0 || sid[5] != 0 || sid[6] != 0 || sid[7] != 16 {
		return 0, errors.New("unexpected integrity SID authority")
	}
	off := 8 + (subCount-1)*4
	return binary.LittleEndian.Uint32(sid[off : off+4]), nil
}

var (
	createEnvBlockFn = func(tok windows.Token) (*uint16, error) {
		var env *uint16
		if err := windows.CreateEnvironmentBlock(&env, tok, false); err != nil {
			return nil, fmt.Errorf("CreateEnvironmentBlock: %w", err)
		}
		return env, nil
	}
	destroyEnvBlockFn = func(env *uint16) {
		if env != nil {
			_ = windows.DestroyEnvironmentBlock(env)
		}
	}
	createProcessWithTokenCall = func(
		token windows.Token,
		exePtr *uint16,
		cmdBuf []uint16,
		creationFlags uint32,
		envBlock *uint16,
		cwdPtr *uint16,
		si *windows.StartupInfo,
		pi *windows.ProcessInformation,
	) (uintptr, error) {
		r1, _, callErr := procCreateProcessWithTokenW.Call(
			uintptr(token),
			0, // dwLogonFlags: Explorer's interactive session already has HKCU mounted
			uintptr(unsafe.Pointer(exePtr)),
			uintptr(unsafe.Pointer(&cmdBuf[0])),
			uintptr(creationFlags), // never DETACHED_PROCESS (conflicts with implicit CREATE_NEW_CONSOLE)
			uintptr(unsafe.Pointer(envBlock)),
			uintptr(unsafe.Pointer(cwdPtr)),
			uintptr(unsafe.Pointer(si)),
			uintptr(unsafe.Pointer(pi)),
		)
		runtime.KeepAlive(exePtr)
		runtime.KeepAlive(cmdBuf)
		runtime.KeepAlive(envBlock)
		runtime.KeepAlive(cwdPtr)
		runtime.KeepAlive(si)
		runtime.KeepAlive(pi)
		return r1, callErr
	}
)

func createProcessWithToken(tok windows.Token, exePath string, args []string, cwd string) error {
	exePtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return fmt.Errorf("encode exe path: %w", err)
	}
	cmdArgs := append([]string{exePath}, args...)
	cmdBuf, err := windows.UTF16FromString(FormatCommandLine(cmdArgs))
	if err != nil {
		return fmt.Errorf("encode command line: %w", err)
	}
	cwdPtr, err := windows.UTF16PtrFromString(cwd)
	if err != nil {
		return fmt.Errorf("encode working dir: %w", err)
	}
	envBlock, err := createEnvBlockFn(tok)
	if err != nil {
		return err
	}
	defer destroyEnvBlockFn(envBlock)

	var creationFlags uint32
	if envBlock != nil {
		creationFlags = windows.CREATE_UNICODE_ENVIRONMENT
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation

	r1, callErr := createProcessWithTokenCall(tok, exePtr, cmdBuf, creationFlags, envBlock, cwdPtr, &si, &pi)
	if r1 == 0 {
		return formatCreateProcessWithTokenErr(callErr)
	}
	closeWinHandle(pi.Process)
	closeWinHandle(pi.Thread)
	return nil
}

func formatCreateProcessWithTokenErr(callErr error) error {
	err := nonZeroWinErr(callErr, "CreateProcessWithTokenW failed")
	if errors.Is(err, windows.ERROR_SERVICE_DISABLED) || errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
		return fmt.Errorf("Secondary Logon service (seclogon) disabled/unavailable: %w", err)
	}
	return fmt.Errorf("CreateProcessWithTokenW: %w", err)
}

func nonZeroWinErr(err error, fallback string) error {
	var errno syscall.Errno
	if err != nil && (!errors.As(err, &errno) || errno != 0) {
		return err
	}
	return errors.New(fallback)
}
