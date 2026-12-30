//go:build windows

package updater

import (
	"os"
	"path/filepath"
	"testing"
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
