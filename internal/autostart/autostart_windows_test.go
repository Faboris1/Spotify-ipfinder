//go:build windows

package autostart

import (
	"context"
	"path/filepath"
	"testing"
)

func TestWindowsPlatformAndHelpers(t *testing.T) {
	t.Parallel()
	if !platformSupported() {
		t.Fatal("platformSupported() must be true on Windows")
	}
	if schtasksPath() == "" {
		t.Fatal("schtasksPath() must not be empty")
	}
	// CP866 encoding of "Ошибка"
	cp866 := []byte{0x8E, 0xE8, 0xA8, 0xA1, 0xAA, 0xA0}
	if got := decodeWithCodePage(866, cp866); got != "Ошибка" {
		t.Errorf("decodeWithCodePage(866) = %q; want Ошибка", got)
	}
	if got := decodeOEM(nil); got != "" {
		t.Errorf("decodeOEM(nil) = %q", got)
	}
	if _, err := defaultRunner(context.Background(), filepath.Join(t.TempDir(), "missing.exe")); err == nil {
		t.Error("expected error from missing exe")
	}
}

func TestWindowsManager_Entrypoints(t *testing.T) {
	t.Parallel()
	m := &Manager{
		IsAdmin: func() bool { return true },
		Runner:  func(context.Context, string, ...string) ([]byte, error) { return []byte("OK"), nil },
	}
	if !m.IsInstalled(context.Background()) {
		t.Error("expected IsInstalled true")
	}
	if err := m.InstallElevated(context.Background(), `C:\App\sp.exe`); err != nil {
		t.Errorf("InstallElevated: %v", err)
	}
	if err := m.UninstallElevated(context.Background()); err != nil {
		t.Errorf("UninstallElevated: %v", err)
	}
	// Package-level smoke check against a definitely-absent task is not possible
	// without risking touching a real task; call IsInstalled only (read-only).
	_ = IsInstalled(context.Background())
}
