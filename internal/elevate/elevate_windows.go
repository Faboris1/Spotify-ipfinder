//go:build windows

package elevate

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

const (
	tokenQuery          = 0x0008
	tokenElevationClass = 20
	swShowNormal        = 1
)

var (
	advapi32                = syscall.NewLazyDLL("advapi32.dll")
	procOpenProcessToken    = advapi32.NewProc("OpenProcessToken")
	procGetTokenInformation = advapi32.NewProc("GetTokenInformation")
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procGetCurrentProcess   = kernel32.NewProc("GetCurrentProcess")
	shell32                 = syscall.NewLazyDLL("shell32.dll")
	procShellExecuteW       = shell32.NewProc("ShellExecuteW")
)

type tokenElevation struct {
	TokenIsElevated uint32
}

// IsAdmin reports whether the current process has an elevated administrator token.
func IsAdmin() bool {
	processHandle, _, _ := procGetCurrentProcess.Call()
	var token syscall.Handle
	r1, _, _ := procOpenProcessToken.Call(
		processHandle,
		uintptr(tokenQuery),
		uintptr(unsafe.Pointer(&token)),
	)
	if r1 == 0 {
		return false
	}
	defer func() { _ = syscall.CloseHandle(token) }()

	var elevation tokenElevation
	var returnLength uint32
	r1, _, _ = procGetTokenInformation.Call(
		uintptr(token),
		uintptr(tokenElevationClass),
		uintptr(unsafe.Pointer(&elevation)),
		uintptr(unsafe.Sizeof(elevation)),
		uintptr(unsafe.Pointer(&returnLength)),
	)
	if r1 == 0 || returnLength < uint32(unsafe.Sizeof(elevation)) {
		return false
	}
	return elevation.TokenIsElevated != 0
}

type shellExecFunc func(verb, exe, params, cwd string) (uintptr, error)

func encodeShellExecuteArgs(verb, exe, params, cwd string) (verbPtr, exePtr, paramsPtr, cwdPtr *uint16, err error) {
	verbPtr, err = syscall.UTF16PtrFromString(verb)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("encode verb: %w", err)
	}
	exePtr, err = syscall.UTF16PtrFromString(exe)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("encode executable path: %w", err)
	}
	paramsPtr, err = syscall.UTF16PtrFromString(params)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("encode parameters: %w", err)
	}
	cwdPtr, err = syscall.UTF16PtrFromString(cwd)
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

	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(exePtr)),
		uintptr(unsafe.Pointer(paramsPtr)),
		uintptr(unsafe.Pointer(cwdPtr)),
		uintptr(swShowNormal),
	)
	return ret, callErr
}

// RelaunchElevated starts a new copy of the current executable with UAC
// elevation ("runas") using the current process arguments and working directory.
func RelaunchElevated() error {
	var args []string
	if len(os.Args) > 1 {
		args = os.Args[1:]
	}
	return RelaunchElevatedWithArgs(args)
}

// RelaunchElevatedWithArgs starts a new copy of the current executable with UAC
// elevation ("runas") using properly escaped arguments and the current working
// directory.
func RelaunchElevatedWithArgs(args []string) error {
	return relaunchWith(defaultShellExecute, os.Executable, os.Getwd, args)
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
	msg := shellExecuteErrorMessage(code)
	var errno syscall.Errno
	hasRealErr := callErr != nil && (!errors.As(callErr, &errno) || errno != 0)
	if hasRealErr {
		return fmt.Errorf("ShellExecuteW runas failed (code %d: %s): %w", code, msg, callErr)
	}
	return fmt.Errorf("ShellExecuteW runas failed (code %d: %s)", code, msg)
}

func relaunchWith(execFn shellExecFunc, exeFn func() (string, error), getwdFn func() (string, error), args []string) error {
	if err := checkNoNUL(args); err != nil {
		return err
	}
	exe, err := exeFn()
	if err != nil {
		return fmt.Errorf("resolve executable path: %w", err)
	}
	cwd, err := getwdFn()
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
