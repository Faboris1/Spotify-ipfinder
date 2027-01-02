//go:build windows

package winutil

import (
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestLaunchDeElevatedWith_SuccessAndFailClosed(t *testing.T) {
	t.Parallel()
	var closed []windows.Handle
	var gotExe, gotCwd string
	var gotArgs []string
	openCalls := 0

	makeOK := func() deElevateOps {
		closed = nil
		openCalls = 0
		gotExe, gotCwd, gotArgs = "", "", nil
		return deElevateOps{
			getShellWindow: func() uintptr { return 100 },
			getWindowPID:   func(uintptr) uint32 { return 4242 },
			openProcess: func(uint32) (windows.Handle, error) {
				openCalls++
				return 10, nil
			},
			processSessionID: func(uint32) (uint32, error) { return 1, nil },
			currentSessionID: func() (uint32, error) { return 1, nil },
			queryImagePath:   func(windows.Handle) (string, error) { return `C:\WINDOWS\Explorer.EXE`, nil },
			windowsDir:       func() (string, error) { return `C:\Windows`, nil },
			openProcessToken: func(windows.Handle) (windows.Token, error) { return 20, nil },
			verifyToken:      func(windows.Token) error { return nil },
			dupPrimaryToken:  func(windows.Token) (windows.Token, error) { return 30, nil },
			createProcess: func(_ windows.Token, exe string, args []string, cwd string) error {
				gotExe, gotArgs, gotCwd = exe, args, cwd
				return nil
			},
			closeHandle: func(h windows.Handle) { closed = append(closed, h) },
		}
	}

	if err := launchDeElevatedWith(makeOK(), `C:\Spotify\Spotify.exe`, nil, ""); err != nil {
		t.Fatalf("launchDeElevatedWith default cwd failed: %v", err)
	}
	if openCalls != 1 {
		t.Fatalf("expected OpenProcess called once (no TOCTOU reopen), got %d", openCalls)
	}
	if gotExe != `C:\Spotify\Spotify.exe` || gotCwd != `C:\Spotify` || len(gotArgs) != 0 {
		t.Fatalf("got exe=%q args=%v cwd=%q", gotExe, gotArgs, gotCwd)
	}
	if len(closed) != 3 {
		t.Fatalf("expected 3 handles closed (proc, tok, primary), got %v", closed)
	}

	if err := launchDeElevatedWith(makeOK(), `C:\Windows\explorer.exe`, []string{`C:\My Dir\`}, `C:\Windows`); err != nil {
		t.Fatalf("launchDeElevatedWith explicit args/cwd failed: %v", err)
	}
	if gotCwd != `C:\Windows` || len(gotArgs) != 1 || gotArgs[0] != `C:\My Dir\` {
		t.Fatalf("got args=%v cwd=%q", gotArgs, gotCwd)
	}

	// Parameter validation failures never invoke OpenProcess or CreateProcess.
	for _, tc := range []struct {
		name string
		exe  string
		args []string
		cwd  string
	}{
		{"empty exe", "", nil, ""},
		{"blank exe", "   ", nil, ""},
		{"padded exe", ` C:\app.exe `, nil, ""},
		{"relative exe", `relative\app.exe`, nil, ""},
		{"unc exe", `\\server\share\app.exe`, nil, ""},
		{"mixed unc exe", `/\server\share\app.exe`, nil, ""},
		{"NUL exe", "a\x00b.exe", nil, ""},
		{"NUL arg", `C:\app.exe`, []string{"ok", "bad\x00arg"}, ""},
		{"NUL cwd", `C:\app.exe`, nil, "C:\\bad\x00dir"},
	} {
		o := makeOK()
		if err := launchDeElevatedWith(o, tc.exe, tc.args, tc.cwd); err == nil {
			t.Errorf("%s: expected validation error", tc.name)
		}
		if openCalls != 0 {
			t.Errorf("%s: must not open explorer on invalid params", tc.name)
		}
	}

	// Fail-closed error cases.
	failCases := []struct {
		name string
		mod  func(*deElevateOps)
	}{
		{"no shell window", func(o *deElevateOps) { o.getShellWindow = func() uintptr { return 0 } }},
		{"zero pid", func(o *deElevateOps) { o.getWindowPID = func(uintptr) uint32 { return 0 } }},
		{"openProcess fail", func(o *deElevateOps) {
			o.openProcess = func(uint32) (windows.Handle, error) { return 0, errors.New("op") }
		}},
		{"currentSessionID fail", func(o *deElevateOps) { o.currentSessionID = func() (uint32, error) { return 0, errors.New("cs") } }},
		{"processSessionID fail", func(o *deElevateOps) {
			o.processSessionID = func(uint32) (uint32, error) { return 0, errors.New("ps") }
		}},
		{"session mismatch", func(o *deElevateOps) { o.processSessionID = func(uint32) (uint32, error) { return 99, nil } }},
		{"windowsDir fail", func(o *deElevateOps) { o.windowsDir = func() (string, error) { return "", errors.New("wd") } }},
		{"windowsDir empty nil err", func(o *deElevateOps) { o.windowsDir = func() (string, error) { return "   ", nil } }},
		{"queryImagePath fail", func(o *deElevateOps) {
			o.queryImagePath = func(windows.Handle) (string, error) { return "", errors.New("qp") }
		}},
		{"spoofed explorer path", func(o *deElevateOps) {
			o.queryImagePath = func(windows.Handle) (string, error) { return `C:\Temp\explorer.exe`, nil }
		}},
		{"openProcessToken fail", func(o *deElevateOps) {
			o.openProcessToken = func(windows.Handle) (windows.Token, error) { return 0, errors.New("ot") }
		}},
		{"nil verifyToken", func(o *deElevateOps) { o.verifyToken = nil }},
		{"verifyToken fail", func(o *deElevateOps) { o.verifyToken = func(windows.Token) error { return errors.New("elevated") } }},
		{"dupPrimaryToken fail", func(o *deElevateOps) {
			o.dupPrimaryToken = func(windows.Token) (windows.Token, error) { return 0, errors.New("dt") }
		}},
		{"createProcess fail", func(o *deElevateOps) {
			o.createProcess = func(windows.Token, string, []string, string) error { return errors.New("cp") }
		}},
	}
	for _, tc := range failCases {
		o := makeOK()
		tc.mod(&o)
		if err := launchDeElevatedWith(o, `C:\Spotify\Spotify.exe`, nil, ""); err == nil {
			t.Errorf("%s: expected fail-closed error", tc.name)
		}
	}
}

func TestQueryProcessImagePath_GrowingBufferAndSelf(t *testing.T) {
	t.Parallel()
	if _, err := QueryProcessImagePath(0); err == nil {
		t.Error("expected error for zero handle")
	}
	if _, err := QueryProcessImagePath(windows.InvalidHandle); err == nil {
		t.Error("expected error for invalid handle")
	}

	// Simulate ERROR_INSUFFICIENT_BUFFER on 1024, succeeding on 2048.
	var sizes []uint32
	got, err := queryProcessImagePathWith(windows.Handle(1), func(_ windows.Handle, _ uint32, buf *uint16, size *uint32) error {
		sizes = append(sizes, *size)
		if *size < 2048 {
			return windows.ERROR_INSUFFICIENT_BUFFER
		}
		u16, _ := windows.UTF16FromString(`C:\Windows\explorer.exe`)
		dst := unsafe.Slice(buf, *size)
		copy(dst, u16)
		*size = uint32(len(u16) - 1)
		return nil
	})
	if err != nil || got != `C:\Windows\explorer.exe` {
		t.Fatalf("growing buffer result = (%q, %v); want explorer.exe", got, err)
	}
	if len(sizes) != 2 || sizes[0] != 1024 || sizes[1] != 2048 {
		t.Fatalf("expected buffer growth 1024 -> 2048, got %v", sizes)
	}
	// Empty path returned by API fails closed.
	if _, err := queryProcessImagePathWith(windows.Handle(1), func(_ windows.Handle, _ uint32, _ *uint16, size *uint32) error {
		*size = 0
		return nil
	}); err == nil {
		t.Error("expected error for empty QueryFullProcessImageName result")
	}

	// Exhaust maximum buffer cap.
	if _, err := queryProcessImagePathWith(windows.Handle(1), func(windows.Handle, uint32, *uint16, *uint32) error {
		return windows.ERROR_INSUFFICIENT_BUFFER
	}); err == nil {
		t.Error("expected error when buffer cap exceeded")
	}
	// Non-buffer error stops immediately.
	boom := errors.New("access denied")
	if _, err := queryProcessImagePathWith(windows.Handle(1), func(windows.Handle, uint32, *uint16, *uint32) error {
		return boom
	}); !errors.Is(err, boom) {
		t.Errorf("got %v; want boom", err)
	}

	// Real query on current process.
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(os.Getpid()))
	if err != nil {
		t.Fatalf("OpenProcess(self): %v", err)
	}
	defer closeWinHandle(h)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	img, err := QueryProcessImagePath(h)
	if err != nil || !PathsEqual(img, exe) {
		t.Fatalf("QueryProcessImagePath(self) = (%q, %v); want %q", img, err, exe)
	}
}

func TestDeElevateTokenAndCreateProcessHelpers(t *testing.T) {
	// Test createProcessWithToken seam: verify writable cmdBuf, CREATE_UNICODE_ENVIRONMENT, envBlock, nil Desktop, error wrapping.
	origCall := createProcessWithTokenCall
	origCreateEnv := createEnvBlockFn
	origDestroyEnv := destroyEnvBlockFn
	t.Cleanup(func() {
		createProcessWithTokenCall = origCall
		createEnvBlockFn = origCreateEnv
		destroyEnvBlockFn = origDestroyEnv
	})

	var dummyEnv uint16 = 0
	var envDestroyed bool
	createEnvBlockFn = func(windows.Token) (*uint16, error) {
		envDestroyed = false
		return &dummyEnv, nil
	}
	destroyEnvBlockFn = func(env *uint16) {
		if env == &dummyEnv {
			envDestroyed = true
		}
	}

	var gotExe, gotCmd, gotCwd string
	var gotDesktop *uint16
	var gotFlags uint32
	var gotEnv *uint16
	createProcessWithTokenCall = func(_ windows.Token, exePtr *uint16, cmdBuf []uint16, creationFlags uint32, envBlock *uint16, cwdPtr *uint16, si *windows.StartupInfo, pi *windows.ProcessInformation) (uintptr, error) {
		gotExe = windows.UTF16PtrToString(exePtr)
		gotCmd = windows.UTF16ToString(cmdBuf)
		gotFlags = creationFlags
		gotEnv = envBlock
		gotCwd = windows.UTF16PtrToString(cwdPtr)
		gotDesktop = si.Desktop
		pi.Process = windows.InvalidHandle
		pi.Thread = windows.InvalidHandle
		return 1, nil
	}
	if err := createProcessWithToken(1, `C:\Program Files\Spotify\Spotify.exe`, []string{`C:\My Dir\`}, `C:\Program Files\Spotify`); err != nil {
		t.Fatalf("createProcessWithToken success seam failed: %v", err)
	}
	if gotExe != `C:\Program Files\Spotify\Spotify.exe` || gotCwd != `C:\Program Files\Spotify` || gotDesktop != nil {
		t.Fatalf("got exe=%q cwd=%q desktop=%v", gotExe, gotCwd, gotDesktop)
	}
	if gotFlags != windows.CREATE_UNICODE_ENVIRONMENT || gotEnv != &dummyEnv || !envDestroyed {
		t.Fatalf("env handling mismatch: flags=%#x env=%v destroyed=%v", gotFlags, gotEnv, envDestroyed)
	}
	wantCmd := `"C:\Program Files\Spotify\Spotify.exe" "C:\My Dir\\"`
	if gotCmd != wantCmd {
		t.Fatalf("gotCmd = %q; want %q", gotCmd, wantCmd)
	}

	// CreateEnvironmentBlock failure fails closed.
	envBoom := errors.New("userenv failure")
	createEnvBlockFn = func(windows.Token) (*uint16, error) { return nil, envBoom }
	if err := createProcessWithToken(1, `C:\app.exe`, nil, `C:\`); !errors.Is(err, envBoom) {
		t.Fatalf("expected envBoom, got %v", err)
	}
	createEnvBlockFn = func(windows.Token) (*uint16, error) { return &dummyEnv, nil }

	// Verify seclogon disabled / not active diagnostics and errno 0 hygiene.
	for _, seclogonErr := range []error{windows.ERROR_SERVICE_DISABLED, windows.ERROR_SERVICE_NOT_ACTIVE} {
		createProcessWithTokenCall = func(windows.Token, *uint16, []uint16, uint32, *uint16, *uint16, *windows.StartupInfo, *windows.ProcessInformation) (uintptr, error) {
			return 0, seclogonErr
		}
		err := createProcessWithToken(1, `C:\app.exe`, nil, `C:\`)
		if err == nil || !strings.Contains(err.Error(), "seclogon") || !errors.Is(err, seclogonErr) {
			t.Fatalf("seclogon err %v -> got %v", seclogonErr, err)
		}
	}
	createProcessWithTokenCall = func(windows.Token, *uint16, []uint16, uint32, *uint16, *uint16, *windows.StartupInfo, *windows.ProcessInformation) (uintptr, error) {
		return 0, syscall.Errno(0)
	}
	if err := createProcessWithToken(1, `C:\app.exe`, nil, `C:\`); err == nil || strings.Contains(strings.ToLower(err.Error()), "completed successfully") {
		t.Fatalf("errno 0 leaked: %v", err)
	}

	// NUL encoding failures inside createProcessWithToken.
	if err := createProcessWithToken(1, "bad\x00exe", nil, `C:\`); err == nil {
		t.Error("expected NUL exe error")
	}
	if err := createProcessWithToken(1, `C:\app.exe`, []string{"bad\x00arg"}, `C:\`); err == nil {
		t.Error("expected NUL arg error")
	}
	if err := createProcessWithToken(1, `C:\app.exe`, nil, "bad\x00cwd"); err == nil {
		t.Error("expected NUL cwd error")
	}

	// Real token helpers on self process (no process spawned).
	hProc, err := defaultDeElevateOps.openProcess(uint32(os.Getpid()))
	if err != nil {
		t.Fatalf("openProcess(self): %v", err)
	}
	defer closeWinHandle(hProc)

	tok, err := openDeElevateProcessToken(hProc)
	if err != nil {
		t.Fatalf("openDeElevateProcessToken(self): %v", err)
	}
	defer closeWinHandle(windows.Handle(tok))

	elev, err := tokenElevationFlag(tok)
	if err != nil {
		t.Fatalf("tokenElevationFlag(self): %v", err)
	}
	if elev != IsElevated() {
		t.Errorf("tokenElevationFlag = %v; want %v", elev, IsElevated())
	}
	rid, err := tokenIntegrityRID(tok)
	if err != nil || rid == 0 {
		t.Fatalf("tokenIntegrityRID(self) = (0x%x, %v)", rid, err)
	}
	verErr := verifyNonElevatedMediumToken(tok)
	if IsElevated() && verErr == nil {
		t.Error("verifyNonElevatedMediumToken must reject elevated token")
	}
	if !IsElevated() && rid < securityMandatoryHighRID && verErr != nil {
		t.Errorf("verifyNonElevatedMediumToken(medium) = %v; want nil", verErr)
	}

	primary, err := duplicatePrimaryToken(tok)
	if err != nil {
		t.Fatalf("duplicatePrimaryToken(self): %v", err)
	}
	defer closeWinHandle(windows.Handle(primary))

	envBlock, err := origCreateEnv(primary)
	if err != nil || envBlock == nil {
		t.Fatalf("CreateEnvironmentBlock(self primary) = (%v, %v)", envBlock, err)
	}
	origDestroyEnv(envBlock)

	// Verify empty windowsDir error does not format literal %!w(<nil>).
	emptyWinOps := deElevateOps{
		getShellWindow:   func() uintptr { return 1 },
		getWindowPID:     func(uintptr) uint32 { return 1 },
		openProcess:      func(uint32) (windows.Handle, error) { return 1, nil },
		currentSessionID: func() (uint32, error) { return 1, nil },
		processSessionID: func(uint32) (uint32, error) { return 1, nil },
		windowsDir:       func() (string, error) { return "", nil },
		closeHandle:      func(windows.Handle) {},
	}
	if err := launchDeElevatedWith(emptyWinOps, `C:\app.exe`, nil, ""); err == nil || strings.Contains(err.Error(), "%!w") {
		t.Fatalf("unexpected empty windowsDir error: %v", err)
	}

	// Invalid handles fail closed.
	if _, err := tokenElevationFlag(0); err == nil {
		t.Error("expected tokenElevationFlag(0) error")
	}
	if _, err := tokenIntegrityRID(0); err == nil {
		t.Error("expected tokenIntegrityRID(0) error")
	}
	if _, err := parseIntegritySIDBytes(nil); err == nil {
		t.Error("expected parseIntegritySIDBytes(nil) error")
	}
	if _, err := parseIntegritySIDBytes([]byte{2, 1, 0, 0, 0, 0, 0, 16, 0, 0x20, 0, 0}); err == nil {
		t.Error("expected bad revision error")
	}
	if _, err := parseIntegritySIDBytes([]byte{1, 0, 0, 0, 0, 0, 0, 16}); err == nil {
		t.Error("expected zero sub-authority error")
	}
	if _, err := parseIntegritySIDBytes([]byte{1, 1, 0, 0, 0, 0, 0, 5, 0, 0x20, 0, 0}); err == nil {
		t.Error("expected non-mandatory authority error")
	}
	if gotRID, err := parseIntegritySIDBytes([]byte{1, 1, 0, 0, 0, 0, 0, 16, 0, 0x20, 0, 0}); err != nil || gotRID != 0x2000 {
		t.Errorf("parseIntegritySIDBytes(Medium) = (0x%x, %v); want 0x2000", gotRID, err)
	}
	if gotRID, err := parseIntegritySIDBytes([]byte{1, 1, 0, 0, 0, 0, 0, 16, 0, 0x30, 0, 0}); err != nil || gotRID != 0x3000 {
		t.Errorf("parseIntegritySIDBytes(High) = (0x%x, %v); want 0x3000", gotRID, err)
	}
	// Deterministic integrity & elevation fail-closed matrix.
	if err := verifyNonElevatedMediumTokenWith(1, func(windows.Token) (bool, error) { return false, nil }, func(windows.Token) (uint32, error) { return 0x2000, nil }); err != nil {
		t.Errorf("medium non-elevated should pass, got %v", err)
	}
	for _, tc := range []struct {
		name string
		elev bool
		eErr error
		rid  uint32
		rErr error
	}{
		{"elev error", false, errors.New("fail"), 0x2000, nil},
		{"elevated", true, nil, 0x2000, nil},
		{"rid error", false, nil, 0, errors.New("fail")},
		{"high integrity", false, nil, 0x3000, nil},
		{"system integrity", false, nil, 0x4000, nil},
	} {
		err := verifyNonElevatedMediumTokenWith(1,
			func(windows.Token) (bool, error) { return tc.elev, tc.eErr },
			func(windows.Token) (uint32, error) { return tc.rid, tc.rErr },
		)
		if err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
	if _, err := openDeElevateProcessToken(0); err == nil {
		t.Error("expected openDeElevateProcessToken(0) error")
	}
	if _, err := duplicatePrimaryToken(0); err == nil {
		t.Error("expected duplicatePrimaryToken(0) error")
	}
	if _, err := defaultDeElevateOps.currentSessionID(); err != nil {
		t.Errorf("currentSessionID: %v", err)
	}
	if hwnd := defaultDeElevateOps.getShellWindow(); hwnd != 0 {
		_ = defaultDeElevateOps.getWindowPID(hwnd)
	}
	closeWinHandle(0)
	closeWinHandle(windows.InvalidHandle)
	if err := LaunchDeElevated("", nil, ""); err == nil {
		t.Error("expected LaunchDeElevated empty exe error")
	}
}
