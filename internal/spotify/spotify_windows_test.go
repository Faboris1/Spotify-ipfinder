//go:build windows

package spotify

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
	"golang.org/x/sys/windows"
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
	if _, ok := registryExecutablePathFrom(windows.HKEY_LOCAL_MACHINE); ok {
		t.Skip("a real HKLM Spotify App Paths entry takes priority over APPDATA")
	}
	if _, ok := registryExecutablePathFrom(windows.HKEY_CURRENT_USER); ok {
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
	got, ok := readRegistryString(windows.HKEY_LOCAL_MACHINE, envKey, "Path")
	if !ok || got == "" {
		t.Fatalf("readRegistryString(Path) = (%q, %v)", got, ok)
	}
	if _, ok := readRegistryString(windows.HKEY_LOCAL_MACHINE, envKey, "NoSuchValue-xyz"); ok {
		t.Error("missing value must fail")
	}
	if _, ok := readRegistryString(windows.HKEY_LOCAL_MACHINE, `Software\NoSuchKey-xyz`, ""); ok {
		t.Error("missing key must fail")
	}
	if _, ok := readRegistryString(windows.HKEY_LOCAL_MACHINE, "bad\x00key", ""); ok {
		t.Error("NUL in key must fail")
	}
	if _, ok := readRegistryString(windows.HKEY_LOCAL_MACHINE, envKey, "bad\x00name"); ok {
		t.Error("NUL in value name must fail")
	}
	if _, ok := readRegistryString(windows.HKEY_LOCAL_MACHINE, envKey, ""); ok {
		t.Log("environment key unexpectedly has a default value")
	}
}

func TestRegistryExecutablePath_Smoke(t *testing.T) {
	t.Parallel()
	for _, root := range []windows.Handle{windows.HKEY_LOCAL_MACHINE, windows.HKEY_CURRENT_USER} {
		if path, ok := registryExecutablePathFrom(root); ok && strings.TrimSpace(path) == "" {
			t.Fatal("registryExecutablePathFrom returned empty path with ok=true")
		}
	}
}

func TestDefaultRunCmd_HiddenTaskkill(t *testing.T) {
	t.Parallel()
	tk := taskkillPathFromDir(winutil.EffectiveSystemDir())
	err := defaultRunCmd(context.Background(), tk, "/F", "/IM", "definitely-not-running-xyz.exe")
	if err == nil {
		t.Fatal("expected non-zero exit for missing process")
	}
}

func TestValidateSpotifyExePath_JunctionAndAppExecLink(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	regExe := filepath.Join(realDir, spotifyExeName)
	mustWriteRegular(t, regExe)
	if isAppExecLink(regExe) {
		t.Fatal("regular file must not be detected as AppExecLink")
	}
	if _, ok := readAppExecLinkAUMID(regExe); ok {
		t.Fatal("regular file must not yield an AppExecLink AUMID")
	}
	if isAppExecLink("bad\x00path") || isAppExecLink(filepath.Join(base, "missing.exe")) {
		t.Fatal("invalid/missing paths must not be detected as AppExecLink")
	}
	if _, ok := readAppExecLinkAUMID("bad\x00path"); ok {
		t.Fatal("NUL path must fail readAppExecLinkAUMID")
	}

	junc := filepath.Join(base, "junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, realDir).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
	}
	if _, ok := validateSpotifyExePath(filepath.Join(junc, spotifyExeName), os.Lstat); ok {
		t.Fatal("validateSpotifyExePath must reject junction ancestor")
	}

	// Junction named Spotify.exe under WindowsApps must still be rejected by real isAppExecLink.
	local := t.TempDir()
	winApps := filepath.Join(local, "Microsoft", "WindowsApps")
	if err := os.MkdirAll(winApps, 0o700); err != nil {
		t.Fatal(err)
	}
	juncExe := filepath.Join(winApps, spotifyExeName)
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", juncExe, realDir).CombinedOutput(); err == nil {
		if _, ok := validateSpotifyExePathIn(juncExe, local, os.Lstat, isAppExecLink); ok {
			t.Fatal("junction inside WindowsApps must be rejected by real isAppExecLink")
		}
		// Simulated AppExecLink reparse point inside WindowsApps is accepted.
		if got, ok := validateSpotifyExePathIn(juncExe, local, os.Lstat, func(p string) bool { return p == juncExe }); !ok || got != juncExe {
			t.Fatalf("allowed Store AppExecLink = (%q, %v); want (%q, true)", got, ok, juncExe)
		}
	} else {
		t.Logf("skip WindowsApps junction check: %v (%s)", err, string(out))
	}
}

