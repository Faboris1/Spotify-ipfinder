//go:build windows

package elevate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

var (
	procGetNamedSecurityInfoW = advapi32.NewProc("GetNamedSecurityInfoW")
	procConvertSDToStringSDW  = advapi32.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW")
)

func readDirDACLSDDL(t *testing.T, dir string) string {
	t.Helper()
	dirPtr, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatalf("UTF16PtrFromString(%q): %v", dir, err)
	}
	var dacl, sd uintptr
	ret, _, _ := procGetNamedSecurityInfoW.Call(
		uintptr(unsafe.Pointer(dirPtr)),
		seFileObject,
		daclSecurityInformation,
		0,
		0,
		uintptr(unsafe.Pointer(&dacl)),
		0,
		uintptr(unsafe.Pointer(&sd)),
	)
	if ret != 0 || sd == 0 {
		t.Fatalf("GetNamedSecurityInfoW(%q): %v", dir, syscall.Errno(ret))
	}
	defer func() { _, _, _ = procLocalFree.Call(sd) }()

	var strPtr *uint16
	r1, _, callErr := procConvertSDToStringSDW.Call(
		sd,
		sddlRevision1,
		daclSecurityInformation,
		uintptr(unsafe.Pointer(&strPtr)),
		0,
	)
	if r1 == 0 || strPtr == nil {
		t.Fatalf("ConvertSecurityDescriptorToStringSecurityDescriptorW(%q): %v", dir, callErr)
	}
	defer func() { _, _, _ = procLocalFree.Call(uintptr(unsafe.Pointer(strPtr))) }()

	sddl, ok := utf16PtrToBoundedString(strPtr, 4096)
	if !ok {
		t.Fatalf("SDDL for %q exceeded 4096 chars", dir)
	}
	return sddl
}

func TestIsValidWindowsSID(t *testing.T) {
	t.Parallel()
	valid := []string{
		"S-1-5-18",
		"S-1-5-32-544",
		"S-1-5-21-3623811015-3361044348-30300820-1013",
		"S-1-15-2-1",
		"S-1-0-0",
		"S-1-5-" + strings.Repeat("1", maxWindowsSIDLen-len("S-1-5-")),
	}
	for _, sid := range valid {
		if !isValidWindowsSID(sid) {
			t.Errorf("isValidWindowsSID(%q) = false; want true", sid)
		}
	}

	invalid := []string{
		"",
		"S-1-",
		"S-1-5",
		"S-1-5-",
		"S-1--5",
		"S-1-5--18",
		"S-2-5-18",
		"s-1-5-18",
		"S-1-5-18 ",
		" S-1-5-18",
		"S-1-5-18a",
		"S-1-5-21-1)(A;;GA;;;WD",
		"S-1-5-21-1;WD",
		"S-1-5-\u0661\u0668",
		"S-1-5-" + strings.Repeat("1", maxWindowsSIDLen-len("S-1-5-")+1),
	}
	for _, sid := range invalid {
		if isValidWindowsSID(sid) {
			t.Errorf("isValidWindowsSID(%q) = true; want false", sid)
		}
	}
}

func TestBuildHelperDirSDDL(t *testing.T) {
	t.Parallel()
	sid := "S-1-5-21-1000-2000-3000-1001"
	got, err := buildHelperDirSDDL(sid)
	if err != nil {
		t.Fatalf("buildHelperDirSDDL(%q): %v", sid, err)
	}
	want := "D:P(A;OICI;GA;;;SY)(A;OICI;GA;;;BA)(A;OICI;GA;;;S-1-5-21-1000-2000-3000-1001)"
	if got != want {
		t.Fatalf("buildHelperDirSDDL(%q) = %q; want %q", sid, got, want)
	}
	if strings.Contains(got, ";;;OW)") {
		t.Fatalf("SDDL must not grant OWNER RIGHTS (OW): %q", got)
	}
	if _, err := buildHelperDirSDDL("S-1-5-21-1)(A;;GA;;;WD"); err == nil {
		t.Fatal("expected error for SDDL injection attempt")
	}
	if _, err := buildHelperDirSDDL(""); err == nil {
		t.Fatal("expected error for empty SID")
	}
}

func TestCurrentUserSID(t *testing.T) {
	t.Parallel()
	sid, err := currentUserSID()
	if err != nil {
		t.Fatalf("currentUserSID: %v", err)
	}
	if !isValidWindowsSID(sid) {
		t.Fatalf("currentUserSID() = %q; not a valid SID", sid)
	}
}

func TestUTF16PtrToBoundedString(t *testing.T) {
	t.Parallel()
	if _, ok := utf16PtrToBoundedString(nil, maxWindowsSIDLen); ok {
		t.Fatal("expected failure for nil pointer")
	}
	encoded, err := syscall.UTF16FromString("S-1-5-18")
	if err != nil {
		t.Fatalf("UTF16FromString: %v", err)
	}
	if _, ok := utf16PtrToBoundedString(&encoded[0], -1); ok {
		t.Fatal("expected failure for negative maxLen")
	}
	got, ok := utf16PtrToBoundedString(&encoded[0], maxWindowsSIDLen)
	if !ok || got != "S-1-5-18" {
		t.Fatalf("got (%q, %v); want (%q, true)", got, ok, "S-1-5-18")
	}
	if _, ok := utf16PtrToBoundedString(&encoded[0], 4); ok {
		t.Fatal("expected bounded overflow failure for maxLen=4")
	}
}

