//go:build windows

package tray

import (
	"fmt"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const errorAlreadyExists = 183

// AcquireSingleInstance creates or opens a named Windows mutex to ensure only
// one tray process runs per user session. It retries briefly until retry elapses.
// A collision (ERROR_ALREADY_EXISTS) returns (noop, false, nil); OS/UTF-16 errors
// return (noop, false, err).
func AcquireSingleInstance(name string, retry time.Duration) (func(), bool, error) {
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
		// Pass bInitialOwner = 0 so releasing does not depend on OS thread affinity.
		handle, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(namePtr)))
		if handle == 0 {
			return noop, false, fmt.Errorf("tray: CreateMutexW failed: %w", callErr)
		}
		if callErr != syscall.Errno(errorAlreadyExists) {
			return makeMutexReleaser(handle), true, nil
		}
		procCloseHandle.Call(handle)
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
