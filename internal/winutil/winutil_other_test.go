//go:build !windows

package winutil

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOtherPlatformStubs(t *testing.T) {
	t.Parallel()

	if err := EnableSafeDLLSearch(); err != nil {
		t.Fatalf("EnableSafeDLLSearch = %v; want nil", err)
	}
	if dir, err := SystemDirectory(); err != nil || dir != "" {
		t.Fatalf("SystemDirectory = (%q, %v); want (\"\", nil)", dir, err)
	}
	if pf, err := KnownFolderProgramFiles(); pf != "" || !errors.Is(err, errUnsupportedPlatform) {
		t.Fatalf("KnownFolderProgramFiles = (%q, %v); want errUnsupportedPlatform", pf, err)
	}
	if pd, err := KnownFolderProgramData(); pd != "" || !errors.Is(err, errUnsupportedPlatform) {
		t.Fatalf("KnownFolderProgramData = (%q, %v); want errUnsupportedPlatform", pd, err)
	}
	if sid, err := CurrentUserSID(); sid != "" || !errors.Is(err, errUnsupportedPlatform) {
		t.Fatalf("CurrentUserSID = (%q, %v); want errUnsupportedPlatform", sid, err)
	}
	if err := LaunchDeElevated("/bin/true", nil, "/tmp"); !errors.Is(err, errUnsupportedPlatform) {
		t.Fatalf("LaunchDeElevated = %v; want errUnsupportedPlatform", err)
	}
	if got := DecodeOEM([]byte("hello-oem")); got != "hello-oem" {
		t.Fatalf("DecodeOEM = %q; want hello-oem", got)
	}
	if got := IsElevated(); got != (os.Geteuid() == 0) {
		t.Fatalf("IsElevated = %v; want %v", got, os.Geteuid() == 0)
	}
	if err := ApplyProtectedSDDL("/tmp/ignored", "D:P"); err != nil {
		t.Fatalf("ApplyProtectedSDDL = %v; want nil", err)
	}
	if err := ApplyProtectedSDDL("", "D:P"); err == nil {
		t.Fatal("ApplyProtectedSDDL(empty) = nil; want error")
	}
	if err := CopyFileDACL("/tmp/src", "/tmp/dst"); err != nil {
		t.Fatalf("CopyFileDACL = %v; want nil", err)
	}
	if err := CopyFileDACL("", "/tmp/dst"); err == nil {
		t.Fatal("CopyFileDACL(empty src) = nil; want error")
	}
	if err := CopyFileDACL("/tmp/src", "a\x00b"); err == nil {
		t.Fatal("CopyFileDACL(NUL dst) = nil; want error")
	}
	HideConsoleCmd(nil)
	if got := EffectiveSystemDir(); got == "" {
		t.Fatal("EffectiveSystemDir returned empty string")
	}
	if err := LaunchDetached("/bin/true", nil); !errors.Is(err, errUnsupportedPlatform) {
		t.Fatalf("LaunchDetached = %v; want errUnsupportedPlatform", err)
	}
}

