//go:build windows

package spotify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestIsRunning_Smoke(t *testing.T) {
	t.Parallel()
	first := IsRunning()
	second := IsRunning()
	if first != second {
		t.Logf("IsRunning changed between consecutive calls: %v -> %v", first, second)
	}
}

func TestFindExecutable_UsesEnv(t *testing.T) {
	if IsRunning() {
		t.Skip("a real Spotify process takes priority over APPDATA")
	}
	if _, ok := registryExecutablePath(); ok {
		t.Skip("a real Spotify App Paths registry entry takes priority over APPDATA")
	}
	appData := t.TempDir()
	localAppData := t.TempDir()
	t.Setenv("APPDATA", appData)
	t.Setenv("LOCALAPPDATA", localAppData)

	want := filepath.Join(appData, "Spotify", spotifyExeName)
	mustWriteRegular(t, want)

	got, ok := FindExecutable()
	if !ok || got != want {
		t.Fatalf("FindExecutable() = (%q, %v); want (%q, true)", got, ok, want)
	}
}

func TestRestart_CanceledContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Restart(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Restart(canceled) = %v; want context.Canceled", err)
	}
}

func TestFindProcessIDAndImagePath_CurrentProcess(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pid, ok := findProcessID(strings.ToUpper(filepath.Base(exe)))
	if !ok || pid == 0 {
		t.Fatalf("findProcessID(%q) = (%d, %v)", filepath.Base(exe), pid, ok)
	}
	path, ok := processImagePath(uint32(os.Getpid()))
	if !ok || !strings.EqualFold(path, exe) {
		t.Fatalf("processImagePath(self) = (%q, %v); want %q", path, ok, exe)
	}
	if _, ok := findProcessID("definitely-not-running-xyz.exe"); ok {
		t.Fatal("unexpected process found")
	}
	if _, ok := processImagePath(0); ok {
		t.Fatal("processImagePath(0) must fail")
	}
	if _, ok := processImagePath(0xFFFFFFF0); ok {
		t.Fatal("processImagePath(invalid pid) must fail")
	}
}

func TestRunningExecutablePath_Smoke(t *testing.T) {
	t.Parallel()
	path, ok := runningExecutablePath()
	if ok && !strings.HasSuffix(strings.ToLower(path), "spotify.exe") {
		t.Fatalf("runningExecutablePath() = %q", path)
	}
}

func TestReadRegistryString(t *testing.T) {
	t.Parallel()
	const envKey = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	got, ok := readRegistryString(syscall.HKEY_LOCAL_MACHINE, envKey, "Path")
	if !ok || got == "" {
		t.Fatalf("readRegistryString(Path) = (%q, %v)", got, ok)
	}
	if _, ok := readRegistryString(syscall.HKEY_LOCAL_MACHINE, envKey, "NoSuchValue-xyz"); ok {
		t.Error("missing value must fail")
	}
	if _, ok := readRegistryString(syscall.HKEY_LOCAL_MACHINE, `Software\NoSuchKey-xyz`, ""); ok {
		t.Error("missing key must fail")
	}
	if _, ok := readRegistryString(syscall.HKEY_LOCAL_MACHINE, "bad\x00key", ""); ok {
		t.Error("NUL in key must fail")
	}
	if _, ok := readRegistryString(syscall.HKEY_LOCAL_MACHINE, envKey, "bad\x00name"); ok {
		t.Error("NUL in value name must fail")
	}
	// Default value of a key without one reports failure.
	if _, ok := readRegistryString(syscall.HKEY_LOCAL_MACHINE, envKey, ""); ok {
		t.Log("environment key unexpectedly has a default value")
	}
}

func TestRegistryExecutablePath_Smoke(t *testing.T) {
	t.Parallel()
	if path, ok := registryExecutablePath(); ok && strings.TrimSpace(path) == "" {
		t.Fatal("registryExecutablePath returned empty path with ok=true")
	}
}

func TestDefaultRunCmd_HiddenTaskkill(t *testing.T) {
	t.Parallel()
	tk := taskkillPath(os.Getenv("SystemRoot"))
	err := defaultRunCmd(context.Background(), tk, "/F", "/IM", "definitely-not-running-xyz.exe")
	if err == nil {
		t.Fatal("expected non-zero exit for missing process")
	}
}

func TestDefaultLaunchFunc(t *testing.T) {
	t.Parallel()
	whoami := filepath.Join(os.Getenv("SystemRoot"), "System32", "whoami.exe")
	if err := defaultLaunchFunc(whoami); err != nil {
		t.Fatalf("defaultLaunchFunc(%s): %v", whoami, err)
	}
	if err := defaultLaunchFunc(filepath.Join(t.TempDir(), "missing.exe")); err == nil {
		t.Fatal("expected error launching missing exe")
	}
}
