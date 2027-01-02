//go:build windows

package winutil

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestKnownFoldersIgnoreEnvOverrides(t *testing.T) {
	t.Setenv("ProgramFiles", `Z:\FakeProgramFiles`)
	t.Setenv("ProgramData", `Z:\FakeProgramData`)

	pf, err := KnownFolderProgramFiles()
	if err != nil {
		t.Fatalf("KnownFolderProgramFiles: %v", err)
	}
	if pf == "" || !filepath.IsAbs(pf) || strings.HasPrefix(strings.ToLower(pf), `z:\fake`) {
		t.Fatalf("KnownFolderProgramFiles trusted env var or invalid: %q", pf)
	}

	pd, err := KnownFolderProgramData()
	if err != nil {
		t.Fatalf("KnownFolderProgramData: %v", err)
	}
	if pd == "" || !filepath.IsAbs(pd) || strings.HasPrefix(strings.ToLower(pd), `z:\fake`) {
		t.Fatalf("KnownFolderProgramData trusted env var or invalid: %q", pd)
	}
}

func TestKnownFolderHelperFailClosed(t *testing.T) {
	t.Parallel()
	boom := errors.New("shell32 error")
	if _, err := resolveKnownFolder(func() (string, error) { return "", boom }, "ProgramFiles"); !errors.Is(err, boom) {
		t.Fatalf("got %v; want boom", err)
	}
	for _, bad := range []string{"", "   ", "relative\\path", `\\server\share`} {
		if _, err := resolveKnownFolder(func() (string, error) { return bad, nil }, "ProgramData"); err == nil {
			t.Errorf("expected error for invalid known folder %q", bad)
		}
	}
}

func TestIsReparsePoint_Junction(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(base, "junc")
	cmd := exec.Command("cmd", "/c", "mklink", "/J", junction, realDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
	}
	rp, err := IsReparsePoint(junction)
	if err != nil || !rp {
		t.Fatalf("IsReparsePoint(junction) = (%v, %v); want (true, nil)", rp, err)
	}
	err = CheckNoSymlinkAncestors(filepath.Join(junction, "nested", "file.json"))
	if !errors.Is(err, ErrReparsePoint) {
		t.Fatalf("CheckNoSymlinkAncestors through junction = %v; want ErrReparsePoint", err)
	}
}

func TestDecodeOEM_CP866(t *testing.T) {
	t.Parallel()
	// CP866 bytes for "Привет"
	cp866 := []byte{0x8F, 0xE0, 0xA8, 0xA2, 0xA5, 0xE2}
	if got := decodeWithCodePage(866, cp866); got != "Привет" {
		t.Fatalf("decodeWithCodePage(866) = %q; want Привет", got)
	}
	if got := decodeWithCodePage(866, nil); got != "" {
		t.Fatalf("decodeWithCodePage(nil) = %q; want empty", got)
	}
}

func TestAdminDirSDDL_ValidOnWindows(t *testing.T) {
	t.Parallel()
	for _, userRO := range []bool{false, true} {
		sddl := adminDirSDDL(userRO)
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			t.Fatalf("SecurityDescriptorFromString(%q): %v", sddl, err)
		}
		if _, _, err := sd.DACL(); err != nil {
			t.Fatalf("sd.DACL(%q): %v", sddl, err)
		}
	}
}

