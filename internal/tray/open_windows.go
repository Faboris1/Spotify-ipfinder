//go:build windows

package tray

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
	"golang.org/x/sys/windows"
)

const (
	allowedRepoPathPrefix = "/Faboris1/Spotify-ipfinder/"
	logonWithProfile      = 0x00000001
	swShowNormal          = 1
)

// OpenTarget opens an allowlisted GitHub release URL, a local directory, or a
// local regular .log/.txt file using the default Windows handler. When running
// elevated, it launches via Explorer's verified medium-integrity token so
// browsers, editors, and Explorer never run at High Integrity.
func OpenTarget(target string) error {
	return openTargetWith(target, isProcessElevated(), openTargetShellExecute, func(safe string) error {
		return openTargetDeElevated(defaultOpenDeElevateOps, safe)
	})
}

func openTargetWith(target string, elevated bool, shellFn, deElevFn func(string) error) error {
	safeTarget, err := validateOpenTarget(target)
	if err != nil {
		return err
	}
	if elevated {
		return deElevFn(safeTarget)
	}
	return shellFn(safeTarget)
}

func isProcessElevated() bool {
	return winutil.IsElevated()
}

var (
	shellExecuteFn = func(verb, target *uint16) (uintptr, error) {
		ret, _, callErr := procShellExecuteW.Call(
			0,
			uintptr(unsafe.Pointer(verb)),
			uintptr(unsafe.Pointer(target)),
			0,
			0,
			swShowNormal,
		)
		return ret, callErr
	}
	createProcessWithTokenFn = func(token uintptr, exe, cmd, cwd *uint16, si *syscall.StartupInfo, pi *syscall.ProcessInformation) (uintptr, error) {
		r1, _, callErr := procCreateProcessWithTokenW.Call(
			token,
			logonWithProfile,
			uintptr(unsafe.Pointer(exe)),
			uintptr(unsafe.Pointer(cmd)),
			0,
			0,
			uintptr(unsafe.Pointer(cwd)),
			uintptr(unsafe.Pointer(si)),
			uintptr(unsafe.Pointer(pi)),
		)
		return r1, callErr
	}
)

func openTargetShellExecute(safeTarget string) error {
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	tPtr, err := syscall.UTF16PtrFromString(safeTarget)
	if err != nil {
		return err
	}
	ret, callErr := shellExecuteFn(verb, tPtr)
	if ret <= 32 {
		return fmt.Errorf("tray: ShellExecuteW failed (code %d): %w", ret, callErr)
	}
	return nil
}

type openDeElevateOps struct {
	getShellWindow  func() uintptr
	getWindowPID    func(hwnd uintptr) uint32
	verifyShellProc func(pid uint32) error
	openProcess     func(pid uint32) (windows.Handle, error)
	openToken       func(proc windows.Handle) (windows.Token, error)
	isElevated      func(token windows.Token) bool
	dupToken        func(token windows.Token) (windows.Token, error)
	windowsDir      func() (string, error)
	createProcess   func(token windows.Token, explorerExe, target, cwd string) error
	closeHandle     func(h windows.Handle)
}

var defaultOpenDeElevateOps = openDeElevateOps{
	getShellWindow: func() uintptr {
		h, _, _ := procGetShellWindow.Call()
		return h
	},
	getWindowPID: func(hwnd uintptr) uint32 {
		var pid uint32
		procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		return pid
	},
	verifyShellProc: verifyExplorerProcess,
	openProcess: func(pid uint32) (windows.Handle, error) {
		return windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	},
	openToken: func(proc windows.Handle) (windows.Token, error) {
		var tok windows.Token
		if err := windows.OpenProcessToken(proc, windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &tok); err != nil {
			return 0, err
		}
		return tok, nil
	},
	isElevated: func(token windows.Token) bool {
		return token.IsElevated()
	},
	dupToken: func(token windows.Token) (windows.Token, error) {
		var primary windows.Token
		err := windows.DuplicateTokenEx(
			token,
			windows.MAXIMUM_ALLOWED,
			nil,
			windows.SecurityImpersonation,
			windows.TokenPrimary,
			&primary,
		)
		return primary, err
	},
	windowsDir:    windows.GetWindowsDirectory,
	createProcess: createExplorerProcessWithToken,
	closeHandle: func(h windows.Handle) {
		if h != 0 && h != windows.InvalidHandle {
			_ = windows.CloseHandle(h)
		}
	},
}

func isExplorerImage(imgPath string) bool {
	return imgPath != "" && strings.EqualFold(filepath.Base(imgPath), "explorer.exe")
}

func verifyExplorerProcess(pid uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("open shell window process %d: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var buf [windows.MAX_PATH * 2]uint16
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return fmt.Errorf("query shell window process %d: %w", pid, err)
	}
	if !isExplorerImage(windows.UTF16ToString(buf[:size])) {
		return fmt.Errorf("shell window process %d is not explorer.exe", pid)
	}
	return nil
}

func openTargetDeElevated(ops openDeElevateOps, target string) error {
	if strings.ContainsRune(target, '"') {
		return errors.New("tray: target must not contain quotes")
	}
	hwnd := ops.getShellWindow()
	if hwnd == 0 {
		return errors.New("tray: de-elevate open: shell window not found")
	}
	pid := ops.getWindowPID(hwnd)
	if pid == 0 {
		return errors.New("tray: de-elevate open: explorer PID not found")
	}
	if ops.verifyShellProc != nil {
		if err := ops.verifyShellProc(pid); err != nil {
			return fmt.Errorf("tray: de-elevate open: %w", err)
		}
	}
	return launchViaExplorerToken(ops, pid, target)
}

