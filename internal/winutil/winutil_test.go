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

func TestSharedHelpers(t *testing.T) {
	t.Parallel()
	for _, yes := range []string{`\\server\share`, `//server/share`, `\/server\share`, `/\server\share`, `\\?\C:\Windows`} {
		if !IsUNCPath(yes) {
			t.Errorf("IsUNCPath(%q) = false; want true", yes)
		}
	}
	for _, no := range []string{"", `\`, `/`, `C:\Windows`, "/etc/hosts", "relative/path"} {
		if IsUNCPath(no) {
			t.Errorf("IsUNCPath(%q) = true; want false", no)
		}
	}
	if AppDirName != "Spotify-ipfinder" || UTF8BOM != "\xef\xbb\xbf" {
		t.Errorf("unexpected shared constants: AppDirName=%q UTF8BOM=%q", AppDirName, UTF8BOM)
	}
	for _, validSID := range []string{"S-1-5-18", "S-1-5-32-544", "S-1-5-21-123456-789012-345678-1001"} {
		if !IsValidSID(validSID) {
			t.Errorf("IsValidSID(%q) = false; want true", validSID)
		}
	}
	for _, badSID := range []string{"", "S-2-5-18", "S-1-5", "S-1-5-", "S-1-5-abc", "S-1-5-18;D:", "S-1-5-" + strings.Repeat("1", 190)} {
		if IsValidSID(badSID) {
			t.Errorf("IsValidSID(%q) = true; want false", badSID)
		}
	}
	for _, bad := range []string{"a\x00b", "a\nb", "a\tb", "a\x1fb", "a\x7fb", "a\u0080b", "a\u009fb"} {
		if !HasControlChars(bad) {
			t.Errorf("HasControlChars(%q) = false; want true", bad)
		}
	}
	for _, ok := range []string{"", "hello world", `C:\Users\Иван\Spotify.exe`, "https://github.com/test"} {
		if HasControlChars(ok) {
			t.Errorf("HasControlChars(%q) = true; want false", ok)
		}
	}
	if got := JoinWindowsPath(` C:\Windows\ `, "System32/", "", `\drivers\etc`, "hosts"); got != `C:\Windows\System32\drivers\etc\hosts` {
		t.Errorf("JoinWindowsPath = %q", got)
	}
	if got := JoinWindowsPath("", "taskkill.exe"); got != "taskkill.exe" {
		t.Errorf("JoinWindowsPath empty base = %q", got)
	}
	if got := ResolveSystemDir(func() (string, error) { return `E:\Win\System32\`, nil }, `D:\Other`); got != `E:\Win\System32` {
		t.Errorf("ResolveSystemDir API = %q", got)
	}
	if got := ResolveSystemDir(func() (string, error) { return "", errors.New("fail") }, `D:\Win`); got != `D:\Win\System32` {
		t.Errorf("ResolveSystemDir fallback = %q", got)
	}
	if got := ResolveSystemDir(nil, ""); got != `C:\Windows\System32` {
		t.Errorf("ResolveSystemDir default = %q", got)
	}
	for _, badRoot := range []string{"   ", `\\server\share`, `/\server\share`, `relative\Win`, `C:\Windows\..\evil`, "C:\\Win\x00"} {
		if got := ResolveSystemDir(nil, badRoot); got != `C:\Windows\System32` {
			t.Errorf("ResolveSystemDir(%q) = %q; want default C:\\Windows\\System32", badRoot, got)
		}
	}
	if !PathsEqual(`a/b/../c.exe`, `a/c.exe`) {
		t.Error("PathsEqual should match cleaned paths")
	}
	if runtime.GOOS == "windows" && !PathsEqual(`C:\Windows\Explorer.EXE`, `c:\windows\explorer.exe`) {
		t.Error("PathsEqual should be case-insensitive on Windows")
	}
}

func TestFormatCommandLine(t *testing.T) {
	t.Parallel()
	cases := []struct {
		args []string
		want string
	}{
		{nil, ""},
		{[]string{}, ""},
		{[]string{"simple", "--flag"}, "simple --flag"},
		{[]string{""}, `""`},
		{[]string{`C:\Program Files\Spotify\Spotify.exe`}, `"C:\Program Files\Spotify\Spotify.exe"`},
		{[]string{`a"b`, `trail\`, `trail space\`, `pre\"q`}, `"a\"b" trail\ "trail space\\" "pre\\\"q"`},
	}
	for _, tc := range cases {
		if got := FormatCommandLine(tc.args); got != tc.want {
			t.Errorf("FormatCommandLine(%q) = %q; want %q", tc.args, got, tc.want)
		}
	}
}
