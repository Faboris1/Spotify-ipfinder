//go:build windows

package tray

import (
	"syscall"
	"time"
)

const errorAlreadyExists = 183

// AcquireSingleInstance creates or opens a named Windows mutex to ensure only
// one tray process runs per user session. It retries briefly until retry elapses.
func AcquireSingleInstance(name string, retry time.Duration) (func(), bool) {
	if name == "" {
		name = DefaultMutexName
	}
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return func() {}, false
	}

	deadline := time.Now().Add(retry)
	for {
		handle, _, callErr := procCreateMutexW.Call(0, 1, uintptr(unsafePointer(namePtr)))
		if handle == 0 {
			return func() {}, false
		}
		if callErr != syscall.Errno(errorAlreadyExists) {
			return makeMutexReleaser(handle), true
		}
		procCloseHandle.Call(handle)
		if retry <= 0 || !time.Now().Before(deadline) {
			return func() {}, false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func makeMutexReleaser(handle uintptr) func() {
	released := false
	return func() {
		if released || handle == 0 {
			return
		}
		released = true
		procReleaseMutex.Call(handle)
		procCloseHandle.Call(handle)
	}
}