func TestEnsureAdminOwnedDir_BehaviorAndSeams(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "admin-dir")

	if !IsElevated() {
		err := EnsureAdminOwnedDir(dir, true)
		if !errors.Is(err, ErrNotElevated) {
			t.Fatalf("non-admin EnsureAdminOwnedDir = %v; want ErrNotElevated", err)
		}
	} else {
		if err := EnsureAdminOwnedDir(dir, true); err != nil {
			t.Fatalf("elevated EnsureAdminOwnedDir: %v", err)
		}
		// Calling again on the Admin-owned dir must succeed.
		if err := EnsureAdminOwnedDir(dir, false); err != nil {
			t.Fatalf("elevated EnsureAdminOwnedDir re-check: %v", err)
		}
	}

	adminSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	systemSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		t.Fatal(err)
	}
	usersSID, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatal(err)
	}

	builtinAdminSID := localBuiltinAdminSID()
	if builtinAdminSID == nil || !strings.HasSuffix(builtinAdminSID.String(), "-500") {
		t.Fatalf("localBuiltinAdminSID = %v; want local machine RID -500 SID", builtinAdminSID)
	}
	domainSID, err := localAccountDomainSID()
	if err != nil || domainSID == nil {
		t.Fatalf("localAccountDomainSID = (%v, %v); want valid domain SID", domainSID, err)
	}
	localUserSID, err := windows.StringToSid(domainSID.String() + "-1001")
	if err != nil {
		t.Fatalf("StringToSid(local -1001): %v", err)
	}
	foreignAdminSID, err := windows.StringToSid("S-1-5-21-1111111111-2222222222-3333333333-500")
	if err != nil {
		t.Fatalf("StringToSid(foreign -500): %v", err)
	}

	if !isTrustedOwnerSID(adminSID, adminSID, systemSID, builtinAdminSID) {
		t.Error("adminSID should be trusted")
	}
	if !isTrustedOwnerSID(systemSID, adminSID, systemSID, builtinAdminSID) {
		t.Error("systemSID should be trusted")
	}
	if !isTrustedOwnerSID(builtinAdminSID, adminSID, systemSID, builtinAdminSID) {
		t.Error("local built-in Administrator SID (-500) should be trusted")
	}
	if isTrustedOwnerSID(builtinAdminSID, adminSID, systemSID, nil) {
		t.Error("built-in Administrator SID must NOT be trusted when local SID resolution fails (fail closed)")
	}
	if isTrustedOwnerSID(localUserSID, adminSID, systemSID, builtinAdminSID) {
		t.Error("local non-admin user SID (-1001) must NOT be trusted")
	}
	if isTrustedOwnerSID(foreignAdminSID, adminSID, systemSID, builtinAdminSID) {
		t.Error("foreign domain -500 SID must NOT be trusted")
	}
	if isTrustedOwnerSID(usersSID, adminSID, systemSID, builtinAdminSID) {
		t.Error("usersSID must NOT be trusted")
	}
	if isTrustedOwnerSID(nil, adminSID, systemSID, builtinAdminSID) {
		t.Error("nil SID must NOT be trusted")
	}

	// Verify localBuiltinAdminSIDWith error propagation.
	boom := errors.New("lsa error")
	if _, err := localBuiltinAdminSIDWith(func() (*windows.SID, error) { return nil, boom }, windows.CreateWellKnownDomainSid); !errors.Is(err, boom) {
		t.Errorf("localBuiltinAdminSIDWith(domain err) = %v; want boom", err)
	}
	if _, err := localBuiltinAdminSIDWith(
		func() (*windows.SID, error) { return domainSID, nil },
		func(windows.WELL_KNOWN_SID_TYPE, *windows.SID) (*windows.SID, error) { return nil, boom },
	); !errors.Is(err, boom) {
		t.Errorf("localBuiltinAdminSIDWith(create err) = %v; want boom", err)
	}

	// Test injected seam for elevated success, pre-existing untrusted owner, and mkdir error.
	var calledUserRO bool
	ops := adminDirOps{
		checkAncestors: func(string) error { return nil },
		isElevated:     func() bool { return true },
		mkdir:          func(string, bool) error { return nil },
		secureDir: func(_ string, userRO bool) error {
			calledUserRO = userRO
			return nil
		},
	}
	if err := ensureAdminOwnedDirWith(dir, true, ops); err != nil {
		t.Fatalf("seam success failed: %v", err)
	}
	if !calledUserRO {
		t.Error("expected userReadOnly=true forwarded")
	}

	// Pre-existing untrusted owner refused.
	ops.secureDir = func(string, bool) error { return ErrUntrustedOwner }
	if err := ensureAdminOwnedDirWith(dir, false, ops); !errors.Is(err, ErrUntrustedOwner) {
		t.Fatalf("got %v; want ErrUntrustedOwner", err)
	}
}

