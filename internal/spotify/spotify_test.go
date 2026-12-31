package spotify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

func TestFindExecutableIn(t *testing.T) {
	t.Parallel()

	t.Run("prefers standard APPDATA path", func(t *testing.T) {
		t.Parallel()
		appData := t.TempDir()
		localAppData := t.TempDir()
		stdExe := filepath.Join(appData, "Spotify", spotifyExeName)
		storeExe := filepath.Join(localAppData, "Microsoft", "WindowsApps", spotifyExeName)
		mustWriteRegular(t, stdExe)
		mustWriteRegular(t, storeExe)

		got, ok := findExecutableIn(appData, localAppData, os.Stat)
		if !ok || got != stdExe {
			t.Fatalf("got (%q, %v); want (%q, true)", got, ok, stdExe)
		}
	})

	t.Run("falls back to Windows Store path", func(t *testing.T) {
		t.Parallel()
		appData := t.TempDir()
		localAppData := t.TempDir()
		storeExe := filepath.Join(localAppData, "Microsoft", "WindowsApps", spotifyExeName)
		mustWriteRegular(t, storeExe)

		got, ok := findExecutableIn(appData, localAppData, os.Stat)
		if !ok || got != storeExe {
			t.Fatalf("got (%q, %v); want (%q, true)", got, ok, storeExe)
		}
	})

	t.Run("returns false when missing", func(t *testing.T) {
		t.Parallel()
		got, ok := findExecutableIn(t.TempDir(), t.TempDir(), os.Stat)
		if ok || got != "" {
			t.Fatalf("got (%q, %v); want (\"\", false)", got, ok)
		}
	})

	t.Run("ignores directories and empty env vars", func(t *testing.T) {
		t.Parallel()
		appData := t.TempDir()
		localAppData := t.TempDir()
		if err := os.MkdirAll(filepath.Join(appData, "Spotify", spotifyExeName), 0755); err != nil {
			t.Fatalf("mkdir fake exe: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(localAppData, "Microsoft", "WindowsApps", spotifyExeName), 0755); err != nil {
			t.Fatalf("mkdir fake store exe: %v", err)
		}

		if got, ok := findExecutableIn(appData, localAppData, os.Stat); ok || got != "" {
			t.Fatalf("expected false for directories, got (%q, %v)", got, ok)
		}
		if got, ok := findExecutableIn("", "", os.Stat); ok || got != "" {
			t.Fatalf("expected false for empty env vars, got (%q, %v)", got, ok)
		}
	})
}

func TestTaskkillPathFromDir(t *testing.T) {
	t.Parallel()
	if got := taskkillPathFromDir(`C:\Windows\System32`); got != `C:\Windows\System32\taskkill.exe` {
		t.Errorf("taskkillPathFromDir = %q", got)
	}
	if got := taskkillPathFromDir(`C:\Windows\System32\`); got != `C:\Windows\System32\taskkill.exe` {
		t.Errorf("taskkillPathFromDir trailing slash = %q", got)
	}
	if got := taskkillPathFromDir(`D:\Win\System32`); got != `D:\Win\System32\taskkill.exe` {
		t.Errorf("taskkillPathFromDir custom = %q", got)
	}
	if got := taskkillPathFromDir(""); got != "taskkill.exe" {
		t.Errorf("taskkillPathFromDir empty = %q", got)
	}
}

func TestStopWith(t *testing.T) {
	t.Parallel()

	t.Run("graceful stop succeeds without force and pins session filter", func(t *testing.T) {
		t.Parallel()
		var calls []string
		checks := 0
		err := stopWith(
			context.Background(),
			`C:\Windows\System32\taskkill.exe`,
			7,
			func(_ context.Context, _ string, args ...string) error {
				calls = append(calls, strings.Join(args, " "))
				return nil
			},
			func() bool {
				checks++
				return checks < 2
			},
			200*time.Millisecond,
			5*time.Millisecond,
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(calls) != 1 || calls[0] != "/FI SESSION eq 7 /IM Spotify.exe" {
			t.Fatalf("calls = %v; want [/FI SESSION eq 7 /IM Spotify.exe]", calls)
		}
	})

	t.Run("already exited right after graceful call", func(t *testing.T) {
		t.Parallel()
		var calls []string
		err := stopWith(
			context.Background(),
			`C:\Windows\System32\taskkill.exe`,
			-1,
			func(_ context.Context, _ string, args ...string) error {
				calls = append(calls, strings.Join(args, " "))
				return nil
			},
			func() bool { return false },
			200*time.Millisecond,
			5*time.Millisecond,
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(calls) != 1 || calls[0] != "/IM Spotify.exe" {
			t.Fatalf("calls = %v; want [/IM Spotify.exe]", calls)
		}
	})

	t.Run("falls back to /F with session filter when still running after timeout", func(t *testing.T) {
		t.Parallel()
		var calls []string
		err := stopWith(
			context.Background(),
			`C:\Windows\System32\taskkill.exe`,
			3,
			func(_ context.Context, _ string, args ...string) error {
				calls = append(calls, strings.Join(args, " "))
				return nil
			},
			func() bool { return true },
			25*time.Millisecond,
			5*time.Millisecond,
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"/FI SESSION eq 3 /IM Spotify.exe", "/F /FI SESSION eq 3 /IM Spotify.exe"}
		if strings.Join(calls, ",") != strings.Join(want, ",") {
			t.Fatalf("calls = %v; want %v", calls, want)
		}
	})

	t.Run("returns error if force kill fails while still running", func(t *testing.T) {
		t.Parallel()
		err := stopWith(
			context.Background(),
			`C:\Windows\System32\taskkill.exe`,
			1,
			func(_ context.Context, _ string, args ...string) error {
				if len(args) > 0 && args[0] == "/F" {
					return errors.New("access denied")
				}
				return nil
			},
			func() bool { return true },
			15*time.Millisecond,
			5*time.Millisecond,
		)
		if err == nil || !strings.Contains(err.Error(), "access denied") {
			t.Fatalf("expected access denied error, got: %v", err)
		}
	})

	t.Run("ignores force kill error if process exited concurrently", func(t *testing.T) {
		t.Parallel()
		forceCalled := false
		err := stopWith(
			context.Background(),
			`C:\Windows\System32\taskkill.exe`,
			1,
			func(_ context.Context, _ string, args ...string) error {
				if len(args) > 0 && args[0] == "/F" {
					forceCalled = true
					return errors.New("not found")
				}
				return nil
			},
			func() bool { return !forceCalled },
			15*time.Millisecond,
			5*time.Millisecond,
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("respects canceled context before and during wait", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := stopWith(
			ctx,
			`C:\Windows\System32\taskkill.exe`,
			1,
			func(_ context.Context, _ string, _ ...string) error { return nil },
			func() bool { return true },
			200*time.Millisecond,
			5*time.Millisecond,
		)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got: %v", err)
		}

		ctx2, cancel2 := context.WithCancel(context.Background())
		polled := make(chan struct{}, 1)
		go func() {
			<-polled
			cancel2()
		}()
		err = stopWith(
			ctx2,
			`C:\Windows\System32\taskkill.exe`,
			1,
			func(_ context.Context, _ string, _ ...string) error { return nil },
			func() bool {
				select {
				case polled <- struct{}{}:
				default:
				}
				return true
			},
			500*time.Millisecond,
			5*time.Millisecond,
		)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled during poll, got: %v", err)
		}
	})
}

func TestRestartWith(t *testing.T) {
	t.Parallel()

	t.Run("graceful stop then launch", func(t *testing.T) {
		t.Parallel()
		var order []string
		var launchedPath string
		err := restartWith(
			context.Background(),
			func(_ context.Context) error {
				order = append(order, "stop")
				return nil
			},
			func() (string, bool) {
				return `C:\Spotify\Spotify.exe`, true
			},
			func(path string) error {
				order = append(order, "launch")
				launchedPath = path
				return nil
			},
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if launchedPath != `C:\Spotify\Spotify.exe` {
			t.Errorf("launchedPath = %q", launchedPath)
		}
		if strings.Join(order, ",") != "stop,launch" {
			t.Errorf("order = %v; want [stop launch]", order)
		}
	})

	t.Run("missing executable returns localized error", func(t *testing.T) {
		prev := i18n.Current()
		t.Cleanup(func() { i18n.Set(prev) })
		i18n.Set(i18n.LangEN)
		stopped := false
		err := restartWith(
			context.Background(),
			func(_ context.Context) error {
				stopped = true
				return nil
			},
			func() (string, bool) { return "", false },
			func(_ string) error { return nil },
		)
		if err == nil || !strings.Contains(err.Error(), "Spotify.exe executable not found") {
			t.Fatalf("expected EN localized error, got: %v", err)
		}
		if stopped {
			t.Error("must not stop Spotify when executable is missing")
		}
	})

	t.Run("canceled context aborts immediately", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := restartWith(
			ctx,
			func(_ context.Context) error { return errors.New("should not run") },
			func() (string, bool) { return `C:\Spotify\Spotify.exe`, true },
			func(_ string) error { return nil },
		)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got: %v", err)
		}
	})

	t.Run("stop error propagates", func(t *testing.T) {
		t.Parallel()
		err := restartWith(
			context.Background(),
			func(_ context.Context) error { return errors.New("stop boom") },
			func() (string, bool) { return `C:\Spotify\Spotify.exe`, true },
			func(_ string) error { return errors.New("should not launch") },
		)
		if err == nil || !strings.Contains(err.Error(), "stop boom") {
			t.Fatalf("expected stop boom error, got: %v", err)
		}
	})

	t.Run("launch error propagates", func(t *testing.T) {
		t.Parallel()
		err := restartWith(
			context.Background(),
			func(_ context.Context) error { return nil },
			func() (string, bool) { return `C:\Spotify\Spotify.exe`, true },
			func(_ string) error { return errors.New("launch boom") },
		)
		if err == nil || !strings.Contains(err.Error(), "launch boom") {
			t.Fatalf("expected launch boom error, got: %v", err)
		}
	})
}

func mustWriteRegular(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte("exe"), 0755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
