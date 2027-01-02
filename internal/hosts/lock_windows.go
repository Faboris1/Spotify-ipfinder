//go:build windows

package hosts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"
)

const (
	hostsLockTimeoutMillis = 15_000
	waitAbandoned          = uint32(0x00000080)
)

func hostsMutexName(hostsPath string) string {
	abs, err := filepath.Abs(hostsPath)
	if err != nil {
		abs = hostsPath
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(abs))))
	return `Local\Spotify-ipfinder-hosts-` + hex.EncodeToString(sum[:8])
}

func withHostsLock(hostsPath string, fn func() error) error {
	namePtr, err := windows.UTF16PtrFromString(hostsMutexName(hostsPath))
	if err != nil {
		return fmt.Errorf("encode hosts lock name: %w", err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	h, err := windows.CreateMutex(nil, false, namePtr)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return fmt.Errorf("create hosts lock: %w", err)
	}
	defer func() { _ = windows.CloseHandle(h) }()

	event, err := windows.WaitForSingleObject(h, hostsLockTimeoutMillis)
	if err != nil {
		return fmt.Errorf("wait for hosts lock: %w", err)
	}
	if event != windows.WAIT_OBJECT_0 && event != waitAbandoned {
		return fmt.Errorf("acquire hosts lock: wait status %#x", event)
	}
	defer func() { _ = windows.ReleaseMutex(h) }()
	return fn()
}
