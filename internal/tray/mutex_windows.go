//go:build windows

package tray

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var createMutexFn = func(namePtr *uint16) (uintptr, error) {
	// Pass bInitialOwner = 0 so releasing does not depend on OS thread affinity.
	handle, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(namePtr)))
	runtime.KeepAlive(namePtr)
	return handle, callErr
}

// AcquireSingleInstance creates or opens a named Windows mutex to ensure only
// one tray process runs per user session. It retries briefly until retry elapses.
// A collision (ERROR_ALREADY_EXISTS or ERROR_ACCESS_DENIED against an elevated
// tray instance's mutex) returns (noop, false, nil); other OS/UTF-16 errors
// return (noop, false, err).
func AcquireSingleInstance(name string, retry time.Duration) (func(), bool, error) {
	return acquireSingleInstanceWith(name, retry, createMutexFn)
}

func acquireSingleInstanceWith(
	name string,
	retry time.Duration,
	createFn func(*uint16) (uintptr, error),
) (func(), bool, error) {
	noop := func() {}
	if name == "" {
		name = DefaultMutexName
	}
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return noop, false, fmt.Errorf("tray: invalid mutex name: %w", err)
	}

	deadline := time.Now().Add(retry)
	for {
		handle, callErr := createFn(namePtr)
		if handle == 0 {
			if !errors.Is(callErr, windows.ERROR_ACCESS_DENIED) {
				return noop, false, fmt.Errorf("tray: CreateMutexW failed: %w", callErr)
			}
		} else if !errors.Is(callErr, windows.ERROR_ALREADY_EXISTS) {
			return makeMutexReleaser(handle), true, nil
		} else {
			procCloseHandle.Call(handle)
		}
		if retry <= 0 || !time.Now().Before(deadline) {
			return noop, false, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func makeMutexReleaser(handle uintptr) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			if handle != 0 {
				procCloseHandle.Call(handle)
			}
		})
	}
}