func TestIsReparsePoint_Other(t *testing.T) {
	t.Parallel()

	if _, err := IsReparsePoint(""); err == nil {
		t.Fatal("expected error for empty path")
	}
	if _, err := IsReparsePoint("a\x00b"); err == nil {
		t.Fatal("expected error for NUL byte path")
	}

	base := t.TempDir()
	missing := filepath.Join(base, "missing")
	if _, err := IsReparsePoint(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("IsReparsePoint(missing) = %v; want os.ErrNotExist", err)
	}

	reg := filepath.Join(base, "regular.txt")
	if err := os.WriteFile(reg, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rp, err := IsReparsePoint(reg); err != nil || rp {
		t.Fatalf("IsReparsePoint(regular) = (%v, %v); want (false, nil)", rp, err)
	}

	sub := filepath.Join(base, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if rp, err := IsReparsePoint(sub); err != nil || rp {
		t.Fatalf("IsReparsePoint(dir) = (%v, %v); want (false, nil)", rp, err)
	}

	fileLink := filepath.Join(base, "file.link")
	if err := os.Symlink(reg, fileLink); err != nil {
		t.Fatal(err)
	}
	if rp, err := IsReparsePoint(fileLink); err != nil || !rp {
		t.Fatalf("IsReparsePoint(file symlink) = (%v, %v); want (true, nil)", rp, err)
	}

	dirLink := filepath.Join(base, "dir.link")
	if err := os.Symlink(sub, dirLink); err != nil {
		t.Fatal(err)
	}
	if rp, err := IsReparsePoint(dirLink); err != nil || !rp {
		t.Fatalf("IsReparsePoint(dir symlink) = (%v, %v); want (true, nil)", rp, err)
	}
	if err := CheckNoSymlinkAncestors(filepath.Join(dirLink, "nested", "leaf.json")); !errors.Is(err, ErrReparsePoint) {
		t.Fatalf("CheckNoSymlinkAncestors(through symlink) = %v; want ErrReparsePoint", err)
	}
}

func TestEnsureAdminOwnedDir_Other(t *testing.T) {
	t.Parallel()

	if err := EnsureAdminOwnedDir("", false); err == nil {
		t.Fatal("expected error for empty dir")
	}

	base := t.TempDir()
	privateDir := filepath.Join(base, "private", "nested")
	if err := EnsureAdminOwnedDir(privateDir, false); err != nil {
		t.Fatalf("EnsureAdminOwnedDir(userReadOnly=false): %v", err)
	}
	info, err := os.Lstat(privateDir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("privateDir stat = (%v, %v); want owner-only dir", info, err)
	}
	if err := EnsureAdminOwnedDir(privateDir, false); err != nil {
		t.Fatalf("EnsureAdminOwnedDir(existing): %v", err)
	}

	roDir := filepath.Join(base, "readable")
	if err := EnsureAdminOwnedDir(roDir, true); err != nil {
		t.Fatalf("EnsureAdminOwnedDir(userReadOnly=true): %v", err)
	}
	roInfo, err := os.Lstat(roDir)
	if err != nil || !roInfo.IsDir() || roInfo.Mode().Perm()&0o022 != 0 {
		t.Fatalf("roDir stat = (%v, %v); want non-group/world-writable dir", roInfo, err)
	}

	linkDir := filepath.Join(base, "linkdir")
	if err := os.Symlink(roDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if err := EnsureAdminOwnedDir(linkDir, false); !errors.Is(err, ErrReparsePoint) {
		t.Fatalf("EnsureAdminOwnedDir(symlink) = %v; want ErrReparsePoint", err)
	}
	if err := EnsureAdminOwnedDir(filepath.Join(linkDir, "child"), false); !errors.Is(err, ErrReparsePoint) {
		t.Fatalf("EnsureAdminOwnedDir(symlink ancestor) = %v; want ErrReparsePoint", err)
	}

	regFile := filepath.Join(base, "regular.txt")
	if err := os.WriteFile(regFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureAdminOwnedDir(regFile, false); err == nil {
		t.Fatal("EnsureAdminOwnedDir must reject existing regular file")
	}
	if err := EnsureAdminOwnedDir(filepath.Join(regFile, "child"), false); err == nil {
		t.Fatal("EnsureAdminOwnedDir must fail when parent is a regular file")
	}
}

func TestVerifyAdminOwnedFile_Other(t *testing.T) {
	t.Parallel()

	if err := VerifyAdminOwnedFile(""); err == nil {
		t.Fatal("expected error for empty path")
	}

	base := t.TempDir()
	reg := filepath.Join(base, "hosts.orig.backup")
	if err := os.WriteFile(reg, []byte("127.0.0.1 localhost\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyAdminOwnedFile(reg); err != nil {
		t.Fatalf("VerifyAdminOwnedFile(regular) = %v; want nil", err)
	}

	if err := VerifyAdminOwnedFile(filepath.Join(base, "missing.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("VerifyAdminOwnedFile(missing) = %v; want os.ErrNotExist", err)
	}
	if err := VerifyAdminOwnedFile(base); err == nil {
		t.Fatal("VerifyAdminOwnedFile must reject directories")
	}

	fileLink := filepath.Join(base, "backup.link")
	if err := os.Symlink(reg, fileLink); err != nil {
		t.Fatal(err)
	}
	if err := VerifyAdminOwnedFile(fileLink); !errors.Is(err, ErrReparsePoint) {
		t.Fatalf("VerifyAdminOwnedFile(symlink) = %v; want ErrReparsePoint", err)
	}

	sub := filepath.Join(base, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	subFile := filepath.Join(sub, "f.txt")
	if err := os.WriteFile(subFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(base, "sub.link")
	if err := os.Symlink(sub, dirLink); err != nil {
		t.Fatal(err)
	}
	if err := VerifyAdminOwnedFile(filepath.Join(dirLink, "f.txt")); !errors.Is(err, ErrReparsePoint) {
		t.Fatalf("VerifyAdminOwnedFile(symlink ancestor) = %v; want ErrReparsePoint", err)
	}
}
