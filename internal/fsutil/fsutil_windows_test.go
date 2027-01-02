//go:build windows

package fsutil

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

func TestReparseRejection_Windows(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(realDir, "secret.txt")
	if err := os.WriteFile(target, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	junc := filepath.Join(dir, "junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, realDir).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
	}
	through := filepath.Join(junc, "secret.txt")
	if _, _, err := OpenRegularFileLimited(through, 1024); !errors.Is(err, winutil.ErrReparsePoint) {
		t.Errorf("OpenRegularFileLimited(junction) = %v; want ErrReparsePoint", err)
	}
	if err := CheckReplaceTarget(through); !errors.Is(err, winutil.ErrReparsePoint) {
		t.Errorf("CheckReplaceTarget(junction) = %v; want ErrReparsePoint", err)
	}
	if err := AtomicWriteFile(through, []byte("x"), AtomicWriteOptions{}); !errors.Is(err, winutil.ErrReparsePoint) {
		t.Errorf("AtomicWriteFile(junction) = %v; want ErrReparsePoint", err)
	}
}

func TestIsTransientRenameErr_Windows(t *testing.T) {
	t.Parallel()
	for _, err := range []error{
		os.ErrPermission,
		windows.ERROR_SHARING_VIOLATION,
		windows.ERROR_LOCK_VIOLATION,
		windows.ERROR_ACCESS_DENIED,
	} {
		if !isTransientRenameErr(err) {
			t.Errorf("expected transient for %v", err)
		}
	}
	if isTransientRenameErr(windows.ERROR_FILE_NOT_FOUND) {
		t.Error("ERROR_FILE_NOT_FOUND must not be transient")
	}
}

func TestSetFileReadOnlyAttr_Windows(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f := filepath.Join(dir, "attr.txt")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := clearReadOnly(f, 0o600); err != nil {
		t.Fatalf("clearReadOnly no-op failed: %v", err)
	}
	if err := restoreReadOnly(f, 0o400); err != nil {
		t.Fatalf("restoreReadOnly failed: %v", err)
	}
	if err := restoreReadOnly(f, 0o400); err != nil {
		t.Fatalf("restoreReadOnly no-op failed: %v", err)
	}
	if err := clearReadOnly(f, 0o400); err != nil {
		t.Fatalf("clearReadOnly failed: %v", err)
	}
	if err := clearReadOnly(filepath.Join(dir, "missing.txt"), 0o400); err == nil {
		t.Error("expected error for missing file")
	}
	if err := clearReadOnly("bad\x00path", 0o400); err == nil {
		t.Error("expected error for NUL path")
	}
}