func expectedSDDLTrustees(sid string) []string {
	trustees := []string{sid}
	switch {
	case strings.HasSuffix(sid, "-500"):
		trustees = append(trustees, "LA")
	case strings.HasSuffix(sid, "-501"):
		trustees = append(trustees, "LG")
	case sid == "S-1-5-18":
		trustees = append(trustees, "SY")
	case sid == "S-1-5-19":
		trustees = append(trustees, "LS")
	case sid == "S-1-5-20":
		trustees = append(trustees, "NS")
	}
	return trustees
}

func assertHelperDirSDDL(t *testing.T, dir, sid string) {
	t.Helper()
	sddl := readDirDACLSDDL(t, dir)
	if !strings.HasPrefix(sddl, "D:P") {
		t.Fatalf("DACL is not protected (missing D:P prefix): %q", sddl)
	}
	for _, forbidden := range []string{"OW", "WD", "BU"} {
		if strings.Contains(sddl, ";;;"+forbidden+")") {
			t.Fatalf("DACL must not contain forbidden trustee %s: %q", forbidden, sddl)
		}
	}
	for _, wantACE := range []string{
		"(A;;FA;;;SY)",
		"(A;OICIIO;GA;;;SY)",
		"(A;;FA;;;BA)",
		"(A;OICIIO;GA;;;BA)",
	} {
		if !strings.Contains(sddl, wantACE) {
			t.Errorf("DACL SDDL %q missing ACE %q", sddl, wantACE)
		}
	}
	trustees := expectedSDDLTrustees(sid)
	for _, tr := range trustees {
		if strings.Contains(sddl, "(A;;FA;;;"+tr+")") && strings.Contains(sddl, "(A;OICIIO;GA;;;"+tr+")") {
			return
		}
	}
	t.Errorf("DACL SDDL %q missing FA+GA ACEs for user SID %q (accepted: %v)", sddl, sid, trustees)
}

func TestRestrictHelperDirAndRoundTrip(t *testing.T) {
	t.Parallel()
	sid, err := currentUserSID()
	if err != nil {
		t.Fatalf("currentUserSID: %v", err)
	}
	dir := filepath.Join(t.TempDir(), "job")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if err := restrictHelperDir(dir); err != nil {
		t.Fatalf("restrictHelperDir: %v", err)
	}
	assertHelperDirSDDL(t, dir, sid)

	resPath := filepath.Join(dir, "apply-result.json")
	in := ElevatedResult{OK: true, Message: "uac-roundtrip", Changed: true}
	if err := WriteJSONAtomic(resPath, in); err != nil {
		t.Fatalf("WriteJSONAtomic: %v", err)
	}
	var out ElevatedResult
	if err := ReadJSONBounded(resPath, DefaultMaxJSONBytes, &out); err != nil {
		t.Fatalf("ReadJSONBounded: %v", err)
	}
	if out != in {
		t.Fatalf("roundtrip = %+v; want %+v", out, in)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("RemoveAll(%q): %v", dir, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dir still exists after RemoveAll: %v", err)
	}
}

func TestRunHelperWithResult_WindowsCleanup(t *testing.T) {
	t.Parallel()
	runtimeDir := t.TempDir()
	var jobDir string
	res, err := RunHelperWithResult(
		runtimeDir,
		"uac",
		func(args []string, _ time.Duration) (int, error) {
			jobDir = filepath.Dir(args[0])
			if err := WriteJSONAtomic(args[1], ElevatedResult{OK: true, Message: "ok", Changed: true}); err != nil {
				return -1, err
			}
			return 0, nil
		},
		func(reqPath, resPath string) []string { return []string{reqPath, resPath} },
		ElevatedActionRequest{FlushDNS: true},
		5*time.Second,
	)
	if err != nil {
		t.Fatalf("RunHelperWithResult: %v", err)
	}
	if !res.OK || !res.Changed || res.Message != "ok" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if _, err := os.Stat(jobDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temp job dir %q leaked: %v", jobDir, err)
	}
}

func TestTokenUserAndApplySDDL_Errors(t *testing.T) {
	t.Parallel()
	if _, err := tokenUserSID(0); err == nil {
		t.Error("expected error for invalid token handle")
	}
	if _, err := sidPtrToString(0); err == nil {
		t.Error("expected error for nil SID pointer")
	}
	if err := applyProtectedSDDL(t.TempDir(), "D:P(A;;GA;;;INVALID)"); err == nil {
		t.Error("expected error for invalid SDDL")
	}
	if err := applyProtectedSDDL(filepath.Join(t.TempDir(), "missing"), "D:P(A;OICI;GA;;;SY)"); err == nil {
		t.Error("expected error for missing directory")
	}
	if err := applyProtectedSDDL("bad\x00dir", "D:P(A;OICI;GA;;;SY)"); err == nil {
		t.Error("expected error for NUL byte in dir")
	}
	if err := applyProtectedSDDL(t.TempDir(), "bad\x00sddl"); err == nil {
		t.Error("expected error for NUL byte in SDDL")
	}
	if err := applyProtectedSDDL(t.TempDir(), "S:(ML;;NW;;;LW)"); err == nil {
		t.Error("expected error when DACL is absent")
	}
	// Exercise restrictHelperDir error propagation and isReparsePoint non-Win32 branch.
	if err := restrictHelperDir(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("expected restrictHelperDir error for missing directory")
	}
	info, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatalf("Stat temp dir: %v", err)
	}
	if isReparsePoint(info) {
		t.Error("expected normal temp dir not to be a reparse point")
	}
	if isReparsePoint(nonWin32FileInfo{FileInfo: info}) {
		t.Error("expected non-Win32 FileInfo not to be a reparse point")
	}
}

type nonWin32FileInfo struct {
	os.FileInfo
}

func (nonWin32FileInfo) Sys() any { return nil }
