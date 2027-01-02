//go:build !windows

package autostart

import (
	"context"
	"errors"
	"testing"
)

func TestUnsupportedOnNonWindows(t *testing.T) {
	t.Parallel()
	if platformSupported() {
		t.Fatal("platformSupported() must be false on non-Windows")
	}
	if schtasksPath() != "" {
		t.Error("schtasksPath() must be empty on non-Windows")
	}
	if _, err := defaultRunner(context.Background(), "schtasks"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("defaultRunner = %v; want ErrUnsupported", err)
	}
	if IsInstalled(context.Background()) {
		t.Error("IsInstalled must be false on non-Windows")
	}
	if ok, err := QueryInstalled(context.Background()); ok || err != nil {
		t.Errorf("QueryInstalled = (%v, %v); want (false, nil)", ok, err)
	}
	if ProtectedExePath() != "" {
		t.Error("ProtectedExePath must be empty on non-Windows")
	}
	if err := InstallElevated(context.Background(), "/bin/app"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("InstallElevated = %v; want ErrUnsupported", err)
	}
	if err := UninstallElevated(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Errorf("UninstallElevated = %v; want ErrUnsupported", err)
	}
	if isLockedFileErr(errors.New("err")) {
		t.Error("isLockedFileErr must be false on non-Windows")
	}
}

func lockedTestErr() error {
	return errors.New("not locked on non-windows")
}
