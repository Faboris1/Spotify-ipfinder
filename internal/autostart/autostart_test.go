package autostart

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBuildTaskCommand(t *testing.T) {
	t.Parallel()
	got := BuildTaskCommand(` C:\Program Files\Spotify-ipfinder\app.exe `)
	want := `"C:\Program Files\Spotify-ipfinder\app.exe" --tray`
	if got != want {
		t.Fatalf("BuildTaskCommand = %q; want %q", got, want)
	}
}

func TestDefaultWindowsSchtasks(t *testing.T) {
	t.Parallel()
	got := defaultWindowsSchtasks(`D:\Win`)
	want := filepath.Join(`D:\Win`, "System32", "schtasks.exe")
	if got != want {
		t.Errorf("got %q; want %q", got, want)
	}
	gotDefault := defaultWindowsSchtasks("")
	wantDefault := filepath.Join(`C:\Windows`, "System32", "schtasks.exe")
	if gotDefault != wantDefault {
		t.Errorf("default got %q; want %q", gotDefault, wantDefault)
	}
}

func TestManager_QueryCreateDelete(t *testing.T) {
	t.Parallel()
	var gotName string
	var gotArgs []string
	m := &Manager{
		TaskName: "CustomTask",
		ExePath:  "schtasks.exe",
		IsAdmin:  func() bool { return true },
		Runner: func(_ context.Context, name string, args ...string) ([]byte, error) {
			gotName, gotArgs = name, args
			return []byte("SUCCESS"), nil
		},
	}

	if !m.queryInstalled(context.Background()) {
		t.Fatal("expected installed")
	}
	if gotName != "schtasks.exe" || !reflect.DeepEqual(gotArgs, []string{"/Query", "/TN", "CustomTask"}) {
		t.Fatalf("query call = %q %v", gotName, gotArgs)
	}

	if err := m.createTask(context.Background(), `C:\App\sp.exe`); err != nil {
		t.Fatalf("createTask: %v", err)
	}
	wantCreate := []string{"/Create", "/F", "/TN", "CustomTask", "/TR", `"C:\App\sp.exe" --tray`, "/SC", "ONLOGON", "/RL", "HIGHEST"}
	if !reflect.DeepEqual(gotArgs, wantCreate) {
		t.Fatalf("create args = %v; want %v", gotArgs, wantCreate)
	}

	if err := m.deleteTask(context.Background()); err != nil {
		t.Fatalf("deleteTask: %v", err)
	}
	wantDelete := []string{"/Delete", "/F", "/TN", "CustomTask"}
	if !reflect.DeepEqual(gotArgs, wantDelete) {
		t.Fatalf("delete args = %v; want %v", gotArgs, wantDelete)
	}
}

func TestManager_ErrorsAndDefaults(t *testing.T) {
	t.Parallel()
	m := &Manager{
		IsAdmin: func() bool { return false },
		Runner: func(context.Context, string, ...string) ([]byte, error) {
			return []byte("access denied"), errors.New("exit 1")
		},
	}
	if m.taskName() != TaskName {
		t.Fatalf("default taskName = %q", m.taskName())
	}
	if m.queryInstalled(context.Background()) {
		t.Fatal("expected false on runner error")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if m.queryInstalled(canceled) {
		t.Fatal("expected false on canceled ctx")
	}
	if err := m.InstallElevated(canceled, `C:\a.exe`); !errors.Is(err, context.Canceled) {
		t.Fatalf("InstallElevated(canceled) = %v", err)
	}
	if err := m.UninstallElevated(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("UninstallElevated(canceled) = %v", err)
	}
	if err := m.createTask(context.Background(), "   "); err == nil {
		t.Error("expected empty exe error")
	}
	if err := m.createTask(context.Background(), `C:\a.exe`); !errors.Is(err, ErrRequiresAdmin) {
		t.Fatalf("non-admin create = %v; want ErrRequiresAdmin", err)
	}
	if err := m.deleteTask(context.Background()); !errors.Is(err, ErrRequiresAdmin) {
		t.Fatalf("non-admin delete = %v; want ErrRequiresAdmin", err)
	}

	m.IsAdmin = func() bool { return true }
	if err := m.createTask(context.Background(), `C:\a.exe`); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("create failure = %v", err)
	}
	if err := m.deleteTask(context.Background()); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("delete failure = %v", err)
	}

	var def Manager
	_ = def.isAdmin()
	_ = def.schtasks()
}
