package winutil

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCheckNoSymlinkAncestors_Validation(t *testing.T) {
	t.Parallel()
	if err := CheckNoSymlinkAncestors(""); err == nil {
		t.Fatal("expected error for empty path")
	}
	if err := CheckNoSymlinkAncestors("a\x00b"); err == nil {
		t.Fatal("expected error for NUL byte path")
	}

	dir := t.TempDir()
	existing := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(existing, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckNoSymlinkAncestors(existing); err != nil {
		t.Fatalf("CheckNoSymlinkAncestors(existing) = %v; want nil", err)
	}
	missing := filepath.Join(dir, "not-yet", "child.json")
	if err := CheckNoSymlinkAncestors(missing); err != nil {
		t.Fatalf("CheckNoSymlinkAncestors(missing leaf) = %v; want nil", err)
	}
}

func TestCheckNoSymlinkAncestors_RejectsReparseAndErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(dir, "sub", "leaf.txt")

	err := checkNoSymlinkAncestorsWith(target, func(p string) (bool, error) {
		if filepath.Clean(p) == filepath.Clean(dir) {
			return true, nil
		}
		return false, os.ErrNotExist
	})
	if !errors.Is(err, ErrReparsePoint) {
		t.Fatalf("got %v; want ErrReparsePoint", err)
	}

	boom := errors.New("access denied")
	err = checkNoSymlinkAncestorsWith(target, func(p string) (bool, error) {
		if filepath.Clean(p) == filepath.Clean(dir) {
			return false, boom
		}
		return false, os.ErrNotExist
	})
	if !errors.Is(err, boom) {
		t.Fatalf("got %v; want wrapped boom", err)
	}
}

func TestDecodeOEM_Basic(t *testing.T) {
	t.Parallel()
	if got := DecodeOEM(nil); got != "" {
		t.Fatalf("DecodeOEM(nil) = %q; want empty", got)
	}
	if got := DecodeOEM([]byte("hello world")); got != "hello world" {
		t.Fatalf("DecodeOEM(ascii) = %q; want hello world", got)
	}
}

func TestCrossPlatformBasics(t *testing.T) {
	t.Parallel()
	if err := EnableSafeDLLSearch(); err != nil {
		t.Fatalf("EnableSafeDLLSearch: %v", err)
	}
	sysDir, err := SystemDirectory()
	if err != nil {
		t.Fatalf("SystemDirectory: %v", err)
	}
	if runtime.GOOS == "windows" {
		if !strings.Contains(strings.ToLower(sysDir), "system32") {
			t.Fatalf("SystemDirectory = %q; want System32", sysDir)
		}
	} else if sysDir != "" {
		t.Fatalf("non-Windows SystemDirectory = %q; want empty", sysDir)
	}

	f := filepath.Join(t.TempDir(), "regular.txt")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	rp, err := IsReparsePoint(f)
	if err != nil || rp {
		t.Fatalf("IsReparsePoint(regular) = (%v, %v); want (false, nil)", rp, err)
	}
	_, err = IsReparsePoint(filepath.Join(t.TempDir(), "does-not-exist"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("IsReparsePoint(missing) err = %v; want os.ErrNotExist", err)
	}
}

func TestIsUNCPath(t *testing.T) {
	t.Parallel()
	for _, yes := range []string{`\\server\share`, `//server/share`, `\\?\C:\Windows`} {
		if !isUNCPath(yes) {
			t.Errorf("isUNCPath(%q) = false; want true", yes)
		}
	}
	for _, no := range []string{"", `C:\Windows`, "/etc/hosts", "relative/path"} {
		if isUNCPath(no) {
			t.Errorf("isUNCPath(%q) = true; want false", no)
		}
	}
}
