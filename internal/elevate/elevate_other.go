//go:build !windows

package elevate

import (
	"context"
	"errors"
	"os"
	"time"
)

// IsAdmin reports whether the current process is running as root.
func IsAdmin() bool {
	return os.Geteuid() == 0
}

// RelaunchElevated is only supported on Windows.
func RelaunchElevated() error {
	return errors.New("UAC elevation is only supported on Windows")
}

// RelaunchElevatedWithArgs is only supported on Windows.
func RelaunchElevatedWithArgs(_ []string) error {
	return errors.New("UAC elevation is only supported on Windows")
}

// RunElevatedWait is only supported on Windows.
func RunElevatedWait(_ []string, _ time.Duration) (int, error) {
	return -1, errors.New("UAC elevation is only supported on Windows")
}

// RunElevatedWaitCtx is only supported on Windows.
func RunElevatedWaitCtx(_ context.Context, _ []string, _ time.Duration) (int, error) {
	return -1, errors.New("UAC elevation is only supported on Windows")
}
