//go:build windows

package hosts

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

func TestWindowsSysDirAndProgramData(t *testing.T) {
	t.Setenv("ProgramData", `D:\PData`)
	if got := ProtectedBackupDir(); got != filepath.Join(`D:\PData`, "Spotify-ipfinder") {
		t.Fatalf("ProtectedBackupDir = %q", got)
	}
	t.Setenv("ProgramData", "")
	if got := ProtectedBackupDir(); got != filepath.Join(`C:\ProgramData`, "Spotify-ipfinder") {
		t.Fatalf("ProtectedBackupDir fallback = %q", got)
	}
	sd := systemDir()
	if sd == "" || !strings.Contains(strings.ToLower(sd), "system32") {
		t.Fatalf("systemDir = %q", sd)
	}
}

func TestEnsureProtectedDir_WindowsDACL(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "prot")
	if err := EnsureProtectedDir(dir); err != nil {
		t.Fatalf("EnsureProtectedDir: %v", err)
	}
	// Restore inherited DACL on cleanup so non-admin test runner can remove t.TempDir().
	t.Cleanup(func() {
		dirPtr, err := syscall.UTF16PtrFromString(dir)
		if err != nil {
			return
		}
		_, _, _ = procSetNamedSecurityInfoW.Call(
			uintptr(unsafe.Pointer(dirPtr)),
			seFileObject,
			daclSecurityInformation|0x20000000, // UNPROTECTED_DACL_SECURITY_INFORMATION
			0, 0, 0, 0,
		)
		_ = os.RemoveAll(dir)
	})
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || isReparsePoint(info) {
		t.Fatalf("unexpected protected dir state: %v, %v", info, err)
	}
}
