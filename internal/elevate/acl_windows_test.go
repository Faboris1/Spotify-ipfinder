//go:build windows

package elevate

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

func readDirDACLSDDL(t *testing.T, dir string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo(%q): %v", dir, err)
	}
	return sd.String()
}

func TestIsValidWindowsSID(t *testing.T) {
	t.Parallel()
	valid := []string{
		"S-1-5-18",
		"S-1-5-32-544",
		"S-1-5-21-3623811015-3361044348-30300820-1013",
		"S-1-15-2-1",
		"S-1-0-0",
		"S-1-5-" + strings.Repeat("1", 184-len("S-1-5-")),
	}
	for _, sid := range valid {
		if !winutil.IsValidSID(sid) {
			t.Errorf("winutil.IsValidSID(%q) = false; want true", sid)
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
		"S-1-5-" + strings.Repeat("1", 184-len("S-1-5-")+1),
	}
	for _, sid := range invalid {
		if winutil.IsValidSID(sid) {
			t.Errorf("winutil.IsValidSID(%q) = true; want false", sid)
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
	if _, err := buildHelperDirSDDL("S-1-5-21-1)(A;;GA;;;WD"); err == nil {
		t.Fatal("expected error for SDDL injection attempt")
	}
	if _, err := buildHelperDirSDDL(""); err == nil {
		t.Fatal("expected error for empty SID")
	}
}

func TestCurrentUserSID(t *testing.T) {
	t.Parallel()
	sid, err := winutil.CurrentUserSID()
	if err != nil {
		t.Fatalf("CurrentUserSID: %v", err)
	}
	if !winutil.IsValidSID(sid) {
		t.Fatalf("CurrentUserSID() = %q; not a valid SID", sid)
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
	for _, tr := range expectedSDDLTrustees(sid) {
		if strings.Contains(sddl, "(A;;FA;;;"+tr+")") && strings.Contains(sddl, "(A;OICIIO;GA;;;"+tr+")") {
			return
		}
	}
	t.Errorf("DACL SDDL %q missing FA+GA ACEs for user SID %q", sddl, sid)
}

func TestRestrictHelperDirAndRoundTrip(t *testing.T) {
	t.Parallel()
	sid, err := winutil.CurrentUserSID()
	if err != nil {
		t.Fatalf("CurrentUserSID: %v", err)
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
}

func TestRunHelperWithResult_WindowsCleanupAndJunctionRejection(t *testing.T) {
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

	// Junction ancestor must be rejected by ValidateHelperResultPath, WriteJSONAtomic, and ReadJSONBounded.
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	junc := filepath.Join(base, "junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, realDir).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
	}
	reqThroughJunc := filepath.Join(junc, "apply-request.json")
	resThroughJunc := filepath.Join(junc, "apply-result.json")
	if err := ValidateHelperResultPath(reqThroughJunc, resThroughJunc, "apply"); err == nil {
		t.Error("ValidateHelperResultPath must reject junction ancestor")
	}
	if err := WriteJSONAtomic(resThroughJunc, ElevatedResult{OK: true}); err == nil {
		t.Error("WriteJSONAtomic must reject junction ancestor")
	}
	if err := os.WriteFile(filepath.Join(realDir, "apply-request.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var dst map[string]any
	if err := ReadJSONBounded(reqThroughJunc, DefaultMaxJSONBytes, &dst); err == nil {
		t.Error("ReadJSONBounded must reject junction ancestor")
	}
	if err := restrictHelperDir(filepath.Join(base, "missing")); err == nil {
		t.Error("expected restrictHelperDir error for missing directory")
	}
}
