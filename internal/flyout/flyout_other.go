//go:build !windows

package flyout

// EnableDPIAwareness is a no-op on non-Windows platforms.
func EnableDPIAwareness() {}

// Window is a no-op stub on non-Windows platforms.
type Window struct{}

// New returns a no-op Window on non-Windows platforms.
func New(_ uintptr, _ Callbacks) (*Window, error) {
	return &Window{}, nil
}

// Toggle is a no-op on non-Windows platforms.
func (w *Window) Toggle(_, _ int32) {}

// Show is a no-op on non-Windows platforms.
func (w *Window) Show(_, _ int32) {}

// Hide is a no-op on non-Windows platforms.
func (w *Window) Hide() {}

// Refresh is a no-op on non-Windows platforms.
func (w *Window) Refresh() {}

// Close is a no-op on non-Windows platforms.
func (w *Window) Close() {}
