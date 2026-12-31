//go:build windows

package spotify

import (
	"context"
	"errors"
	"os"
	"os/exec"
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
	if _, ok := registryExecutablePathFrom(syscall.HKEY_LOCAL_MACHINE); ok {
		t.Skip("a real HKLM Spotify App Paths entry takes priority over APPDATA")
	}
	if _, ok := registryExecutablePathFrom(syscall.HKEY_CURRENT_USER); ok {
		t.Skip("a real HKCU Spotify App Paths entry takes priority over APPDATA")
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
	for _, root := range []syscall.Handle{syscall.HKEY_LOCAL_MACHINE, syscall.HKEY_CURRENT_USER} {
		if path, ok := registryExecutablePathFrom(root); ok && strings.TrimSpace(path) == "" {
			t.Fatal("registryExecutablePathFrom returned empty path with ok=true")
		}
	}
}

func TestDefaultRunCmd_HiddenTaskkill(t *testing.T) {
	t.Parallel()
	tk := taskkillPathFromDir(systemDir())
	err := defaultRunCmd(context.Background(), tk, "/F", "/IM", "definitely-not-running-xyz.exe")
	if err == nil {
		t.Fatal("expected non-zero exit for missing process")
	}
}

func TestValidateSpotifyExePath_RejectsJunction(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWriteRegular(t, filepath.Join(realDir, spotifyExeName))
	junc := filepath.Join(base, "junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, realDir).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
	}
	if _, ok := validateSpotifyExePath(filepath.Join(junc, spotifyExeName), os.Lstat); ok {
		t.Fatal("validateSpotifyExePath must reject junction ancestor")
	}
}

func TestDefaultLaunchFunc(t *testing.T) {
	prev := isAdminFn
	t.Cleanup(func() { isAdminFn = prev })
	isAdminFn = func() bool { return false }

	whoami := filepath.Join(systemDir(), "whoami.exe")
	if err := defaultLaunchFunc(whoami); err != nil {
		t.Fatalf("defaultLaunchFunc(%s): %v", whoami, err)
	}
	if err := defaultLaunchFunc(filepath.Join(t.TempDir(), "missing.exe")); err == nil {
		t.Fatal("expected error launching missing exe")
	}
}

func TestLaunchDeElevatedWith(t *testing.T) {
	t.Parallel()
	var closed []uintptr
	makeOK := func() deElevateOps {
		closed = nil
		return deElevateOps{
			getShellWindow:  func() uintptr { return 10 },
			getWindowPID:    func(uintptr) uint32 { return 20 },
			verifyShellProc: func(uint32) error { return nil },
			openProcess:     func(uint32) (uintptr, error) { return 30, nil },
			openToken:       func(uintptr) (uintptr, error) { return 40, nil },
			isTokenElevated: func(uintptr) (bool, error) { return false, nil },
			dupToken:        func(uintptr) (uintptr, error) { return 50, nil },
			createProcess:   func(uintptr, string) error { return nil },
			closeHandle:     func(h uintptr) { closed = append(closed, h) },
		}
	}
	if err := launchDeElevatedWith(makeOK(), `C:\Spotify\Spotify.exe`); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(closed) != 3 {
		t.Fatalf("expected 3 handles closed, got %v", closed)
	}

	// Failure cases never fall back.
	cases := []struct {
		name string
		mod  func(*deElevateOps)
	}{
		{"no shell window", func(o *deElevateOps) { o.getShellWindow = func() uintptr { return 0 } }},
		{"no pid", func(o *deElevateOps) { o.getWindowPID = func(uintptr) uint32 { return 0 } }},
		{"non-explorer shell", func(o *deElevateOps) { o.verifyShellProc = func(uint32) error { return errors.New("not explorer") } }},
		{"openProcess fail", func(o *deElevateOps) { o.openProcess = func(uint32) (uintptr, error) { return 0, errors.New("op") } }},
		{"openToken fail", func(o *deElevateOps) { o.openToken = func(uintptr) (uintptr, error) { return 0, errors.New("ot") } }},
		{"token elevation query fail", func(o *deElevateOps) {
			o.isTokenElevated = func(uintptr) (bool, error) { return false, errors.New("elev err") }
		}},
		{"shell token is elevated", func(o *deElevateOps) { o.isTokenElevated = func(uintptr) (bool, error) { return true, nil } }},
		{"dupToken fail", func(o *deElevateOps) { o.dupToken = func(uintptr) (uintptr, error) { return 0, errors.New("dt") } }},
		{"createProcess fail", func(o *deElevateOps) { o.createProcess = func(uintptr, string) error { return errors.New("cp") } }},
	}
	for _, tc := range cases {
		o := makeOK()
		tc.mod(&o)
		if err := launchDeElevatedWith(o, `C:\Spotify\Spotify.exe`); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
}

func TestSystemDirAndNonZeroErr(t *testing.T) {
	t.Parallel()
	if sd := systemDir(); sd == "" || !strings.Contains(strings.ToLower(sd), "system32") {
		t.Fatalf("systemDir = %q", sd)
	}
	if err := nonZeroErr(syscall.Errno(0), "fallback"); err == nil || err.Error() != "fallback" {
		t.Fatalf("nonZeroErr(0) = %v", err)
	}
	if err := nonZeroErr(errors.New("real"), "fallback"); err == nil || err.Error() != "real" {
		t.Fatalf("nonZeroErr(real) = %v", err)
	}
}

func TestDeElevateWin32Helpers_SafeChecks(t *testing.T) {
	t.Parallel()
	// Invalid handles fail cleanly.
	if _, err := openProcessLimited(0); err == nil {
		t.Error("expected openProcessLimited(0) error")
	}
	if _, err := openProcessTokenDuplicate(0); err == nil {
		t.Error("expected openProcessTokenDuplicate(0) error")
	}
	if _, err := duplicatePrimaryToken(0); err == nil {
		t.Error("expected duplicatePrimaryToken(0) error")
	}
	if err := createProcessWithToken(0, "bad\x00exe"); err == nil {
		t.Error("expected NUL error in createProcessWithToken")
	}
	if err := createProcessWithToken(0, `C:\nonexistent\Spotify.exe`); err == nil {
		t.Error("expected invalid-token error in createProcessWithToken")
	}
	// Open and duplicate our own process token (no process spawned).
	hProc, err := openProcessLimited(uint32(os.Getpid()))
	if err != nil {
		t.Fatalf("openProcessLimited(self): %v", err)
	}
	defer defaultDeElevateOps.closeHandle(hProc)

	tok, err := openProcessTokenDuplicate(hProc)
	if err != nil {
		t.Fatalf("openProcessTokenDuplicate(self): %v", err)
	}
	defer defaultDeElevateOps.closeHandle(tok)

	primary, err := duplicatePrimaryToken(tok)
	if err != nil {
		t.Fatalf("duplicatePrimaryToken(self): %v", err)
	}
	defaultDeElevateOps.closeHandle(primary)

	// Verify tokenIsElevated on real process token and invalid handle.
	elev, err := tokenIsElevated(tok)
	if err != nil {
		t.Fatalf("tokenIsElevated(self): %v", err)
	}
	if elev != isAdminFn() {
		t.Errorf("tokenIsElevated(self) = %v; want %v", elev, isAdminFn())
	}
	if _, err := tokenIsElevated(0); err == nil {
		t.Error("expected tokenIsElevated(0) error")
	}
	if err := ensureNonElevatedToken(nil, 0); err == nil {
		t.Error("expected ensureNonElevatedToken(nil) error")
	}

	// Verify verifyExplorerProcess rejects our own test binary PID.
	if err := verifyExplorerProcess(uint32(os.Getpid())); err == nil {
		t.Error("verifyExplorerProcess(self) must reject test binary")
	}
	if hwnd := defaultDeElevateOps.getShellWindow(); hwnd != 0 {
		if pid := defaultDeElevateOps.getWindowPID(hwnd); pid != 0 {
			_ = verifyExplorerProcess(pid)
		}
	}

	// Verify session helpers and canceled defaultStopFunc without spawning taskkill.
	sid, ok := currentSessionID()
	if !ok || sid < 0 {
		t.Fatalf("currentSessionID = (%d, %v)", sid, ok)
	}
	if !sameSession(uint32(os.Getpid()), sid, true) {
		t.Error("sameSession(self) must be true")
	}
	if sameSession(uint32(os.Getpid()), sid+999, true) {
		t.Error("sameSession(other session) must be false")
	}
	if !sameSession(0, 0, false) {
		t.Error("sameSession(hasMySession=false) must be true")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := defaultStopFunc(canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("defaultStopFunc(canceled) = %v; want context.Canceled", err)
	}
	_, _ = FindExecutable()
}

func TestFindExecutableAndTaskkillSmoke(t *testing.T) {
	t.Parallel()
	if got := taskkillPathFromDir(systemDir()); !strings.HasSuffix(strings.ToLower(got), "taskkill.exe") {
		t.Fatalf("taskkillPathFromDir = %q", got)
	}
	if _, ok := findExecutableIn(t.TempDir(), t.TempDir(), os.Lstat); ok {
		t.Fatal("expected false in empty temp dirs")
	}
}
