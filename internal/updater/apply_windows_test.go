//go:build windows

package updater

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestApplyBinaryRejectsSymlinkTarget(t *testing.T) {
	dir := t.TempDir()
	realTarget := filepath.Join(dir, "real.exe")
	staged := filepath.Join(dir, "staged.exe")
	linkTarget := filepath.Join(dir, ExpectedAssetName)

	data := []byte("fake-exe")
	if err := os.WriteFile(realTarget, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realTarget, linkTarget); err != nil {
		t.Skipf("symlink creation not permitted in this environment: %v", err)
	}
	if err := ApplyBinary(linkTarget, staged, sha256Hex(data)); err == nil {
		t.Fatal("expected symlink target to be rejected")
	}
}

func TestApplyBinaryRejectsSymlinkOldBackup(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, ExpectedAssetName)
	staged := filepath.Join(dir, "staged.exe")
	realOld := filepath.Join(dir, "real-old.exe")
	oldLink := target + ".old"

	data := []byte("new-exe")
	if err := os.WriteFile(target, []byte("old-exe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(realOld, []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realOld, oldLink); err != nil {
		t.Skipf("symlink creation not permitted in this environment: %v", err)
	}
	if err := ApplyBinary(target, staged, sha256Hex(data)); err == nil {
		t.Fatal("expected symlink .old backup to be rejected")
	}
	got, err := os.ReadFile(realOld)
	if err != nil || string(got) != "keep-me" {
		t.Fatalf("symlink target was touched: %q err=%v", got, err)
	}
}

func TestRelaunchUpdatedValidationAndRun(t *testing.T) {
	if err := RelaunchUpdated("relative.exe", nil); err == nil {
		t.Fatal("expected error for relative path")
	}
	if err := RelaunchUpdated(filepath.Join(t.TempDir(), "missing.exe"), nil); err == nil {
		t.Fatal("expected error for missing executable")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := RelaunchUpdated(self, []string{"-test.list=^$"}); err != nil {
		t.Fatalf("RelaunchUpdated failed: %v", err)
	}
}

func TestApplyBinaryRegressionsH06M09(t *testing.T) {
	t.Run("H06 rejects NTFS ADS target path", func(t *testing.T) {
		dir := t.TempDir()
		ads := filepath.Join(dir, "app.exe:stream.exe")
		if err := validateTargetExe(ads); err == nil || !strings.Contains(err.Error(), "alternate data stream") {
			t.Fatalf("expected ADS rejection, got %v", err)
		}
	})

	t.Run("H06 rejects junction ancestor on staged and ignores on cleanup", func(t *testing.T) {
		root := t.TempDir()
		realDir := filepath.Join(root, "real")
		linkDir := filepath.Join(root, "junc")
		if err := os.MkdirAll(realDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("cmd", "/C", "mklink", "/J", linkDir, realDir).CombinedOutput(); err != nil {
			t.Skipf("junction creation not permitted: %v (%s)", err, string(out))
		}
		t.Cleanup(func() { _ = os.Remove(linkDir) })

		data := []byte("staged-data")
		realStaged := filepath.Join(realDir, "staged.exe")
		juncStaged := filepath.Join(linkDir, "staged.exe")
		if err := os.WriteFile(realStaged, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := VerifyFileSHA256(juncStaged, sha256Hex(data)); err == nil {
			t.Fatal("expected VerifyFileSHA256 to reject junction ancestor")
		}
		target := filepath.Join(root, ExpectedAssetName)
		if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := ApplyBinary(target, juncStaged, sha256Hex(data)); err == nil {
			t.Fatal("expected ApplyBinary to reject junction ancestor on staged")
		}
		realOld := filepath.Join(realDir, "app.exe.old")
		if err := os.WriteFile(realOld, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		CleanupOldBinary(filepath.Join(linkDir, "app.exe"))
		if _, err := os.Lstat(realOld); err != nil {
			t.Fatalf("CleanupOldBinary should have ignored junction ancestor: %v", err)
		}
	})

	t.Run("H06 preserves custom protected DACL across ApplyBinary", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, ExpectedAssetName)
		staged := filepath.Join(dir, "staged.exe")
		newData := []byte("new-binary-dacl")
		if err := os.WriteFile(target, []byte("old-binary"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(staged, newData, 0o600); err != nil {
			t.Fatal(err)
		}
		sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;OW)(A;;FRFX;;;WD)")
		if err != nil {
			t.Fatal(err)
		}
		dacl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		if err := windows.SetNamedSecurityInfo(
			target,
			windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
			nil, nil, dacl, nil,
		); err != nil {
			t.Skipf("SetNamedSecurityInfo unsupported on this volume/env: %v", err)
		}
		if err := ApplyBinary(target, staged, sha256Hex(newData)); err != nil {
			t.Fatalf("ApplyBinary: %v", err)
		}
		gotSD, err := windows.GetNamedSecurityInfo(target, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		ctrl, _, err := gotSD.Control()
		if err != nil || ctrl&windows.SE_DACL_PROTECTED == 0 {
			t.Fatalf("expected protected DACL preserved, ctrl=0x%x err=%v", ctrl, err)
		}
	})

	t.Run("M09 swapBinaryFiles retries transient sharing violation", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, ExpectedAssetName)
		staged := filepath.Join(dir, "staged.exe")
		newData := []byte("new-retry-bin")
		if err := os.WriteFile(target, []byte("old-bin"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(staged, newData, 0o600); err != nil {
			t.Fatal(err)
		}
		origRename := renameFile
		origDelays := renameRetryDelays
		origSleep := sleepFn
		t.Cleanup(func() {
			renameFile = origRename
			renameRetryDelays = origDelays
			sleepFn = origSleep
		})
		renameRetryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
		var sleeps int
		sleepFn = func(time.Duration) { sleeps++ }
		var calls int
		renameFile = func(oldpath, newpath string) error {
			calls++
			if calls == 2 {
				return windows.ERROR_SHARING_VIOLATION
			}
			if calls == 3 {
				return windows.ERROR_ACCESS_DENIED
			}
			return origRename(oldpath, newpath)
		}
		if err := ApplyBinary(target, staged, sha256Hex(newData)); err != nil {
			t.Fatalf("ApplyBinary should succeed after transient retries: %v", err)
		}
		if sleeps != 2 {
			t.Fatalf("expected 2 retry sleeps, got %d", sleeps)
		}
		got, _ := os.ReadFile(target)
		if string(got) != string(newData) {
			t.Fatalf("got %q, want %q", got, newData)
		}
	})

	t.Run("M09 NeedsElevation rejects relative UNC control-char and unsafe ancestors", func(t *testing.T) {
		for _, bad := range []string{"", "relative.exe", `\\server\share\app.exe`, `C:\dir\app.exe` + "\n"} {
			if !NeedsElevation(bad) {
				t.Errorf("expected NeedsElevation(%q)=true", bad)
			}
		}
		origAnc := checkNoSymAncest
		t.Cleanup(func() { checkNoSymAncest = origAnc })
		checkNoSymAncest = func(string) error { return errors.New("unsafe ancestor") }
		if !NeedsElevation(filepath.Join(t.TempDir(), ExpectedAssetName)) {
			t.Fatal("expected NeedsElevation=true on unsafe ancestor")
		}
	})
}
