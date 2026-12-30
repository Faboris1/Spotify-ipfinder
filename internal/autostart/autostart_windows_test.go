//go:build windows

package autostart

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsPlatformAndHelpers(t *testing.T) {
	if !platformSupported() {
		t.Fatal("platformSupported() must be true on Windows")
	}
	sp := schtasksPath()
	if sp == "" || !strings.HasSuffix(strings.ToLower(sp), "schtasks.exe") {
		t.Fatalf("schtasksPath() = %q", sp)
	}
	t.Setenv("ProgramFiles", `D:\PF`)
	if got := ProtectedExePath(); got != filepath.Join(`D:\PF`, "Spotify-ipfinder", "Spotify-ipfinder.exe") {
		t.Fatalf("ProtectedExePath() = %q", got)
	}
	t.Setenv("ProgramFiles", "")
	if got := ProtectedExePath(); got != filepath.Join(`C:\Program Files`, "Spotify-ipfinder", "Spotify-ipfinder.exe") {
		t.Fatalf("ProtectedExePath() fallback = %q", got)
	}
	// CP866 encoding of "Ошибка"
	cp866 := []byte{0x8E, 0xE8, 0xA8, 0xA1, 0xAA, 0xA0}
	if got := decodeWithCodePage(866, cp866); got != "Ошибка" {
		t.Errorf("decodeWithCodePage(866) = %q; want Ошибка", got)
	}
	if got := decodeOEM(nil); got != "" {
		t.Errorf("decodeOEM(nil) = %q", got)
	}
	if got := decodeOEM([]byte("ok")); got != "ok" {
		t.Errorf("decodeOEM(ok) = %q", got)
	}
	if got := decodeWithCodePage(866, nil); got != "" {
		t.Errorf("decodeWithCodePage(866, nil) = %q", got)
	}
	if got := decodeWithCodePage(0xFFFF, []byte{0xFF}); got == "" {
		t.Error("expected fallback string for invalid code page")
	}
	if dir, ok := callGetSystemDirectoryW(); !ok || dir == "" {
		t.Fatalf("callGetSystemDirectoryW = (%q, %v)", dir, ok)
	}
	if _, err := defaultRunner(context.Background(), filepath.Join(t.TempDir(), "missing.exe")); err == nil {
		t.Error("expected error from missing exe")
	}
}

func TestWindowsManager_Entrypoints(t *testing.T) {
	t.Parallel()
	src := writeTempExe(t, "sp.exe")
	target := filepath.Join(t.TempDir(), "Spotify-ipfinder.exe")
	m := &Manager{
		IsAdmin:       func() bool { return true },
		InstallTarget: target,
		Runner:        func(context.Context, string, ...string) ([]byte, error) { return []byte("OK"), nil },
	}
	if !m.IsInstalled(context.Background()) {
		t.Error("expected IsInstalled true")
	}
	if ok, err := m.QueryInstalled(context.Background()); err != nil || !ok {
		t.Errorf("QueryInstalled = (%v, %v)", ok, err)
	}
	if err := m.InstallElevated(context.Background(), src); err != nil {
		t.Errorf("InstallElevated: %v", err)
	}
	if err := m.UninstallElevated(context.Background()); err != nil {
		t.Errorf("UninstallElevated: %v", err)
	}
	_, _ = QueryInstalled(context.Background())
	_ = IsInstalled(context.Background())
}
