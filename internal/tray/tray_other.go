//go:build !windows

package tray

import (
	"context"
	"errors"
	"time"
)

// ErrUnsupported is returned by tray operations on non-Windows platforms.
var ErrUnsupported = errors.New("tray: supported on Windows only")

// Controller is a no-op stub on non-Windows platforms.
type Controller struct{}

// Notify is a no-op on non-Windows platforms.
func (c *Controller) Notify(_, _ string) {}

// Refresh is a no-op on non-Windows platforms.
func (c *Controller) Refresh() {}

// Stop is a no-op on non-Windows platforms.
func (c *Controller) Stop() {}

// SignalExistingFlyout always returns false on non-Windows platforms.
func SignalExistingFlyout() bool {
	return false
}

// Run returns ErrUnsupported on non-Windows platforms.
func Run(_ context.Context, _ Backend, _ func(*Controller)) error {
	return ErrUnsupported
}

// RunWithOptions returns ErrUnsupported on non-Windows platforms.
func RunWithOptions(_ context.Context, _ Backend, _ RunOptions, _ func(*Controller)) error {
	return ErrUnsupported
}

// MessageBoxConfirm always returns false on non-Windows platforms.
func MessageBoxConfirm(_, _ string) bool {
	return false
}

// MessageBoxError is a no-op on non-Windows platforms.
func MessageBoxError(_, _ string) {}

// OpenTarget returns ErrUnsupported on non-Windows platforms.
func OpenTarget(_ string) error {
	return ErrUnsupported
}

// AcquireSingleInstance returns a no-op releaser, true, and nil on non-Windows platforms.
func AcquireSingleInstance(_ string, _ time.Duration) (func(), bool, error) {
	return func() {}, true, nil
}

// HideConsoleWindow is a no-op on non-Windows platforms.
func HideConsoleWindow() {}

// LaunchTrayDetached returns ErrUnsupported on non-Windows platforms.
func LaunchTrayDetached(_ string, _ []string) error {
	return ErrUnsupported
}
