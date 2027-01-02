//go:build !windows

package tray

import (
	"context"
	"time"
)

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

// AcquireSingleInstanceContext returns a no-op releaser, true, and nil on non-Windows platforms.
func AcquireSingleInstanceContext(_ context.Context, _ string, _ time.Duration) (func(), bool, error) {
	return func() {}, true, nil
}

// HideConsoleWindow is a no-op on non-Windows platforms.
func HideConsoleWindow() {}

// LaunchTrayDetached returns ErrUnsupported on non-Windows platforms.
func LaunchTrayDetached(_ string, _ []string) error {
	return ErrUnsupported
}
