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

	if err := Run(context.Background(), nil, nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Run err = %v, want ErrUnsupported", err)
	}
	if MessageBoxConfirm("t", "m") {
		t.Fatal("MessageBoxConfirm should return false on non-Windows")
	}
	if err := OpenTarget("https://example.com"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("OpenTarget err = %v, want ErrUnsupported", err)
	}
	release, ok := AcquireSingleInstance("", time.Millisecond)
	if !ok {
		t.Fatal("AcquireSingleInstance should return true on non-Windows")
	}
	release()

	HideConsoleWindow()
	if err := LaunchTrayDetached("bin", nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("LaunchTrayDetached err = %v, want ErrUnsupported", err)
	}
}
