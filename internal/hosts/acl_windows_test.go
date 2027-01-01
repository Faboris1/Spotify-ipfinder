//go:build windows

package hosts

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
	"golang.org/x/sys/windows"
)

func TestWindowsSysDirAndProgramData_IgnoresEnvOverride(t *testing.T) {
	t.Setenv("ProgramData", `Z:\FakeProgramData`)
	got := ProtectedBackupDir()
	if got == "" || strings.HasPrefix(strings.ToLower(got), `z:\fake`) {
		t.Fatalf("ProtectedBackupDir trusted ProgramData env var or empty: %q", got)
	}
	if !strings.HasSuffix(strings.ToLower(got), `\spotify-ipfinder`) {
		t.Fatalf("ProtectedBackupDir unexpected suffix: %q", got)
	}
	ipc := ProtectedIPCDir()
	if ipc != filepath.Join(got, "ipc") {
		t.Fatalf("ProtectedIPCDir = %q; want %q", ipc, filepath.Join(got, "ipc"))
	}
	if got := protectedBackupDirFrom(func() (string, error) { return "", errors.New("fail") }); got != "" {
		t.Fatalf("protectedBackupDirFrom error = %q; want empty (fail closed)", got)
	}
	sd := systemDir()
	if sd == "" || !strings.Contains(strings.ToLower(sd), "system32") {
		t.Fatalf("systemDir = %q", sd)
	}
}

func TestEnsureProtectedDir_HardenedH1(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "prot")
	if !winutil.IsElevated() {
		if err := EnsureProtectedDir(dir); !errors.Is(err, winutil.ErrNotElevated) {
			t.Fatalf("non-admin EnsureProtectedDir = %v; want ErrNotElevated", err)
		}
	} else {
		if err := EnsureProtectedDir(dir); err != nil {
			t.Fatalf("elevated EnsureProtectedDir: %v", err)
		}
	}

	// Verify seam checks root dir, existing backups/ subdir, and existing hosts.orig.backup.
	base := t.TempDir()
	rot := filepath.Join(base, RotatingBackupsDir)
	if err := os.MkdirAll(rot, 0o700); err != nil {
		t.Fatal(err)
	}
	orig := filepath.Join(base, OrigBackupName)
	if err := os.WriteFile(orig, []byte("127.0.0.1 localhost\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var ensuredDirs []string
	var verifiedFiles []string
	err := ensureProtectedDirWith(base,
		func(d string, userRO bool) error {
			if !userRO {
				t.Errorf("expected userReadOnly=true for %s", d)
			}
			ensuredDirs = append(ensuredDirs, filepath.Clean(d))
			return nil
		},
		func(f string) error {
			verifiedFiles = append(verifiedFiles, filepath.Clean(f))
			return nil
		},
	)
	if err != nil {
		t.Fatalf("ensureProtectedDirWith: %v", err)
	}
	if len(ensuredDirs) != 2 || ensuredDirs[0] != filepath.Clean(base) || ensuredDirs[1] != filepath.Clean(rot) {
		t.Fatalf("ensuredDirs = %v; want [%s %s]", ensuredDirs, base, rot)
	}
	if len(verifiedFiles) != 1 || verifiedFiles[0] != filepath.Clean(orig) {
		t.Fatalf("verifiedFiles = %v; want [%s]", verifiedFiles, orig)
	}

	// Untrusted existing hosts.orig.backup must fail closed.
	err = ensureProtectedDirWith(base,
		func(string, bool) error { return nil },
		func(string) error { return winutil.ErrUntrustedOwner },
	)
	if !errors.Is(err, winutil.ErrUntrustedOwner) {
		t.Fatalf("got %v; want ErrUntrustedOwner", err)
	}
}

func TestWriteRotatingBackup_RejectsJunction(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	outside := t.TempDir()
	junc := filepath.Join(base, RotatingBackupsDir)
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, outside).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
	}
	if err := writeRotatingBackup(base, []byte("x"), time.Now(), 5); !errors.Is(err, winutil.ErrReparsePoint) {
		t.Fatalf("writeRotatingBackup through junction = %v; want ErrReparsePoint", err)
	}
}

func TestAtomicWriteFile_PreservesCustomDACL(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hp := filepath.Join(dir, "hosts")
	if err := os.WriteFile(hp, []byte("127.0.0.1 localhost\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("GetTokenUser: %v", err)
	}
	sddl := "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;" + tu.User.Sid.String() + ")"
	if err := winutil.ApplyProtectedSDDL(hp, sddl); err != nil {
		t.Fatalf("ApplyProtectedSDDL: %v", err)
	}
	if err := atomicWriteFile(hp, []byte("127.0.0.1 localhost\n# updated\n"), 0o644); err != nil {
		t.Fatalf("atomicWriteFile: %v", err)
	}
	sd, err := windows.GetNamedSecurityInfo(hp, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo: %v", err)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		t.Fatalf("sd.Control: %v", err)
	}
	if ctrl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("atomicWriteFile dropped SE_DACL_PROTECTED (ctrl=%#x)", ctrl)
	}
}

func TestRenameReadOnly_RejectsReparsePoint(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(base, "src.tmp")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	junc := filepath.Join(base, "junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, realDir).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
	}
	done, err := renameReadOnly(src, junc)
	if done || !errors.Is(err, winutil.ErrReparsePoint) {
		t.Fatalf("renameReadOnly(junction) = (%v, %v); want (false, ErrReparsePoint)", done, err)
	}
	if err := pruneRotatingBackups(junc, 1); !errors.Is(err, winutil.ErrReparsePoint) {
		t.Fatalf("pruneRotatingBackups(junction) = %v; want ErrReparsePoint", err)
	}
}