func TestVerifyAdminOwnedFile_RejectsNonAdminUserFile(t *testing.T) {
	t.Parallel()
	f := filepath.Join(t.TempDir(), "user.backup")
	if err := os.WriteFile(f, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := VerifyAdminOwnedFile(f)
	if !IsElevated() {
		if !errors.Is(err, ErrUntrustedOwner) {
			t.Fatalf("VerifyAdminOwnedFile(user-owned file) = %v; want ErrUntrustedOwner", err)
		}
	} else if err != nil {
		t.Fatalf("elevated VerifyAdminOwnedFile = %v; want nil", err)
	}

	// Directory rejected as non-file.
	if err := VerifyAdminOwnedFile(t.TempDir()); err == nil {
		t.Fatal("VerifyAdminOwnedFile must reject directories")
	}
}

func TestCopyFileDACL_PreservesProtectedDACL(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	dst := filepath.Join(dir, "dst.txt")
	if err := os.WriteFile(src, []byte("src"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("dst"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Apply a custom protected DACL to src (granting current user + BA + SY).
	tok := windows.GetCurrentProcessToken()
	tu, err := tok.GetTokenUser()
	if err != nil {
		t.Fatalf("GetTokenUser: %v", err)
	}
	sddl := "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;" + tu.User.Sid.String() + ")"
	if err := ApplyProtectedSDDL(src, sddl); err != nil {
		t.Fatalf("ApplyProtectedSDDL(src): %v", err)
	}
	if err := CopyFileDACL(src, dst); err != nil {
		t.Fatalf("CopyFileDACL: %v", err)
	}

	sd, err := windows.GetNamedSecurityInfo(dst, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo(dst): %v", err)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		t.Fatalf("sd.Control: %v", err)
	}
	if ctrl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("dst DACL control = %#x; want SE_DACL_PROTECTED preserved", ctrl)
	}

	// Missing src returns ErrNotExist.
	if err := CopyFileDACL(filepath.Join(dir, "missing"), dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CopyFileDACL(missing) = %v; want os.ErrNotExist", err)
	}
	if err := CopyFileDACL("", dst); err == nil {
		t.Error("expected error for empty src")
	}
	if err := CopyFileDACL(src, ""); err == nil {
		t.Error("expected error for empty dst")
	}
	if err := CopyFileDACL(src, filepath.Join(dir, "missing-dst")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("CopyFileDACL(missing dst) = %v; want ErrNotExist", err)
	}
	// Non-protected DACL copy path.
	plainSrc := filepath.Join(dir, "plain-src.txt")
	plainDst := filepath.Join(dir, "plain-dst.txt")
	if err := os.WriteFile(plainSrc, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plainDst, []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CopyFileDACL(plainSrc, plainDst); err != nil {
		t.Fatalf("CopyFileDACL(plain): %v", err)
	}
	// Junction ancestor rejected internally by CopyFileDACL.
	juncDir := filepath.Join(dir, "real-sub")
	if err := os.Mkdir(juncDir, 0o700); err != nil {
		t.Fatal(err)
	}
	juncSrc := filepath.Join(juncDir, "f.txt")
	if err := os.WriteFile(juncSrc, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	junc := filepath.Join(dir, "junc-sub")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, juncDir).CombinedOutput(); err == nil {
		if err := CopyFileDACL(filepath.Join(junc, "f.txt"), plainDst); !errors.Is(err, ErrReparsePoint) {
			t.Errorf("CopyFileDACL(junction src) = %v; want ErrReparsePoint", err)
		}
		if err := CopyFileDACL(plainSrc, filepath.Join(junc, "f.txt")); !errors.Is(err, ErrReparsePoint) {
			t.Errorf("CopyFileDACL(junction dst) = %v; want ErrReparsePoint", err)
		}
	} else {
		t.Logf("skip CopyFileDACL junction check: %v (%s)", err, string(out))
	}
}

func TestCreateDirRecursive_AndOpenDirHandle(t *testing.T) {
	t.Parallel()
	base := t.TempDir()

	// Real CreateDirectory with user-accessible SD so cleanup always succeeds.
	userSID, err := CurrentUserSID()
	if err != nil || !strings.HasPrefix(userSID, "S-1-") {
		t.Fatalf("CurrentUserSID = (%q, %v)", userSID, err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + userSID + ")")
	if err != nil {
		t.Fatalf("SecurityDescriptorFromString: %v", err)
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}

	fresh := filepath.Join(base, "fresh")
	if err := createDirRecursiveWith(fresh, func(p string) error { return createDirectoryWithSA(p, sa) }, nil); err != nil {
		t.Fatalf("createDirRecursiveWith(fresh): %v", err)
	}
	// Existing directory succeeds and does NOT invoke secureCreated for pre-existing ancestors.
	var secured []string
	if err := createDirRecursiveWith(fresh, func(p string) error { return createDirectoryWithSA(p, sa) }, func(p string) error {
		secured = append(secured, p)
		return nil
	}); err != nil {
		t.Fatalf("createDirRecursiveWith(existing): %v", err)
	}
	if len(secured) != 0 {
		t.Fatalf("pre-existing dir should not trigger secureCreated: %v", secured)
	}

	// Nested creation calls secureCreated ONLY on newly-created intermediate ancestors.
	nested := filepath.Join(base, "a", "b", "c")
	if err := createDirRecursiveWith(nested, func(p string) error { return createDirectoryWithSA(p, sa) }, func(p string) error {
		secured = append(secured, p)
		return nil
	}); err != nil {
		t.Fatalf("createDirRecursiveWith(nested): %v", err)
	}
	if len(secured) != 2 || secured[0] != filepath.Join(base, "a") || secured[1] != filepath.Join(base, "a", "b") {
		t.Fatalf("secured ancestors = %v; want [a, a/b]", secured)
	}

	// Test racing scenario (parent missing on first CreateDirectory, leaf raced into existence).
	calls := 0
	err = createDirRecursiveWith(nested, func(string) error {
		calls++
		if calls == 1 {
			return os.ErrNotExist
		}
		return os.ErrExist
	}, nil)
	if err != nil || calls != 3 {
		t.Fatalf("raced createDirRecursiveWith = (%v, calls=%d); want (nil, 3)", err, calls)
	}

	// Error in secureCreated aborts creation of child.
	boom := errors.New("secure ancestor failed")
	step := 0
	err = createDirRecursiveWith(filepath.Join(base, "x", "y"), func(string) error {
		step++
		if step == 1 {
			return os.ErrNotExist
		}
		return nil
	}, func(string) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("secureCreated error = %v; want boom", err)
	}

	regularFile := filepath.Join(base, "file.txt")
	if err := os.WriteFile(regularFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := createDirectoryWithSA("bad\x00dir", sa); err == nil {
		t.Error("expected NUL path error in createDirectoryWithSA")
	}
	if err := createDirRecursiveWith(filepath.Join(regularFile, "sub"), func(p string) error {
		return createDirectoryWithSA(p, sa)
	}, nil); err == nil {
		t.Error("expected error creating dir under regular file")
	}

	h, err := openDirHandleNoReparse(fresh, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		t.Fatalf("openDirHandleNoReparse(dir): %v", err)
	}
	_ = windows.CloseHandle(h)

	if _, err := openDirHandleNoReparse(regularFile, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES); err == nil {
		t.Error("openDirHandleNoReparse must reject regular file")
	}
	if _, err := openDirHandleNoReparse(filepath.Join(base, "missing"), windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("openDirHandleNoReparse(missing) = %v; want ErrNotExist", err)
	}
}

func TestSecureAdminDirHandle_AndApplySDDL_Errors(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	dir := filepath.Join(base, "target")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Capture exact OWNER+DACL+PROTECTED_DACL args via seam, ensuring verifyOwner ALWAYS runs.
	var verifiedOwner bool
	var gotInfo windows.SECURITY_INFORMATION
	var gotOwner *windows.SID
	var gotDACL *windows.ACL
	stubVerify := func(windows.Handle, string) error {
		verifiedOwner = true
		return nil
	}
	stubSet := func(_ windows.Handle, _ windows.SE_OBJECT_TYPE, info windows.SECURITY_INFORMATION, owner, _ *windows.SID, dacl, _ *windows.ACL) error {
		gotInfo = info
		gotOwner = owner
		gotDACL = dacl
		return nil
	}
	if err := secureAdminDirHandleWith(dir, true, stubVerify, stubSet); err != nil {
		t.Fatalf("secureAdminDirHandleWith: %v", err)
	}
	if !verifiedOwner {
		t.Fatal("secureAdminDirHandleWith must always invoke verifyOwner")
	}
	wantInfo := windows.SECURITY_INFORMATION(windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if gotInfo != wantInfo {
		t.Fatalf("secInfo = %#x; want %#x", gotInfo, wantInfo)
	}
	adminSID, _ := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if gotOwner == nil || !gotOwner.Equals(adminSID) {
		t.Fatalf("owner = %v; want BUILTIN\\Administrators", gotOwner)
	}
	if gotDACL == nil {
		t.Fatal("expected non-nil DACL")
	}
	if err := secureAdminDirHandleWith(dir, true, nil, stubSet); err == nil {
		t.Fatal("expected error for nil verifyOwner")
	}

	// SetSecurityInfo error propagation.
	boom := errors.New("set security failed")
	failSet := func(windows.Handle, windows.SE_OBJECT_TYPE, windows.SECURITY_INFORMATION, *windows.SID, *windows.SID, *windows.ACL, *windows.ACL) error {
		return boom
	}
	if err := secureAdminDirHandleWith(dir, false, stubVerify, failSet); !errors.Is(err, boom) {
		t.Fatalf("expected boom error, got %v", err)
	}

	// Real verifyHandleOwner always rejects non-admin user-owned dir on non-elevated runs.
	if !IsElevated() {
		if err := secureAdminDirHandleWith(dir, true, verifyHandleOwner, stubSet); !errors.Is(err, ErrUntrustedOwner) {
			t.Fatalf("secureAdminDirHandleWith(verifyHandleOwner) = %v; want ErrUntrustedOwner", err)
		}
	}

	// Junction rejected by openDirHandleNoReparse + ApplyProtectedSDDL.
	junc := filepath.Join(base, "junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, dir).CombinedOutput(); err == nil {
		if _, err := openDirHandleNoReparse(junc, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES); !errors.Is(err, ErrReparsePoint) {
			t.Errorf("openDirHandleNoReparse(junc) = %v; want ErrReparsePoint", err)
		}
		if err := ApplyProtectedSDDL(junc, adminUserROSDDL); !errors.Is(err, ErrReparsePoint) {
			t.Errorf("ApplyProtectedSDDL(junc) = %v; want ErrReparsePoint", err)
		}
	} else {
		t.Logf("skip junction sub-check: %v (%s)", err, string(out))
	}

	// Validation errors.
	if err := ApplyProtectedSDDL("", adminUserROSDDL); err == nil {
		t.Error("expected error for empty path")
	}
	if err := ApplyProtectedSDDL(dir, "INVALID_SDDL"); err == nil {
		t.Error("expected error for invalid SDDL")
	}
	if _, err := IsReparsePoint(""); err == nil {
		t.Error("expected error for empty IsReparsePoint path")
	}
	if err := VerifyAdminOwnedFile(""); err == nil {
		t.Error("expected error for empty VerifyAdminOwnedFile path")
	}
	if err := ensureAdminOwnedDirWith("", true, adminDirOps{}); err == nil {
		t.Error("expected error for empty ensureAdminOwnedDirWith path")
	}
	if err := ensureAdminOwnedDirWith(dir, true, adminDirOps{
		checkAncestors: func(string) error { return ErrReparsePoint },
	}); !errors.Is(err, ErrReparsePoint) {
		t.Errorf("expected ErrReparsePoint, got %v", err)
	}
	if err := ensureAdminOwnedDirWith(dir, true, adminDirOps{
		checkAncestors: func(string) error { return nil },
		isElevated:     func() bool { return true },
		mkdir:          func(string, bool) error { return boom },
	}); !errors.Is(err, boom) {
		t.Errorf("expected boom, got %v", err)
	}
}

func TestCloudPlaceholderAllowlist_AndHelpers(t *testing.T) {
	t.Parallel()
	for _, allowed := range []uint32{0x9000001A, 0x9000101A, 0x9000201A, 0x9000F01A} {
		if !isAllowedCloudPlaceholderTag(allowed) {
			t.Errorf("expected cloud tag %#x allowed", allowed)
		}
	}
	for _, denied := range []uint32{0, 0xA000000C, 0xA0000003, 0x8000001B, 0x9000001B, 0x9100001A, 0x8000001A} {
		if isAllowedCloudPlaceholderTag(denied) {
			t.Errorf("expected reparse tag %#x rejected (fail closed)", denied)
		}
	}
	for _, noDACL := range []error{windows.ERROR_OBJECT_NOT_FOUND, windows.ERROR_INVALID_FUNCTION, windows.ERROR_NOT_SUPPORTED} {
		if !isNoDACLSupportErr(noDACL) {
			t.Errorf("expected isNoDACLSupportErr(%v) = true", noDACL)
		}
	}
	if isNoDACLSupportErr(windows.ERROR_ACCESS_DENIED) {
		t.Error("ERROR_ACCESS_DENIED must not be treated as missing DACL support")
	}

	// cachedString retries transient failures and caches first success.
	var cs cachedString
	attempts := 0
	boom := errors.New("transient")
	if _, err := cs.get(func() (string, error) { attempts++; return "", boom }); !errors.Is(err, boom) {
		t.Fatalf("expected transient error, got %v", err)
	}
	got, err := cs.get(func() (string, error) { attempts++; return "ok", nil })
	if err != nil || got != "ok" {
		t.Fatalf("second get = (%q, %v); want (ok, nil)", got, err)
	}
	got2, err := cs.get(func() (string, error) { attempts++; return "other", nil })
	if err != nil || got2 != "ok" || attempts != 2 {
		t.Fatalf("cached get = (%q, %v, attempts=%d); want (ok, nil, 2)", got2, err, attempts)
	}

	if got := EffectiveSystemDir(); !strings.Contains(strings.ToLower(got), "system32") {
		t.Errorf("EffectiveSystemDir = %q; want System32", got)
	}
	HideConsoleCmd(nil)
	cmd := exec.Command("cmd")
	HideConsoleCmd(cmd)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow || cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("HideConsoleCmd did not configure SysProcAttr: %+v", cmd.SysProcAttr)
	}

	for _, bad := range []string{"", "   ", "relative\\a.exe", `\\server\share\a.exe`, `/\server\share\a.exe`, "C:\\a\x01.exe"} {
		if err := LaunchDetached(bad, nil); err == nil {
			t.Errorf("LaunchDetached(%q) expected validation error", bad)
		}
	}
	if err := LaunchDetached(`C:\Windows\System32\cmd.exe`, []string{"bad\x00arg"}); err == nil {
		t.Error("LaunchDetached(NUL arg) expected validation error")
	}
}
