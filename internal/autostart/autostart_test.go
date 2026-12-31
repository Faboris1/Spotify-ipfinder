package autostart

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeTempExe(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("exe"), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBuildTaskCommand(t *testing.T) {
	t.Parallel()
	got := BuildTaskCommand(` C:\Program Files\Spotify-ipfinder\app.exe `)
	want := `"C:\Program Files\Spotify-ipfinder\app.exe" --tray --silent`
	if got != want {
		t.Fatalf("BuildTaskCommand = %q; want %q", got, want)
	}
}

func TestResolveSystemDir(t *testing.T) {
	t.Parallel()
	if got := resolveSystemDir(func() (string, error) { return `E:\Win\System32`, nil }, `D:\Other`); got != `E:\Win\System32` {
		t.Errorf("resolveSystemDir API = %q", got)
	}
	if got := resolveSystemDir(func() (string, error) { return "", errors.New("fail") }, `D:\Win`); got != filepath.Join(`D:\Win`, "System32") {
		t.Errorf("resolveSystemDir fallback = %q", got)
	}
	if got := resolveSystemDir(func() (string, error) { return "", errors.New("fail") }, ""); got != filepath.Join(`C:\Windows`, "System32") {
		t.Errorf("resolveSystemDir default = %q", got)
	}
}

func TestValidateExePath(t *testing.T) {
	t.Parallel()
	good := writeTempExe(t, "app.exe")
	if got, err := validateExePath(good); err != nil || got != filepath.Clean(good) {
		t.Fatalf("valid exe = (%q, %v)", got, err)
	}
	notExe := writeTempExe(t, "app.bat")
	dirExe := filepath.Join(t.TempDir(), "dir.exe")
	_ = os.MkdirAll(dirExe, 0755)
	for _, bad := range []string{
		"", "   ",
		good + `\`,
		`C:\bad"path\app.exe`,
		`%APPDATA%\app.exe`,
		"C:\\bad\x01\\app.exe",
		`\\server\share\app.exe`,
		`relative\app.exe`,
		notExe,
		dirExe,
		filepath.Join(t.TempDir(), "missing.exe"),
	} {
		if _, err := validateExePath(bad); err == nil {
			t.Errorf("validateExePath(%q) expected error", bad)
		}
	}
}

func TestIsTaskNotFound(t *testing.T) {
	t.Parallel()
	if isTaskNotFound(nil, nil) {
		t.Error("nil error must not be task-not-found")
	}
	for _, msg := range []string{"ERROR: The system cannot find the file specified.", "Не удается найти указанный файл", "Задача не найдена"} {
		if !isTaskNotFound([]byte(msg), errors.New("exit 1")) {
			t.Errorf("expected not-found for %q", msg)
		}
	}
	if isTaskNotFound([]byte("ERROR: Access is denied."), errors.New("exit 1")) {
		t.Error("access denied must not be classified as not-found")
	}
}

func TestManager_QueryCreateDelete(t *testing.T) {
	t.Parallel()
	src := writeTempExe(t, "src.exe")
	target := filepath.Join(t.TempDir(), "installed", "Spotify-ipfinder.exe")

	var gotName string
	var gotArgs []string
	m := &Manager{
		TaskName:      "CustomTask",
		ExePath:       "schtasks.exe",
		InstallTarget: target,
		IsAdmin:       func() bool { return true },
		Runner: func(_ context.Context, name string, args ...string) ([]byte, error) {
			gotName, gotArgs = name, args
			return []byte("SUCCESS"), nil
		},
	}

	ok, err := m.queryInstalled(context.Background())
	if err != nil || !ok {
		t.Fatalf("queryInstalled = (%v, %v); want (true, nil)", ok, err)
	}
	if gotName != "schtasks.exe" || !reflect.DeepEqual(gotArgs, []string{"/Query", "/TN", "CustomTask"}) {
		t.Fatalf("query call = %q %v", gotName, gotArgs)
	}

	if err := m.createTask(context.Background(), src); err != nil {
		t.Fatalf("createTask: %v", err)
	}
	wantCreate := []string{"/Create", "/F", "/TN", "CustomTask", "/TR", `"` + target + `" --tray --silent`, "/SC", "ONLOGON", "/RL", "HIGHEST"}
	if !reflect.DeepEqual(gotArgs, wantCreate) {
		t.Fatalf("create args = %v; want %v", gotArgs, wantCreate)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "exe" {
		t.Fatalf("installed target = %q, %v", data, err)
	}

	if err := os.WriteFile(target+".old", []byte("old-exe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.deleteTask(context.Background()); err != nil {
		t.Fatalf("deleteTask: %v", err)
	}
	wantDelete := []string{"/Delete", "/F", "/TN", "CustomTask"}
	if !reflect.DeepEqual(gotArgs, wantDelete) {
		t.Fatalf("delete args = %v; want %v", gotArgs, wantDelete)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected target removed, got %v", err)
	}
	if _, err := os.Stat(target + ".old"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected target.old removed, got %v", err)
	}
}

func TestManager_ErrorsAndDefaults(t *testing.T) {
	t.Parallel()
	src := writeTempExe(t, "a.exe")
	target := filepath.Join(t.TempDir(), "dst.exe")
	m := &Manager{
		IsAdmin:       func() bool { return false },
		InstallTarget: target,
		Runner: func(context.Context, string, ...string) ([]byte, error) {
			return []byte("access denied"), errors.New("exit 1")
		},
	}
	if m.taskName() != TaskName {
		t.Fatalf("default taskName = %q", m.taskName())
	}
	if ok, err := m.queryInstalled(context.Background()); ok || err == nil {
		t.Fatalf("expected (false, err) on access denied, got (%v, %v)", ok, err)
	}
	mNotFound := &Manager{
		Runner: func(context.Context, string, ...string) ([]byte, error) {
			return []byte("cannot find"), errors.New("exit 1")
		},
	}
	if ok, err := mNotFound.queryInstalled(context.Background()); ok || err != nil {
		t.Fatalf("expected (false, nil) on not-found, got (%v, %v)", ok, err)
	}
	mNotFound.IsAdmin = func() bool { return true }
	mNotFound.InstallTarget = target
	if err := mNotFound.deleteTask(context.Background()); err != nil {
		t.Fatalf("deleteTask on absent task must succeed, got %v", err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if ok, err := m.queryInstalled(canceled); ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("queryInstalled(canceled) = (%v, %v)", ok, err)
	}
	if _, err := m.QueryInstalled(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("QueryInstalled(canceled) = %v", err)
	}
	if err := m.InstallElevated(canceled, src); !errors.Is(err, context.Canceled) {
		t.Fatalf("InstallElevated(canceled) = %v", err)
	}
	if err := m.UninstallElevated(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("UninstallElevated(canceled) = %v", err)
	}
	if err := InstallElevated(canceled, src); !errors.Is(err, context.Canceled) {
		t.Fatalf("pkg InstallElevated(canceled) = %v", err)
	}
	if err := UninstallElevated(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("pkg UninstallElevated(canceled) = %v", err)
	}
	if err := m.createTask(context.Background(), "   "); err == nil {
		t.Error("expected empty exe error")
	}
	if err := m.createTask(context.Background(), src); !errors.Is(err, ErrRequiresAdmin) {
		t.Fatalf("non-admin create = %v; want ErrRequiresAdmin", err)
	}
	if err := m.deleteTask(context.Background()); !errors.Is(err, ErrRequiresAdmin) {
		t.Fatalf("non-admin delete = %v; want ErrRequiresAdmin", err)
	}

	m.IsAdmin = func() bool { return true }
	m.CopyFile = func(string, string) error { return errors.New("copy boom") }
	if err := m.createTask(context.Background(), src); err == nil || !strings.Contains(err.Error(), "copy boom") {
		t.Fatalf("copy failure = %v", err)
	}
	m.CopyFile = nil
	if err := m.createTask(context.Background(), src); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("create failure = %v", err)
	}
	if err := m.deleteTask(context.Background()); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("delete failure = %v", err)
	}

	var def Manager
	_ = def.isAdmin()
	_ = def.schtasks()
}

func TestCopyFileAtomic_RejectsDirTarget(t *testing.T) {
	t.Parallel()
	src := writeTempExe(t, "src.exe")
	if err := copyFileAtomic(t.TempDir(), filepath.Join(t.TempDir(), "dst.exe")); err == nil {
		t.Fatal("expected error when src is directory")
	}
	if err := copyFileAtomic(src, t.TempDir()); err == nil {
		t.Fatal("expected error when target is directory")
	}
	missing := filepath.Join(t.TempDir(), "missing.exe")
	if err := copyFileAtomic(missing, filepath.Join(t.TempDir(), "dst.exe")); err == nil {
		t.Fatal("expected error when src is missing")
	}
	blocker := writeTempExe(t, "blocker")
	if err := copyFileAtomic(src, filepath.Join(blocker, "dst.exe")); err == nil {
		t.Fatal("expected error when parent dir is a file")
	}
	if err := checkNonSymlinkTarget(t.TempDir()); err == nil {
		t.Fatal("expected error for directory target")
	}
	if err := checkNonSymlinkTarget(filepath.Join(t.TempDir(), "nope.exe")); err != nil {
		t.Fatalf("missing target must be allowed: %v", err)
	}
}

func TestInstallTargetAndPathsEqual(t *testing.T) {
	t.Parallel()
	var m Manager
	_ = m.installTarget()
	if !pathsEqual(`a/b/../c.exe`, `a/c.exe`) {
		t.Fatal("expected equivalent paths to match")
	}
	if err := copyFileAtomic(writeTempExe(t, "s.exe"), filepath.Join(t.TempDir(), "sub", "d.exe")); err != nil {
		t.Fatalf("copyFileAtomic into new subdir: %v", err)
	}
	// When src == target, createTask skips copying.
	same := writeTempExe(t, "same.exe")
	mSame := &Manager{
		InstallTarget: same,
		IsAdmin:       func() bool { return true },
		CopyFile:      func(string, string) error { return errors.New("must not copy") },
		Runner:        func(context.Context, string, ...string) ([]byte, error) { return []byte("OK"), nil },
	}
	if err := mSame.createTask(context.Background(), same); err != nil {
		t.Fatalf("createTask same path: %v", err)
	}
	// UninstallElevated when target doesn't exist still succeeds.
	mMissing := &Manager{
		InstallTarget: filepath.Join(t.TempDir(), "absent.exe"),
		IsAdmin:       func() bool { return true },
		Runner:        func(context.Context, string, ...string) ([]byte, error) { return []byte("OK"), nil },
	}
	if err := mMissing.deleteTask(context.Background()); err != nil {
		t.Fatalf("deleteTask absent target: %v", err)
	}
	// removeRegularTarget rejects directory and missing-parent errors cleanly.
	if err := removeRegularTarget(t.TempDir()); err == nil {
		t.Error("removeRegularTarget must reject directory")
	}
	if err := removeRegularTarget(""); err == nil {
		t.Error("removeRegularTarget must reject empty path")
	}
	removeRegularFileBestEffort("")
	removeRegularFileBestEffort(t.TempDir())
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestCopySyncCloseAndWriteAtomicCopy_Errors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f, err := os.CreateTemp(dir, "sync-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := copySyncClose(errReader{}, f); err == nil {
		t.Fatal("expected copy error")
	}
	f2, err := os.CreateTemp(dir, "closed-*")
	if err != nil {
		t.Fatal(err)
	}
	_ = f2.Close()
	if err := copySyncClose(strings.NewReader(""), f2); err == nil {
		t.Fatal("expected sync error on closed file")
	}
	if err := writeAtomicCopy(errReader{}, filepath.Join(dir, "dst.exe")); err == nil {
		t.Fatal("expected writeAtomicCopy reader error")
	}
	if err := writeAtomicCopy(strings.NewReader("ok"), filepath.Join(dir, "missing-dir", "dst.exe")); err == nil {
		t.Fatal("expected writeAtomicCopy missing dir error")
	}
	if err := writeAtomicCopy(strings.NewReader("ok"), dir); err == nil {
		t.Fatal("expected writeAtomicCopy directory target error")
	}
}

func TestManager_CreateTaskFailsClosedWhenProtectedPathEmpty(t *testing.T) {
	t.Parallel()
	src := writeTempExe(t, "src.exe")
	for _, rawTarget := range []string{"", "   "} {
		m := &Manager{
			InstallTarget:    "",
			ProtectedExePath: func() string { return rawTarget },
			IsAdmin:          func() bool { return true },
			CopyFile: func(string, string) error {
				t.Fatal("must not copy when protected install target is unavailable")
				return nil
			},
			Runner: func(context.Context, string, ...string) ([]byte, error) {
				t.Fatal("must not invoke schtasks when protected install target is unavailable")
				return nil, nil
			},
		}
		if err := m.createTask(context.Background(), src); err == nil {
			t.Fatalf("createTask(ProtectedExePath=%q) succeeded; want fail-closed error", rawTarget)
		}
	}
}
