package autostart

import (
	"context"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

func writeTempExe(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("exe"), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestResolveSystemDir(t *testing.T) {
	t.Parallel()
	if got := winutil.ResolveSystemDir(func() (string, error) { return `E:\Win\System32`, nil }, `D:\Other`); got != `E:\Win\System32` {
		t.Errorf("ResolveSystemDir API = %q", got)
	}
	if got := winutil.ResolveSystemDir(func() (string, error) { return "", errors.New("fail") }, `D:\Win`); got != `D:\Win\System32` {
		t.Errorf("ResolveSystemDir fallback = %q", got)
	}
	if got := winutil.ResolveSystemDir(func() (string, error) { return "", errors.New("fail") }, ""); got != `C:\Windows\System32` {
		t.Errorf("ResolveSystemDir default = %q", got)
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
		`/\server\share\app.exe`,
		`\/server\share\app.exe`,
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
	for _, msg := range []string{
		"ERROR: The system cannot find the file specified.",
		"Не удается найти указанный файл",
		"Задача не найдена",
		"FEHLER: Das System kann die angegebene Datei nicht finden.",
		"ERREUR : Le fichier spécifié est introuvable.",
		"ERROR: 0x80070002",
	} {
		if !isTaskNotFound([]byte(msg), errors.New("exit 1")) {
			t.Errorf("expected not-found for %q", msg)
		}
	}
	for _, denied := range []string{
		"ERROR: Access is denied.",
		"FEHLER: Zugriff verweigert.",
		"ERREUR : Accès refusé.",
		"ERROR: 0x80070005",
		"ERROR: The RPC server is unavailable.",
	} {
		if isTaskNotFound([]byte(denied), errors.New("exit 1")) {
			t.Errorf("must not classify %q as not-found", denied)
		}
	}
}

func TestBuildTaskXML_ValidationAndEscaping(t *testing.T) {
	t.Parallel()
	const testSID = "S-1-5-21-1234567890-2345678901-3456789012-1001"
	exe := `C:\Program Files\A & B\Spotify-ipfinder.exe`
	dir := `C:\Program Files\A & B`
	raw, err := buildTaskXML(exe, dir, testSID)
	if err != nil {
		t.Fatalf("buildTaskXML: %v", err)
	}
	if !strings.Contains(string(raw), "&amp;") {
		t.Fatalf("expected XML escaping of &, got:\n%s", string(raw))
	}
	var parsed scheduledTaskXML
	if err := xml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("xml.Unmarshal: %v", err)
	}
	if parsed.Version != "1.2" || parsed.Xmlns != taskSchemaNS {
		t.Fatalf("unexpected header: version=%q xmlns=%q", parsed.Version, parsed.Xmlns)
	}
	if parsed.Settings.DisallowStartIfOnBatteries || parsed.Settings.StopIfGoingOnBatteries {
		t.Fatalf("battery settings must both be false: %+v", parsed.Settings)
	}
	if parsed.Settings.ExecutionTimeLimit != "PT0S" {
		t.Fatalf("ExecutionTimeLimit = %q; want PT0S", parsed.Settings.ExecutionTimeLimit)
	}
	if parsed.Principals.Principal.RunLevel != "HighestAvailable" || parsed.Principals.Principal.UserID != testSID {
		t.Fatalf("unexpected principal: %+v", parsed.Principals.Principal)
	}
	if parsed.Triggers.LogonTrigger.UserID != testSID || !parsed.Triggers.LogonTrigger.Enabled {
		t.Fatalf("unexpected logon trigger: %+v", parsed.Triggers.LogonTrigger)
	}
	if parsed.Actions.Exec.Command != exe || parsed.Actions.Exec.Arguments != "--tray --silent" || parsed.Actions.Exec.WorkingDirectory != dir {
		t.Fatalf("unexpected exec action: %+v", parsed.Actions.Exec)
	}

	for _, badSID := range []string{"", "Administrator", "S-1-5", "S-1-5-abc"} {
		if _, err := buildTaskXML(exe, dir, badSID); err == nil {
			t.Errorf("expected invalid SID rejection for %q", badSID)
		}
	}
	if _, err := buildTaskXML("", dir, testSID); err == nil {
		t.Error("expected empty exe rejection")
	}
	if _, err := buildTaskXML(exe, "", testSID); err == nil {
		t.Error("expected empty workingDir rejection")
	}
	if _, err := buildTaskXML("C:\\bad\x01\\app.exe", dir, testSID); err == nil {
		t.Error("expected control char exe rejection")
	}
	if _, err := buildTaskXML(exe, "C:\\bad\x07dir", testSID); err == nil {
		t.Error("expected control char workingDir rejection")
	}
}

func TestTaskXMLTempDir_FailsClosed(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "does-not-exist", "Spotify-ipfinder.exe")
	if _, err := taskXMLTempDir(missing); err == nil {
		t.Fatal("taskXMLTempDir must fail closed when directory does not exist")
	}
	fileTarget := writeTempExe(t, "notadir.exe")
	if _, err := taskXMLTempDir(filepath.Join(fileTarget, "Spotify-ipfinder.exe")); err == nil {
		t.Fatal("taskXMLTempDir must fail closed when parent is not a directory")
	}
	valid := filepath.Join(t.TempDir(), "Spotify-ipfinder.exe")
	if got, err := taskXMLTempDir(valid); err != nil || got != filepath.Dir(valid) {
		t.Fatalf("taskXMLTempDir(valid) = (%q, %v)", got, err)
	}
}

func TestReplaceExeWithOldFallback_AndLockedDelete(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "app.exe")
	tmp := filepath.Join(dir, ".autostart-new.tmp")
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmp, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	origRename := renameFile
	origLockedCheck := lockedFileCheck
	t.Cleanup(func() {
		renameFile = origRename
		lockedFileCheck = origLockedCheck
	})

	// Non-locked error passes straight through.
	if err := replaceExeWithOldFallback(tmp, dst); err != nil {
		t.Fatalf("direct replace failed: %v", err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "new" {
		t.Fatalf("dst = %q; want new", got)
	}
	lockErr := lockedTestErr()
	if !isLockedFileErr(lockErr) {
		lockErr = errors.New("simulated locked file")
		lockedFileCheck = func(err error) bool { return errors.Is(err, lockErr) }
	}
	if err := os.WriteFile(tmp, []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst+".old", []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := true
	renameFile = func(oldp, newp string) error {
		if first && oldp == tmp && newp == dst {
			first = false
			return lockErr
		}
		return os.Rename(oldp, newp)
	}
	if err := replaceExeWithOldFallback(tmp, dst); err != nil {
		t.Fatalf("fallback replace failed: %v", err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "v2" {
		t.Fatalf("dst = %q; want v2", got)
	}
	if got, _ := os.ReadFile(dst + ".old"); string(got) != "new" {
		t.Fatalf("dst.old = %q; want new", got)
	}

	// Rollback path when installing tmp after moving dst to dst.old fails.
	if err := os.WriteFile(tmp, []byte("v3"), 0o600); err != nil {
		t.Fatal(err)
	}
	renameFile = func(oldp, newp string) error {
		if oldp == tmp && newp == dst {
			return lockErr
		}
		return os.Rename(oldp, newp)
	}
	if err := replaceExeWithOldFallback(tmp, dst); err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("expected rollback error, got %v", err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "v2" {
		t.Fatalf("dst after rollback = %q; want v2", got)
	}

	// Exercise removeOrDeferLockedTarget error and normal paths.
	if err := removeOrDeferLockedTarget(dir); err == nil {
		t.Fatal("expected error removing directory target")
	}
	if err := removeOrDeferLockedTarget(filepath.Join(dir, "absent.exe")); err != nil {
		t.Fatalf("expected nil removing absent target, got %v", err)
	}
	if err := removeOrDeferLockedTarget(dst); err != nil {
		t.Fatalf("expected nil removing regular target, got %v", err)
	}
}

func TestManager_QueryCreateDelete(t *testing.T) {
	t.Parallel()
	const testSID = "S-1-5-21-100-200-300-1001"
	src := writeTempExe(t, "src.exe")
	target := filepath.Join(t.TempDir(), "installed", "Spotify-ipfinder.exe")

	var gotName string
	var gotArgs []string
	var capturedXML []byte
	var capturedXMLPath string
	m := &Manager{
		TaskName:      "CustomTask",
		ExePath:       "schtasks.exe",
		InstallTarget: target,
		IsAdmin:       func() bool { return true },
		UserSID:       func() (string, error) { return testSID, nil },
		Runner: func(_ context.Context, name string, args ...string) ([]byte, error) {
			gotName, gotArgs = name, args
			if len(args) == 6 && args[0] == "/Create" && args[4] == "/XML" {
				capturedXMLPath = args[5]
				var rErr error
				capturedXML, rErr = os.ReadFile(capturedXMLPath)
				if rErr != nil {
					t.Errorf("XML file missing during schtasks /Create: %v", rErr)
				}
			}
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
	if len(gotArgs) != 6 || gotArgs[0] != "/Create" || gotArgs[1] != "/F" || gotArgs[2] != "/TN" || gotArgs[3] != "CustomTask" || gotArgs[4] != "/XML" {
		t.Fatalf("create args = %v; want /Create /F /TN CustomTask /XML <tmpXML>", gotArgs)
	}
	if _, err := os.Stat(capturedXMLPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temp XML file %s was not removed after createTask: %v", capturedXMLPath, err)
	}
	var parsed scheduledTaskXML
	if err := xml.Unmarshal(capturedXML, &parsed); err != nil {
		t.Fatalf("invalid generated task XML: %v", err)
	}
	if parsed.Actions.Exec.Command != target || parsed.Actions.Exec.WorkingDirectory != filepath.Dir(target) || parsed.Principals.Principal.UserID != testSID {
		t.Fatalf("unexpected generated task XML: %+v", parsed)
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

func TestManager_DeleteTaskSkipsTargetWhenSelfUnknownOrMatches(t *testing.T) {
	t.Parallel()
	target := writeTempExe(t, "installed.exe")
	mErr := &Manager{
		InstallTarget: target,
		IsAdmin:       func() bool { return true },
		Executable:    func() (string, error) { return "", errors.New("exe lookup failed") },
		Runner:        func(context.Context, string, ...string) ([]byte, error) { return []byte("OK"), nil },
	}
	if err := mErr.deleteTask(context.Background()); err != nil {
		t.Fatalf("deleteTask(selfErr): %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("deleteTask must not delete target when os.Executable() fails: %v", err)
	}

	mSelf := &Manager{
		InstallTarget: target,
		IsAdmin:       func() bool { return true },
		Executable:    func() (string, error) { return target, nil },
		Runner:        func(context.Context, string, ...string) ([]byte, error) { return []byte("OK"), nil },
	}
	if err := mSelf.deleteTask(context.Background()); err != nil {
		t.Fatalf("deleteTask(self==target): %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("deleteTask must not delete currently running executable: %v", err)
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
	m.UserSID = func() (string, error) { return "", errors.New("sid boom") }
	if err := m.createTask(context.Background(), src); err == nil || !strings.Contains(err.Error(), "sid boom") {
		t.Fatalf("sid failure = %v", err)
	}
	m.UserSID = func() (string, error) { return "S-1-5-21-1-2-3-1001", nil }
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
	if !winutil.PathsEqual(`a/b/../c.exe`, `a/c.exe`) {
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
		UserSID:       func() (string, error) { return "S-1-5-21-1-2-3-1001", nil },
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

func TestManager_CancelledContextAndVerifyProtectedTarget(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if ok, err := QueryInstalled(ctx); ok || !errors.Is(err, context.Canceled) {
		t.Errorf("QueryInstalled(canceled) = (%v, %v); want (false, context.Canceled)", ok, err)
	}
	if IsInstalled(ctx) {
		t.Error("IsInstalled(canceled) = true; want false")
	}
	if err := InstallElevated(ctx, ""); !errors.Is(err, context.Canceled) {
		t.Errorf("InstallElevated(canceled) = %v; want context.Canceled", err)
	}
	if err := UninstallElevated(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("UninstallElevated(canceled) = %v; want context.Canceled", err)
	}

	dir := t.TempDir()
	// Directory path fails VerifyAdminOwnedFile on both Windows and Unix.
	if err := verifyProtectedTarget(dir); err == nil {
		t.Fatal("verifyProtectedTarget(dir) succeeded; want error")
	}
	blocker := writeTempExe(t, "blocker")
	if err := verifyProtectedTarget(filepath.Join(blocker, "app.exe")); err == nil {
		t.Fatal("verifyProtectedTarget(file-parent) succeeded; want error")
	}
}
