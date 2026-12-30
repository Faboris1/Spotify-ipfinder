//go:build windows

package elevate

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"
)

const (
	seeMaskNoCloseProcess = 0x00000040
	swHide                = 0
	errorCancelled        = syscall.Errno(1223)
	waitObject0           = 0x00000000
	waitTimeout           = 0x00000102
	infiniteWait          = 0xFFFFFFFF
)

var (
	procShellExecuteExW        = shell32.NewProc("ShellExecuteExW")
	procWaitForSingleObject    = kernel32.NewProc("WaitForSingleObject")
	procGetExitCodeProcess     = kernel32.NewProc("GetExitCodeProcess")
	procCloseHandleKernel      = kernel32.NewProc("CloseHandle")
	errElevatedWaitTimeout     = errors.New("elevated helper timed out")
	errElevatedNoProcessHandle = errors.New("ShellExecuteExW returned no process handle")
)

type shellExecuteInfo struct {
	cbSize       uint32
	fMask        uint32
	hwnd         uintptr
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     uintptr
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    uintptr
	dwHotKey     uint32
	hIcon        uintptr
	hProcess     uintptr
}

// waitOps abstracts the Win32 calls used by RunElevatedWait so the control
// flow can be tested without a UAC prompt.
type waitOps struct {
	shellExecute func(verb, exe, params, cwd string) (uintptr, error)
	wait         func(h uintptr, ms uint32) (uint32, error)
	exitCode     func(h uintptr) (uint32, error)
	closeHandle  func(h uintptr)
}

var defaultWaitOps = waitOps{
	shellExecute: shellExecuteEx,
	wait:         waitForSingleObject,
	exitCode:     getExitCodeProcess,
	closeHandle:  closeProcessHandle,
}

// mapShellExecuteExError converts Win32 ERROR_CANCELLED (UAC declined) into
// ErrUACCancelled.
func mapShellExecuteExError(err error) error {
	var errno syscall.Errno
	if errors.As(err, &errno) && errno == errorCancelled {
		return ErrUACCancelled
	}
	return err
}

func shellExecuteEx(verb, exe, params, cwd string) (uintptr, error) {
	verbPtr, exePtr, paramsPtr, cwdPtr, err := encodeShellExecuteArgs(verb, exe, params, cwd)
	if err != nil {
		return 0, err
	}
	info := shellExecuteInfo{
		fMask:        seeMaskNoCloseProcess,
		lpVerb:       verbPtr,
		lpFile:       exePtr,
		lpParameters: paramsPtr,
		lpDirectory:  cwdPtr,
		nShow:        swHide,
	}
	info.cbSize = uint32(unsafe.Sizeof(info))
	ret, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&info)))
	if ret == 0 {
		if callErr == nil || callErr == syscall.Errno(0) {
			callErr = errors.New("ShellExecuteExW failed")
		}
		return 0, mapShellExecuteExError(callErr)
	}
	return info.hProcess, nil
}

func waitForSingleObject(h uintptr, ms uint32) (uint32, error) {
	ret, _, callErr := procWaitForSingleObject.Call(h, uintptr(ms))
	if uint32(ret) == 0xFFFFFFFF {
		return 0, fmt.Errorf("WaitForSingleObject: %w", callErr)
	}
	return uint32(ret), nil
}

func getExitCodeProcess(h uintptr) (uint32, error) {
	var code uint32
	ret, _, callErr := procGetExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&code)))
	if ret == 0 {
		return 0, fmt.Errorf("GetExitCodeProcess: %w", callErr)
	}
	return code, nil
}

func closeProcessHandle(h uintptr) {
	_, _, _ = procCloseHandleKernel.Call(h)
}

func timeoutMillis(timeout time.Duration) uint32 {
	if timeout <= 0 {
		return infiniteWait
	}
	ms := timeout.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	if ms >= infiniteWait {
		return infiniteWait - 1
	}
	return uint32(ms)
}

// RunElevatedWait relaunches the current executable with UAC elevation using
// args, hidden, waits up to timeout (<= 0 waits forever) for it to exit, and
// returns its exit code. A declined UAC prompt yields ErrUACCancelled.
func RunElevatedWait(args []string, timeout time.Duration) (int, error) {
	return runElevatedWaitWith(defaultWaitOps, "runas", os.Executable, os.Getwd, args, timeout)
}

func runElevatedWaitWith(ops waitOps, verb string, exeFn func() (string, error), getwdFn func() (string, error), args []string, timeout time.Duration) (int, error) {
	if err := checkNoNUL(args); err != nil {
		return -1, err
	}
	exe, err := exeFn()
	if err != nil {
		return -1, fmt.Errorf("resolve executable path: %w", err)
	}
	cwd, err := getwdFn()
	if err != nil {
		return -1, fmt.Errorf("resolve working directory: %w", err)
	}
	h, err := ops.shellExecute(verb, exe, FormatArgs(args), cwd)
	if err != nil {
		return -1, fmt.Errorf("ShellExecuteExW %s: %w", verb, err)
	}
	if h == 0 {
		return -1, errElevatedNoProcessHandle
	}
	defer ops.closeHandle(h)

	status, err := ops.wait(h, timeoutMillis(timeout))
	if err != nil {
		return -1, err
	}
	if status == waitTimeout {
		return -1, errElevatedWaitTimeout
	}
	if status != waitObject0 {
		return -1, fmt.Errorf("unexpected wait status 0x%x", status)
	}
	code, err := ops.exitCode(h)
	if err != nil {
		return -1, err
	}
	return int(code), nil
}
