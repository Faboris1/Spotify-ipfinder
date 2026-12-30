package spotify

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindExecutableFrom(t *testing.T) {
	t.Parallel()

	t.Run("source order wins over fallback", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		running := filepath.Join(dir, "run", spotifyExeName)
		reg := filepath.Join(dir, "reg", spotifyExeName)
		appData := t.TempDir()
		mustWriteRegular(t, running)
		mustWriteRegular(t, reg)
		mustWriteRegular(t, filepath.Join(appData, "Spotify", spotifyExeName))

		sources := []pathSource{
			func() (string, bool) { return running, true },
			func() (string, bool) { return reg, true },
		}
		if got, ok := findExecutableFrom(sources, appData, "", os.Stat); !ok || got != running {
			t.Fatalf("got (%q, %v); want running %q", got, ok, running)
		}
	})

	t.Run("skips failing, empty and missing sources", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		reg := filepath.Join(dir, spotifyExeName)
		mustWriteRegular(t, reg)
		if err := os.MkdirAll(filepath.Join(dir, "dirsrc"), 0755); err != nil {
			t.Fatal(err)
		}

		sources := []pathSource{
			func() (string, bool) { return "", false },
			func() (string, bool) { return `  ""  `, true },
			func() (string, bool) { return filepath.Join(dir, "missing.exe"), true },
			func() (string, bool) { return filepath.Join(dir, "dirsrc"), true },
			func() (string, bool) { return `"` + reg + `"`, true },
		}
		if got, ok := findExecutableFrom(sources, "", "", os.Stat); !ok || got != reg {
			t.Fatalf("got (%q, %v); want %q", got, ok, reg)
		}
	})

	t.Run("falls back to standard directories", func(t *testing.T) {
		t.Parallel()
		appData := t.TempDir()
		want := filepath.Join(appData, "Spotify", spotifyExeName)
		mustWriteRegular(t, want)
		if got, ok := findExecutableFrom(nil, appData, "", os.Stat); !ok || got != want {
			t.Fatalf("got (%q, %v); want %q", got, ok, want)
		}
		if got, ok := findExecutableFrom(nil, "", "", os.Stat); ok || got != "" {
			t.Fatalf("got (%q, %v); want none", got, ok)
		}
	})
}

func TestExpandPercentVars(t *testing.T) {
	t.Parallel()
	env := map[string]string{"APPDATA": `C:\Users\u\AppData\Roaming`, "X": "x"}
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
		if got := expandPercentVars(tt.in, getenv); got != tt.want {
			t.Errorf("expandPercentVars(%q) = %q; want %q", tt.in, got, tt.want)
		}
	}
}

func TestCleanExecutablePath(t *testing.T) {
	t.Setenv("SPOTIFY_TEST_DIR", "base")
	if got := cleanExecutablePath(` "%SPOTIFY_TEST_DIR%/Spotify.exe" `); got != "base/Spotify.exe" {
		t.Fatalf("cleanExecutablePath = %q", got)
	}
}
