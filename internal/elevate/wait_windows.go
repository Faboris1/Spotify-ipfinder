//go:build windows

package elevate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
	"golang.org/x/sys/windows"
)

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskFlagNoUI       = 0x00000400
	shellExecExFlags      = seeMaskNoCloseProcess | seeMaskFlagNoUI
	swHide                = 0
	errorCancelled        = syscall.Errno(1223)
	waitObject0           = windows.WAIT_OBJECT_0
	waitTimeout           = uint32(windows.WAIT_TIMEOUT)
	infiniteWait          = windows.INFINITE
	waitPollSlice         = 200 * time.Millisecond
)

var (
	procShellExecuteExW        = shell32.NewProc("ShellExecuteExW")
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
		fMask:        shellExecExFlags,
		lpVerb:       verbPtr,
		lpFile:       exePtr,
		lpParameters: paramsPtr,
		lpDirectory:  cwdPtr,
		nShow:        swHide,
	}
	info.cbSize = uint32(unsafe.Sizeof(info))
	var ret uintptr
	var callErr error
	withSTACOM(func() {
		ret, _, callErr = procShellExecuteExW.Call(uintptr(unsafe.Pointer(&info)))
	})
	runtime.KeepAlive(verbPtr)
	runtime.KeepAlive(exePtr)
	runtime.KeepAlive(paramsPtr)
	runtime.KeepAlive(cwdPtr)
	runtime.KeepAlive(&info)
	if ret == 0 {
		if callErr == nil || callErr == syscall.Errno(0) {
			callErr = errors.New("ShellExecuteExW failed")
		}
		return 0, mapShellExecuteExError(callErr)
	}
	return info.hProcess, nil
}

func waitForSingleObject(h uintptr, ms uint32) (uint32, error) {
	status, err := windows.WaitForSingleObject(windows.Handle(h), ms)
	if status == windows.WAIT_FAILED {
		return 0, fmt.Errorf("WaitForSingleObject: %w", err)
	}
	return status, nil
}

func getExitCodeProcess(h uintptr) (uint32, error) {
	var code uint32
	if err := windows.GetExitCodeProcess(windows.Handle(h), &code); err != nil {
		return 0, fmt.Errorf("GetExitCodeProcess: %w", err)
	}
	return code, nil
}

func closeProcessHandle(h uintptr) {
	if h == 0 || h == ^uintptr(0) {
		return
	}
	_ = windows.CloseHandle(windows.Handle(h))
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
	return RunElevatedWaitCtx(context.Background(), args, timeout)
}

// RunElevatedWaitCtx behaves like RunElevatedWait, polling in 200ms slices so
// ctx cancellation returns promptly after closing the process handle (without
// killing the elevated child).
func RunElevatedWaitCtx(ctx context.Context, args []string, timeout time.Duration) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return runElevatedWaitWith(ctx, defaultWaitOps, "runas", os.Executable, winutil.SystemDirectory, args, timeout)
}

func resolveLaunchTarget(exeFn, cwdFn func() (string, error), args []string) (exe, cwd string, err error) {
	if err := checkNoNUL(args); err != nil {
		return "", "", err
	}
	exe, err = exeFn()
	if err != nil {
		return "", "", fmt.Errorf("resolve executable path: %w", err)
	}
	cwd, err = cwdFn()
	if err != nil {
		return "", "", fmt.Errorf("resolve working directory: %w", err)
	}
	return exe, cwd, nil
}

func runElevatedWaitWith(
	ctx context.Context,
	ops waitOps,
	verb string,
	exeFn func() (string, error),
	cwdFn func() (string, error),
	args []string,
	timeout time.Duration,
) (int, error) {
	if err := ctx.Err(); err != nil {
		return -1, err
	}
	exe, cwd, err := resolveLaunchTarget(exeFn, cwdFn, args)
	if err != nil {
		return -1, err
	}
	h, err := ops.shellExecute(verb, exe, FormatArgs(args), cwd)
	if err != nil {
		return -1, fmt.Errorf("ShellExecuteExW %s: %w", verb, err)
	}
	if h == 0 || h == ^uintptr(0) {
		return -1, errElevatedNoProcessHandle
	}
	defer ops.closeHandle(h)

	if err := pollWait(ctx, ops.wait, h, timeout, waitPollSlice); err != nil {
		return -1, err
	}
	code, err := ops.exitCode(h)
	if err != nil {
		return -1, err
	}
	return int(code), nil
}

func pollWait(ctx context.Context, waitFn func(uintptr, uint32) (uint32, error), h uintptr, timeout, slice time.Duration) error {
	if slice <= 0 {
		slice = waitPollSlice
	}
	var deadline time.Time
	hasDeadline := timeout > 0
	if hasDeadline {
		deadline = time.Now().Add(timeout)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		waitDur := slice
		if hasDeadline {
			rem := time.Until(deadline)
			if rem <= 0 {
				return ErrWaitTimeout
			}
			if rem < waitDur {
				waitDur = rem
			}
		}
		status, err := waitFn(h, timeoutMillis(waitDur))
		if err != nil {
			return err
		}
		if status == waitObject0 {
			return nil
		}
		if status != waitTimeout {
			return fmt.Errorf("unexpected wait status 0x%x", status)
		}
		if hasDeadline && !time.Now().Before(deadline) {
			return ErrWaitTimeout
		}
	}
}
