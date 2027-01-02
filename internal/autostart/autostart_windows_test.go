//go:build windows

package autostart

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsPlatformAndKnownFolderProgramFiles(t *testing.T) {
	if !platformSupported() {
		t.Fatal("platformSupported() must be true on Windows")
	}
	sp := schtasksPath()
	if sp == "" || !strings.HasSuffix(strings.ToLower(sp), "schtasks.exe") {
		t.Fatalf("schtasksPath() = %q", sp)
	}
	t.Setenv("ProgramFiles", `Z:\FakeProgramFiles`)
	got := ProtectedExePath()
	if got == "" || strings.HasPrefix(strings.ToLower(got), `z:\fake`) {
		t.Fatalf("ProtectedExePath() trusted env override or empty: %q", got)
	}
	if !strings.HasSuffix(strings.ToLower(got), `\spotify-ipfinder\spotify-ipfinder.exe`) {
		t.Fatalf("ProtectedExePath() unexpected suffix: %q", got)
	}
	if bad := protectedExePathFrom(func() (string, error) { return "", errors.New("fail") }); bad != "" {
		t.Fatalf("protectedExePathFrom(err) = %q; want empty (fail closed)", bad)
	}
	if _, err := defaultRunner(context.Background(), filepath.Join(t.TempDir(), "missing.exe")); err == nil {
		t.Error("expected error from missing exe")
	}
}

func TestWindowsReparsePointRejection(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	realExe := filepath.Join(realDir, "Spotify-ipfinder.exe")
	if err := os.WriteFile(realExe, []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	junc := filepath.Join(base, "junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, realDir).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
	}
	if _, err := validateExePath(filepath.Join(junc, "Spotify-ipfinder.exe")); err == nil {
		t.Error("validateExePath must reject junction ancestor")
	}
	if err := copyFileAtomic(realExe, filepath.Join(junc, "dst.exe")); err == nil {
		t.Error("copyFileAtomic must reject junction destination ancestor")
	}
	if err := copyFileAtomic(filepath.Join(junc, "Spotify-ipfinder.exe"), filepath.Join(base, "dst.exe")); err == nil {
		t.Error("copyFileAtomic must reject junction source ancestor")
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

func lockedTestErr() error {
	return windows.ERROR_SHARING_VIOLATION
}