func launchViaExplorerToken(ops openDeElevateOps, pid uint32, target string) error {
	hProc, err := ops.openProcess(pid)
	if err != nil {
		return fmt.Errorf("tray: de-elevate open: open explorer: %w", err)
	}
	defer ops.closeHandle(hProc)

	procTok, err := ops.openToken(hProc)
	if err != nil {
		return fmt.Errorf("tray: de-elevate open: open token: %w", err)
	}
	defer ops.closeHandle(windows.Handle(procTok))

	if ops.isElevated(procTok) {
		return errors.New("tray: de-elevate open: explorer token is elevated")
	}
	primaryTok, err := ops.dupToken(procTok)
	if err != nil {
		return fmt.Errorf("tray: de-elevate open: duplicate token: %w", err)
	}
	defer ops.closeHandle(windows.Handle(primaryTok))

	winDir, err := ops.windowsDir()
	if err != nil || winDir == "" {
		return fmt.Errorf("tray: de-elevate open: windows dir: %w", err)
	}
	explorerExe := filepath.Join(winDir, "explorer.exe")
	if err := ops.createProcess(primaryTok, explorerExe, target, winDir); err != nil {
		return fmt.Errorf("tray: de-elevate open: launch explorer: %w", err)
	}
	return nil
}

func createExplorerProcessWithToken(token windows.Token, explorerExe, target, cwd string) error {
	exePtr, err := syscall.UTF16PtrFromString(explorerExe)
	if err != nil {
		return err
	}
	cmdLine := elevate.FormatArgs([]string{explorerExe, target})
	cmdPtr, err := syscall.UTF16PtrFromString(cmdLine)
	if err != nil {
		return err
	}
	cwdPtr, err := syscall.UTF16PtrFromString(cwd)
	if err != nil {
		return err
	}
	var si syscall.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi syscall.ProcessInformation
	r1, callErr := createProcessWithTokenFn(uintptr(token), exePtr, cmdPtr, cwdPtr, &si, &pi)
	if r1 == 0 {
		return callErr
	}
	if pi.Process != 0 && pi.Process != syscall.InvalidHandle {
		_ = syscall.CloseHandle(pi.Process)
	}
	if pi.Thread != 0 && pi.Thread != syscall.InvalidHandle {
		_ = syscall.CloseHandle(pi.Thread)
	}
	return nil
}

func validateOpenTarget(target string) (string, error) {
	if target == "" {
		return "", fmt.Errorf("tray: empty target")
	}
	if hasControlChar(target) {
		return "", fmt.Errorf("tray: target contains control characters")
	}
	if u, err := url.Parse(target); err == nil && len(u.Scheme) > 1 {
		return validateAllowedURL(u, target)
	}
	return validateLocalTarget(target)
}

func isSafeRepoPath(p string) bool {
	if strings.Contains(p, `\`) || !strings.HasPrefix(p, allowedRepoPathPrefix) {
		return false
	}
	if slices.Contains(strings.Split(p, "/"), "..") {
		return false
	}
	return strings.HasPrefix(path.Clean(p), allowedRepoPathPrefix)
}

func validateAllowedURL(u *url.URL, raw string) (string, error) {
	if !strings.EqualFold(u.Scheme, "https") {
		return "", fmt.Errorf("tray: disallowed URL scheme %q", u.Scheme)
	}
	if !strings.EqualFold(u.Host, "github.com") || u.User != nil || u.Opaque != "" {
		return "", fmt.Errorf("tray: disallowed URL host")
	}
	if !isSafeRepoPath(u.Path) {
		return "", fmt.Errorf("tray: disallowed URL path")
	}
	return raw, nil
}

func validateLocalTarget(target string) (string, error) {
	if strings.HasPrefix(target, `\\`) || strings.HasPrefix(target, "//") {
		return "", fmt.Errorf("tray: UNC paths are not allowed")
	}
	clean := filepath.Clean(target)
	if strings.HasPrefix(clean, `\\`) || !filepath.IsAbs(clean) {
		return "", fmt.Errorf("tray: target must be a local absolute path")
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return "", fmt.Errorf("tray: stat target: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("tray: symlink targets are not allowed")
	}
	if rp, err := winutil.IsReparsePoint(clean); err != nil {
		return "", fmt.Errorf("tray: check target reparse point: %w", err)
	} else if rp {
		return "", fmt.Errorf("tray: reparse point targets are not allowed")
	}
	if err := winutil.CheckNoSymlinkAncestors(clean); err != nil {
		return "", fmt.Errorf("tray: unsafe target ancestor: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("tray: resolve target: %w", err)
	}
	if strings.HasPrefix(resolved, `\\`) || !filepath.IsAbs(resolved) {
		return "", fmt.Errorf("tray: resolved path must be local and absolute")
	}
	return checkResolvedTarget(resolved)
}

func checkResolvedTarget(resolved string) (string, error) {
	info, err := os.Lstat(resolved)
	if err != nil {
		return "", fmt.Errorf("tray: stat resolved target: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("tray: resolved target is a symlink")
	}
	if rp, err := winutil.IsReparsePoint(resolved); err != nil {
		return "", fmt.Errorf("tray: check resolved target reparse point: %w", err)
	} else if rp {
		return "", fmt.Errorf("tray: resolved target is a reparse point")
	}
	if info.IsDir() {
		return resolved, nil
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("tray: target is not a regular file or directory")
	}
	ext := strings.ToLower(filepath.Ext(resolved))
	if ext != ".log" && ext != ".txt" {
		return "", fmt.Errorf("tray: disallowed file extension %q", ext)
	}
	return resolved, nil
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r <= 0x1f || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}