func TestDefaultLaunchFunc_ElevatedNonElevatedAndStore(t *testing.T) {
	prevAdmin := isAdminFn
	prevDeElev := launchDeElevatedFn
	prevAlias := isAppExecLinkFn
	prevAUMID := readStoreAUMIDFn
	prevWinDir := windowsDirFn
	t.Cleanup(func() {
		isAdminFn = prevAdmin
		launchDeElevatedFn = prevDeElev
		isAppExecLinkFn = prevAlias
		readStoreAUMIDFn = prevAUMID
		windowsDirFn = prevWinDir
	})

	// Non-elevated desktop launch sets CWD and succeeds for valid binary.
	isAdminFn = func() bool { return false }
	isAppExecLinkFn = func(string) bool { return false }
	whoami := filepath.Join(winutil.EffectiveSystemDir(), "whoami.exe")
	if err := defaultLaunchFunc(whoami); err != nil {
		t.Fatalf("defaultLaunchFunc(%s): %v", whoami, err)
	}
	if err := defaultLaunchFunc(filepath.Join(t.TempDir(), "missing.exe")); err == nil {
		t.Fatal("expected error launching missing exe")
	}

	// Elevated desktop launch delegates to winutil.LaunchDeElevated with exe dir as CWD.
	isAdminFn = func() bool { return true }
	var gotExe, gotCwd string
	var gotArgs []string
	launchDeElevatedFn = func(exe string, args []string, cwd string) error {
		gotExe, gotArgs, gotCwd = exe, args, cwd
		return nil
	}
	if err := defaultLaunchFunc(`C:\Users\u\AppData\Roaming\Spotify\Spotify.exe`); err != nil {
		t.Fatalf("elevated desktop defaultLaunchFunc: %v", err)
	}
	if gotExe != `C:\Users\u\AppData\Roaming\Spotify\Spotify.exe` || len(gotArgs) != 0 || gotCwd != `C:\Users\u\AppData\Roaming\Spotify` {
		t.Fatalf("elevated desktop launch args: exe=%q args=%v cwd=%q", gotExe, gotArgs, gotCwd)
	}

	// Elevated Store alias launches via Explorer with shell:AppsFolder\<AUMID>.
	isAppExecLinkFn = func(string) bool { return true }
	windowsDirFn = func() (string, error) { return `C:\Windows`, nil }
	readStoreAUMIDFn = func(string) (string, bool) { return "SpotifyAB.SpotifyMusic_zpdnekdrzrea0!Spotify", true }
	const aliasPath = `C:\Users\u\AppData\Local\Microsoft\WindowsApps\Spotify.exe`
	if err := defaultLaunchFunc(aliasPath); err != nil {
		t.Fatalf("elevated Store defaultLaunchFunc: %v", err)
	}
	if gotExe != `C:\Windows\explorer.exe` || gotCwd != `C:\Windows` || len(gotArgs) != 1 || gotArgs[0] != `shell:AppsFolder\SpotifyAB.SpotifyMusic_zpdnekdrzrea0!Spotify` {
		t.Fatalf("elevated Store launch args: exe=%q args=%v cwd=%q", gotExe, gotArgs, gotCwd)
	}

	// Elevated Store alias falls back to aliasPath when AUMID cannot be read.
	readStoreAUMIDFn = func(string) (string, bool) { return "", false }
	if err := defaultLaunchFunc(aliasPath); err != nil {
		t.Fatalf("elevated Store fallback defaultLaunchFunc: %v", err)
	}
	if len(gotArgs) != 1 || gotArgs[0] != aliasPath {
		t.Fatalf("expected fallback alias arg, got %v", gotArgs)
	}

	// Failure resolving WindowsDir (both err!=nil and empty with err==nil) fails closed without %!w(<nil>).
	windowsDirFn = func() (string, error) { return "", errors.New("windir fail") }
	if err := defaultLaunchFunc(aliasPath); err == nil {
		t.Fatal("expected error when windowsDirFn fails")
	}
	windowsDirFn = func() (string, error) { return "   ", nil }
	if err := defaultLaunchFunc(aliasPath); err == nil || strings.Contains(err.Error(), "%!w(") {
		t.Fatalf("empty windowsDirFn err = %v; must fail cleanly without %%!w", err)
	}
	// WindowsApps direct executable fails closed when no alias is present.
	isAppExecLinkFn = func(string) bool { return false }
	if err := defaultLaunchFunc(`C:\Program Files\WindowsApps\SpotifyAB.SpotifyMusic_1.0\Spotify.exe`); err == nil {
		t.Fatal("expected error for direct WindowsApps executable launch")
	}
}

func TestSessionAndSystemDirHelpers(t *testing.T) {
	t.Parallel()
	if sd := winutil.EffectiveSystemDir(); sd == "" || !strings.Contains(strings.ToLower(sd), "system32") {
		t.Fatalf("EffectiveSystemDir = %q", sd)
	}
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
	if got := taskkillPathFromDir(winutil.EffectiveSystemDir()); !strings.HasSuffix(strings.ToLower(got), "taskkill.exe") {
		t.Fatalf("taskkillPathFromDir = %q", got)
	}
	if _, ok := findExecutableIn(t.TempDir(), t.TempDir(), os.Lstat); ok {
		t.Fatal("expected false in empty temp dirs")
	}
	_, _ = FindExecutable()
}
