//go:build !windows

package tray

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestOtherStubs(t *testing.T) {
	var c Controller
	c.Notify("title", "msg")
	c.Refresh()
	c.Stop()

	if SignalExistingFlyout() {
		t.Fatal("SignalExistingFlyout should return false on non-Windows")
	}
	if err := RunWithOptions(context.Background(), nil, RunOptions{OpenOnStart: true}, nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("RunWithOptions err = %v, want ErrUnsupported", err)
	}
	if MessageBoxConfirm("t", "m") {
		t.Fatal("MessageBoxConfirm should return false on non-Windows")
	}
	MessageBoxError("t", "m")
	if err := OpenTarget("https://example.com"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("OpenTarget err = %v, want ErrUnsupported", err)
	}
	release, ok, err := AcquireSingleInstance("", time.Millisecond)
	if !ok || err != nil {
		t.Fatalf("AcquireSingleInstance = (%v, %v), want (true, nil)", ok, err)
	}
	release()

	releaseCtx, okCtx, errCtx := AcquireSingleInstanceContext(context.Background(), "", time.Millisecond)
	if !okCtx || errCtx != nil {
		t.Fatalf("AcquireSingleInstanceContext = (%v, %v), want (true, nil)", okCtx, errCtx)
	}
	releaseCtx()

	HideConsoleWindow()
	if err := LaunchTrayDetached("bin", nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("LaunchTrayDetached err = %v, want ErrUnsupported", err)
	}
}
