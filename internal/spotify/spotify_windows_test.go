//go:build windows

package spotify

import (
	"context"
	"errors"
	"path/filepath"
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
