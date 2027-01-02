//go:build windows

package elevate

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
	"golang.org/x/sys/windows"
)

const (
	swShowNormal  = 1
	hresultSFalse = syscall.Errno(1)
)

var (
	shell32           = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteW = shell32.NewProc("ShellExecuteW")
)

// IsAdmin reports whether the current process has an elevated administrator token.
func IsAdmin() bool {
	return winutil.IsElevated()
}

type shellExecFunc func(verb, exe, params, cwd string) (uintptr, error)

func withSTACOM(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
	if err == nil || errors.Is(err, hresultSFalse) {
		defer windows.CoUninitialize()
	}
	fn()
}

func encodeShellExecuteArgs(verb, exe, params, cwd string) (verbPtr, exePtr, paramsPtr, cwdPtr *uint16, err error) {
	verbPtr, err = windows.UTF16PtrFromString(verb)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("encode verb: %w", err)
	}
	exePtr, err = windows.UTF16PtrFromString(exe)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("encode executable path: %w", err)
	}
	paramsPtr, err = windows.UTF16PtrFromString(params)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("encode parameters: %w", err)
	}
	cwdPtr, err = windows.UTF16PtrFromString(cwd)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("encode working directory: %w", err)
	}
	return verbPtr, exePtr, paramsPtr, cwdPtr, nil
}

func defaultShellExecute(verb, exe, params, cwd string) (uintptr, error) {
	verbPtr, exePtr, paramsPtr, cwdPtr, err := encodeShellExecuteArgs(verb, exe, params, cwd)
	if err != nil {
		return 0, err
	}
	var ret uintptr
	var callErr error
	withSTACOM(func() {
		ret, _, callErr = procShellExecuteW.Call(
			0,
			uintptr(unsafe.Pointer(verbPtr)),
			uintptr(unsafe.Pointer(exePtr)),
			uintptr(unsafe.Pointer(paramsPtr)),
			uintptr(unsafe.Pointer(cwdPtr)),
			uintptr(swShowNormal),
		)
	})
	runtime.KeepAlive(verbPtr)
	runtime.KeepAlive(exePtr)
	runtime.KeepAlive(paramsPtr)
	runtime.KeepAlive(cwdPtr)
	return ret, callErr
}

// RelaunchElevated starts a new copy of the current executable with UAC
// elevation ("runas") using the current process arguments and System32 CWD.
func RelaunchElevated() error {
	var args []string
	if len(os.Args) > 1 {
		args = os.Args[1:]
	}
	return RelaunchElevatedWithArgs(args)
}

// RelaunchElevatedWithArgs starts a new copy of the current executable with UAC
// elevation ("runas") using properly escaped arguments and System32 as CWD.
func RelaunchElevatedWithArgs(args []string) error {
	return relaunchWith(defaultShellExecute, os.Executable, winutil.SystemDirectory, args)
}

func shellExecuteErrorMessage(code uintptr) string {
	switch code {
	case 0:
		return "out of memory or resources"
	case 2:
		return "file not found"
	case 3:
		return "path not found"
	case 5:
		return "access denied"
	case 8:
		return "not enough memory"
	case 26:
		return "sharing violation"
	case 27:
		return "filename association incomplete or invalid"
	case 28:
		return "DDE transaction timed out"
	case 29:
		return "DDE transaction failed"
	case 30:
		return "DDE transaction busy"
	case 31:
		return "no application associated with file extension"
	case 32:
		return "DLL not found"
	default:
		return "unknown ShellExecuteW error"
	}
}

func formatShellExecuteError(code uintptr, callErr error) error {
	if errors.Is(callErr, errorCancelled) {
		return ErrUACCancelled
	}
	msg := shellExecuteErrorMessage(code)
	var errno syscall.Errno
	hasRealErr := callErr != nil && (!errors.As(callErr, &errno) || errno != 0)
	if hasRealErr {
		return fmt.Errorf("ShellExecuteW runas failed (code %d: %s): %w", code, msg, callErr)
	}
	return fmt.Errorf("ShellExecuteW runas failed (code %d: %s)", code, msg)
}

func relaunchWith(execFn shellExecFunc, exeFn func() (string, error), cwdFn func() (string, error), args []string) error {
	if err := checkNoNUL(args); err != nil {
		return err
	}
	exe, err := exeFn()
	if err != nil {
		return fmt.Errorf("resolve executable path: %w", err)
	}
	cwd, err := cwdFn()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}
	params := FormatArgs(args)

	ret, callErr := execFn("runas", exe, params, cwd)
	// ShellExecuteW returns a value > 32 on success.
	if ret <= 32 {
		return formatShellExecuteError(ret, callErr)
	}
	return nil
}

func checkNoNUL(args []string) error {
	for i, arg := range args {
		if strings.IndexByte(arg, 0) >= 0 {
			return fmt.Errorf("argument %d contains NUL byte", i)
		}
	}
	return nil
}
