package spotify

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

func TestFindExecutableFrom(t *testing.T) {
	t.Parallel()

	t.Run("source order wins", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		first := filepath.Join(dir, "hklm", spotifyExeName)
		second := filepath.Join(dir, "hkcu", spotifyExeName)
		mustWriteRegular(t, first)
		mustWriteRegular(t, second)

		sources := []pathSource{
			func() (string, bool) { return first, true },
			func() (string, bool) { return second, true },
		}
		if got, ok := findExecutableFrom(sources, os.Lstat); !ok || got != first {
			t.Fatalf("got (%q, %v); want %q", got, ok, first)
		}
	})

	t.Run("skips nil, failing, invalid, missing and directory sources", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		reg := filepath.Join(dir, spotifyExeName)
		mustWriteRegular(t, reg)
		if err := os.MkdirAll(filepath.Join(dir, "dirsrc.exe"), 0755); err != nil {
			t.Fatal(err)
		}
		notExe := filepath.Join(dir, "spotify.bat")
		mustWriteRegular(t, notExe)
		wrongNameExe := filepath.Join(dir, "evil.exe")
		mustWriteRegular(t, wrongNameExe)

		sources := []pathSource{
			nil,
			func() (string, bool) { return "", false },
			func() (string, bool) { return `  ""  `, true },
			func() (string, bool) { return `\\evil-server\share\Spotify.exe`, true },
			func() (string, bool) { return `relative\Spotify.exe`, true },
			func() (string, bool) { return notExe, true },
			func() (string, bool) { return wrongNameExe, true },
			func() (string, bool) { return filepath.Join(dir, "missing.exe"), true },
			func() (string, bool) { return filepath.Join(dir, "dirsrc.exe"), true },
			func() (string, bool) { return `"` + reg + `"`, true },
		}
		if got, ok := findExecutableFrom(sources, os.Lstat); !ok || got != reg {
			t.Fatalf("got (%q, %v); want %q", got, ok, reg)
		}
		if got, ok := findExecutableFrom(nil, os.Lstat); ok || got != "" {
			t.Fatalf("got (%q, %v); want none", got, ok)
		}
	})
}

func TestResolveSystemDir(t *testing.T) {
	t.Parallel()
	if got := winutil.ResolveSystemDir(func() (string, error) { return `E:\Win\System32`, nil }, `D:\Other`); got != `E:\Win\System32` {
		t.Fatalf("got %q", got)
	}
	if got := winutil.ResolveSystemDir(func() (string, error) { return "", os.ErrNotExist }, `D:\Win`); got != `D:\Win\System32` {
		t.Fatalf("fallback got %q", got)
	}
	if got := winutil.ResolveSystemDir(func() (string, error) { return "", os.ErrNotExist }, ""); got != `C:\Windows\System32` {
		t.Fatalf("default fallback got %q", got)
	}
}

func TestExpandPercentVarsLimited(t *testing.T) {
	t.Parallel()
	env := map[string]string{"APPDATA": `C:\Users\u\AppData\Roaming`, "X": "x", "BIG": "0123456789abcdef"}
	getenv := func(k string) string { return env[k] }
	tests := []struct{ in, want string }{
		{`plain`, `plain`},
		{`%APPDATA%\Spotify\Spotify.exe`, `C:\Users\u\AppData\Roaming\Spotify\Spotify.exe`},
		{`%X%-%X%`, `x-x`},
		{`%UNKNOWN%\a`, `%UNKNOWN%\a`},
		{`50%`, `50%`},
		{`a%b`, `a%b`},
		{`%%X%`, `%x`},
	}
	for _, tt := range tests {
		if got, ok := expandPercentVarsLimited(tt.in, getenv, maxExpandedPathBytes); !ok || got != tt.want {
			t.Errorf("expandPercentVarsLimited(%q) = (%q, %v); want (%q, true)", tt.in, got, ok, tt.want)
		}
	}
	if _, ok := expandPercentVarsLimited(`%BIG%%BIG%`, getenv, 20); ok {
		t.Fatal("expected cap rejection when expanded output exceeds maxBytes")
	}
}

func TestCleanExecutablePath(t *testing.T) {
	t.Parallel()
	if got := cleanExecutablePath(` "%SPOTIFY_TEST_DIR%/Spotify.exe" `); got != `%SPOTIFY_TEST_DIR%/Spotify.exe` {
		t.Fatalf("cleanExecutablePath = %q (must not expand vars)", got)
	}
}
