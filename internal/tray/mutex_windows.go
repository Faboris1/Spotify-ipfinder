//go:build windows

package tray

import (
	"context"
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
	return AcquireSingleInstanceContext(context.Background(), name, retry)
}

// AcquireSingleInstanceContext behaves like AcquireSingleInstance while
// allowing ctx cancellation to interrupt the retry loop immediately.
func AcquireSingleInstanceContext(ctx context.Context, name string, retry time.Duration) (func(), bool, error) {
	return acquireSingleInstanceWithCtx(ctx, name, retry, createMutexFn)
}

func acquireSingleInstanceWith(
	name string,
	retry time.Duration,
	createFn func(*uint16) (uintptr, error),
) (func(), bool, error) {
	return acquireSingleInstanceWithCtx(context.Background(), name, retry, createFn)
}

func acquireSingleInstanceWithCtx(
	ctx context.Context,
	name string,
	retry time.Duration,
	createFn func(*uint16) (uintptr, error),
) (func(), bool, error) {
	noop := func() {}
	if ctx == nil {
		ctx = context.Background()
	}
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
		if !waitMutexRetry(ctx) {
			return noop, false, ctx.Err()
		}
	}
}

func waitMutexRetry(ctx context.Context) bool {
	timer := time.NewTimer(50 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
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
