package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

func TestAuditFixesConfig(t *testing.T) {
	high := Config{Watchdog: WatchdogConfig{FailThreshold: 999}}.Normalize()
	if high.Watchdog.FailThreshold != 100 {
		t.Fatalf("FailThreshold = %d; want 100", high.Watchdog.FailThreshold)
	}
	dir := t.TempDir()
	got := resolveDataDir("  "+dir+"  ", false, func() (string, error) { return "", nil })
	if got != filepath.Clean(dir) {
		t.Fatalf("resolveDataDir trimmed = %q; want %q", got, filepath.Clean(dir))
	}
}

func TestResolveDataDirSkipsProtectedInstallDir(t *testing.T) {
	protected := t.TempDir()
	if err := os.WriteFile(filepath.Join(protected, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	setTestFallbackBase(t, local)
	wantFallback := filepath.Join(local, winutil.AppDirName)

	exeFn := func() (string, error) { return protected, nil }
	// Elevated autostart (allowWrites=true) inside protected Program Files dir MUST use fallback.
	if got := resolveDataDirWithProtected("", true, exeFn, protected); got != wantFallback {
		t.Errorf("allowWrites=true in protected dir: got %q; want %q", got, wantFallback)
	}
	// Case-insensitive match on Windows.
	if runtime.GOOS == "windows" {
		upperExe := func() (string, error) { return strings.ToUpper(protected), nil }
		if got := resolveDataDirWithProtected("", true, upperExe, protected); got != wantFallback {
			t.Errorf("case-insensitive protected dir: got %q; want %q", got, wantFallback)
		}
	}
	// Non-elevated run (allowWrites=false) even with config.json in protected dir MUST use fallback.
	if got := resolveDataDirWithProtected("", false, exeFn, protected); got != wantFallback {
		t.Errorf("allowWrites=false in protected dir: got %q; want %q", got, wantFallback)
	}
	// Explicit --data-dir still wins even when running from protected dir.
	explicit := t.TempDir()
	if got := resolveDataDirWithProtected(explicit, true, exeFn, protected); got != explicit {
		t.Errorf("explicit override: got %q; want %q", got, explicit)
	}
	// Portable non-Program-Files dir still works.
	portable := t.TempDir()
	if got := resolveDataDirWithProtected("", true, func() (string, error) { return portable, nil }, protected); got != portable {
		t.Errorf("portable dir: got %q; want %q", got, portable)
	}
}

func TestFallbackDataDirHardeningAndNonEmpty(t *testing.T) {
	// Reject whitespace, UNC (including mixed-slash), control chars, and relative paths.
	for _, bad := range []string{"", "   ", `\\server\share`, `\/server\share`, "C:\\bad\x00dir", "relative/path"} {
		if got := cleanFallbackBase(bad); got != "" {
			t.Errorf("cleanFallbackBase(%q) = %q; want empty", bad, got)
		}
	}
	// Even when both exeDir and fallback env vars fail, resolveDataDir must never return "".
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("APPDATA", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	boom := func() (string, error) { return "", errors.New("exe failed") }
	for _, allow := range []bool{false, true} {
		got := resolveDataDirWithProtected("", allow, boom, "")
		if strings.TrimSpace(got) == "" {
			t.Errorf("allowWrites=%v returned empty data dir", allow)
		}
	}
}

func TestHasDataFilesSkipsSymlink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	realFile := filepath.Join(t.TempDir(), "real.json")
	if err := os.WriteFile(realFile, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.json")
	if err := os.Symlink(realFile, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if hasDataFiles(dir) {
		t.Errorf("hasDataFiles returned true for symlinked config.json")
	}
}

func TestIsValidListURLHardening(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want bool
	}{
		{"https://example.com/list.txt", true},
		{"https://1.1.1.1/list.txt", true},
		{"https://example.com/\u0085bad", false},
		{"https://example.com/\x85bad", false},
		{"https://example.com/\x1bbad", false},
		{"https://127.0.0.1/list.txt", false},
		{"https://10.0.0.1/list.txt", false},
		{"https://172.16.0.1/list.txt", false},
		{"https://192.168.1.1/list.txt", false},
		{"https://169.254.169.254/latest/meta-data", false},
		{"https://0.0.0.0/list.txt", false},
		{"https://[::1]/list.txt", false},
		{"https://[fc00::1]/list.txt", false},
		{"https://[fe80::1]/list.txt", false},
		{"https://[::ffff:127.0.0.1]/list.txt", false},
		{"https://[::ffff:8.8.8.8]/list.txt", true},
		{"http://example.com/list.txt", false},
	}
	for _, tc := range cases {
		if got := isValidListURL(tc.raw); got != tc.want {
			t.Errorf("isValidListURL(%q) = %v; want %v", tc.raw, got, tc.want)
		}
	}
}
