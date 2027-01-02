package elevate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteAndReadJSON(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "req.json")
	in := ElevatedApplyRequest{
		HostsPath:       `C:\Windows\System32\drivers\etc\hosts`,
		BackupDir:       `C:\bk`,
		IP:              "35.186.224.25",
		Domains:         []string{"spotify.com"},
		DomainOverrides: map[string]string{"misc.scdn.co": "35.186.224.30"},
		ManagedHosts:    []string{"spotify.com"},
		KeepBackups:     20,
		FlushDNS:        true,
	}
	if err := WriteJSONAtomic(path, in); err != nil {
		t.Fatalf("WriteJSONAtomic: %v", err)
	}
	var out ElevatedApplyRequest
	if err := ReadJSONBounded(path, 0, &out); err != nil {
		t.Fatalf("ReadJSONBounded: %v", err)
	}
	if out.IP != in.IP || out.KeepBackups != in.KeepBackups || !out.FlushDNS {
		t.Fatalf("roundtrip mismatch: %+v vs %+v", out, in)
	}
	if out.DomainOverrides["misc.scdn.co"] != "35.186.224.30" {
		t.Fatalf("DomainOverrides mismatch: %+v", out.DomainOverrides)
	}

	updPath := filepath.Join(dir, "upd.json")
	updIn := ElevatedUpdateRequest{
		TargetExe:    `C:\app\spotify-ipfinder.exe`,
		SecondaryExe: `C:\Program Files\Spotify-ipfinder\Spotify-ipfinder.exe`,
		ExpectedTag:  "v2.4.0",
		CurrentVer:   "v2.3.1",
		Lang:         "en",
	}
	if err := WriteJSONAtomic(updPath, updIn); err != nil {
		t.Fatalf("WriteJSONAtomic update: %v", err)
	}
	var updOut ElevatedUpdateRequest
	if err := ReadJSONBounded(updPath, 0, &updOut); err != nil {
		t.Fatalf("ReadJSONBounded update: %v", err)
	}
	if updOut != updIn {
		t.Fatalf("ElevatedUpdateRequest mismatch: %+v vs %+v", updOut, updIn)
	}
	autoPath := filepath.Join(dir, "auto.json")
	autoIn := ElevatedAutostartRequest{Lang: "en", ResultPath: `C:\tmp\res.json`, IPCResultName: "res-autostart-0123456789abcdef0123456789abcdef.json"}
	if err := WriteJSONAtomic(autoPath, autoIn); err != nil {
		t.Fatalf("WriteJSONAtomic autostart: %v", err)
	}
	var autoOut ElevatedAutostartRequest
	if err := ReadJSONBounded(autoPath, 0, &autoOut); err != nil {
		t.Fatalf("ReadJSONBounded autostart: %v", err)
	}
	if autoOut != autoIn {
		t.Fatalf("ElevatedAutostartRequest mismatch: %+v vs %+v", autoOut, autoIn)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read apply json: %v", err)
	}
	if !strings.Contains(string(raw), `"domain_overrides"`) {
		t.Fatalf("expected domain_overrides JSON key, got %s", raw)
	}
}

func TestWriteJSONAtomic_Errors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := WriteJSONAtomic(filepath.Join(dir, "bad.json"), make(chan int)); err == nil {
		t.Error("expected marshal error")
	}
	if err := WriteJSONAtomic(dir, map[string]string{"a": "b"}); err == nil {
		t.Error("expected error replacing directory")
	}
	if err := WriteJSONAtomic(filepath.Join(dir, "missing", "a.json"), map[string]string{"a": "b"}); err == nil {
		t.Error("expected error for missing parent dir")
	}
}

func TestReadJSONBounded_Errors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := ReadJSONBounded(filepath.Join(dir, "none.json"), 1024, &ElevatedResult{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file err = %v; want ErrNotExist", err)
	}
	if err := ReadJSONBounded(dir, 1024, &ElevatedResult{}); err == nil {
		t.Error("expected error for directory")
	}
	big := filepath.Join(dir, "big.json")
	if err := os.WriteFile(big, []byte(`{"message":"0123456789abcdef"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ReadJSONBounded(big, 8, &ElevatedResult{}); err == nil {
		t.Error("expected size limit error")
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{not-json`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ReadJSONBounded(bad, 1024, &ElevatedResult{}); err == nil {
		t.Error("expected decode error")
	}
	for _, unsafe := range []string{"", "   ", "relative.json", `\\srv\s\f.json`, `/\srv\s\f.json`, `\/srv\s\f.json`} {
		if err := ReadJSONBounded(unsafe, 1024, &ElevatedResult{}); err == nil {
			t.Errorf("ReadJSONBounded(%q) expected defense-in-depth rejection", unsafe)
		}
	}
}

func TestRunHelperWithResult_SuccessAndCleanup(t *testing.T) {
	t.Parallel()
	runtimeDir := t.TempDir()
	var capturedReq, capturedRes string

	runner := func(args []string, timeout time.Duration) (int, error) {
		if timeout != 5*time.Second {
			t.Errorf("timeout = %v; want 5s", timeout)
		}
		var req ElevatedApplyRequest
		if err := ReadJSONBounded(capturedReq, DefaultMaxJSONBytes, &req); err != nil {
			t.Fatalf("read req: %v", err)
		}
		if req.ResultPath != capturedRes {
			t.Fatalf("injected result_path = %q; want %q", req.ResultPath, capturedRes)
		}
		if req.IP != "35.186.224.25" {
			t.Fatalf("req.IP = %q", req.IP)
		}
		if err := WriteJSONAtomic(capturedRes, ElevatedResult{OK: true, Message: "applied", Changed: true}); err != nil {
			t.Fatalf("write res: %v", err)
		}
		return 0, nil
	}

	argsFn := func(reqPath, resPath string) []string {
		capturedReq, capturedRes = reqPath, resPath
		return []string{"--elevated-apply", reqPath}
	}

	res, err := RunHelperWithResult(runtimeDir, "apply", runner, argsFn, ElevatedApplyRequest{IP: "35.186.224.25"}, 5*time.Second)
	if err != nil {
		t.Fatalf("RunHelperWithResult: %v", err)
	}
	if !res.OK || !res.Changed || res.Message != "applied" {
		t.Fatalf("res = %+v", res)
	}
	if _, err := os.Stat(capturedReq); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("req file leaked: %v", err)
	}
	if _, err := os.Stat(capturedRes); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("res file leaked: %v", err)
	}
	entries, err := os.ReadDir(runtimeDir)
	if err != nil || len(entries) != 0 {
		t.Errorf("runtimeDir not empty after cleanup: %v, %v", entries, err)
	}
}

func TestRunHelperWithResult_FallbackAndErrors(t *testing.T) {
	t.Parallel()
	// Fallback when runtimeDir is a regular file (cannot MkdirAll beneath it).
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	argsFn := func(reqPath, resPath string) []string { return []string{reqPath, resPath} }

	_, err := RunHelperWithResult(blocker, "", func(args []string, _ time.Duration) (int, error) {
		return 0, nil
	}, argsFn, ElevatedActionRequest{FlushDNS: true}, time.Second)
	if err == nil || !strings.Contains(err.Error(), "no result") {
		t.Fatalf("no-result exit 0 err = %v; want 'no result'", err)
	}

	// Nil runner / argsFn.
	if _, err := RunHelperWithResult("", "x", nil, argsFn, nil, time.Second); err == nil {
		t.Error("expected nil runner error")
	}
	if _, err := RunHelperWithResult("", "x", func([]string, time.Duration) (int, error) { return 0, nil }, nil, nil, time.Second); err == nil {
		t.Error("expected nil argsFn error")
	}
	// Unmarshalable request.
	if _, err := RunHelperWithResult("", "x", func([]string, time.Duration) (int, error) { return 0, nil }, argsFn, make(chan int), time.Second); err == nil {
		t.Error("expected marshal error")
	}
	// Non-object JSON request must fail.
	if _, err := RunHelperWithResult("", "x", func([]string, time.Duration) (int, error) { return 0, nil }, argsFn, []string{"a"}, time.Second); err == nil {
		t.Errorf("array req must fail")
	}
	// Exit 0 with OK: false returns result message error.
	_, err = RunHelperWithResult("", "x", func(args []string, _ time.Duration) (int, error) {
		_ = WriteJSONAtomic(args[1], ElevatedResult{OK: false, Message: "rejected"})
		return 0, nil
	}, argsFn, map[string]any{}, time.Second)
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("ok=false exit 0 = %v", err)
	}
	// Exit 0 with OK: false and empty message.
	_, err = RunHelperWithResult("", "x", func(args []string, _ time.Duration) (int, error) {
		_ = WriteJSONAtomic(args[1], ElevatedResult{OK: false})
		return 0, nil
	}, argsFn, map[string]any{}, time.Second)
	if err == nil {
		t.Fatalf("ok=false empty message must fail")
	}
	// Timeout preserves jobDir so late-approved helper is not raced.
	var timedOutJobDir string
	timeoutDir := t.TempDir()
	_, err = RunHelperWithResult(timeoutDir, "to", func(args []string, _ time.Duration) (int, error) {
		timedOutJobDir = filepath.Dir(args[0])
		return -1, ErrWaitTimeout
	}, argsFn, map[string]any{}, time.Second)
	if !errors.Is(err, ErrWaitTimeout) {
		t.Fatalf("expected ErrWaitTimeout, got %v", err)
	}
	if _, statErr := os.Stat(timedOutJobDir); statErr != nil {
		t.Fatalf("expected timed-out jobDir to be preserved, got %v", statErr)
	}
	// context.Canceled also preserves jobDir because child may still be running.
	var canceledJobDir string
	cancelDir := t.TempDir()
	_, err = RunHelperWithResult(cancelDir, "can", func(args []string, _ time.Duration) (int, error) {
		canceledJobDir = filepath.Dir(args[0])
		return -1, context.Canceled
	}, argsFn, ElevatedUpdateRequest{TargetExe: `C:\app\a.exe`}, time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if _, statErr := os.Stat(canceledJobDir); statErr != nil {
		t.Fatalf("expected canceled jobDir to be preserved, got %v", statErr)
	}
	// Typed pointer and value requests inject result fields without losing fields.
	for _, req := range []any{
		&ElevatedApplyRequest{IP: "1.2.3.4"},
		&ElevatedUpdateRequest{TargetExe: `C:\a.exe`},
		&ElevatedActionRequest{FlushDNS: true},
		ElevatedAutostartRequest{Lang: "en"},
		&ElevatedAutostartRequest{Lang: "ru"},
		(*ElevatedApplyRequest)(nil),
		(*ElevatedUpdateRequest)(nil),
		(*ElevatedActionRequest)(nil),
		(*ElevatedAutostartRequest)(nil),
		map[string]any(nil),
	} {
		out, err := injectResultFields(req, `C:\r.json`, "ipc.json")
		if err != nil {
			t.Fatalf("injectResultFields(%T): %v", req, err)
		}
		if out == nil {
			t.Fatalf("injectResultFields(%T) returned nil", req)
		}
	}
	// UAC cancelled.
	if _, err := RunHelperWithResult("", "x", func([]string, time.Duration) (int, error) { return -1, ErrUACCancelled }, argsFn, map[string]any{}, time.Second); !errors.Is(err, ErrUACCancelled) {
		t.Fatalf("expected ErrUACCancelled, got %v", err)
	}
	// Non-zero exit with result message.
	_, err = RunHelperWithResult("", "x", func(args []string, _ time.Duration) (int, error) {
		_ = WriteJSONAtomic(args[1], ElevatedResult{OK: false, Message: "boom"})
		return 2, nil
	}, argsFn, nil, time.Second)
	if err == nil || !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "exit code 2") {
		t.Fatalf("exit 2 with message = %v", err)
	}
	// Non-zero exit without result file.
	if _, err := RunHelperWithResult("", "x", func([]string, time.Duration) (int, error) { return 3, nil }, argsFn, map[string]any{}, time.Second); err == nil || !strings.Contains(err.Error(), "exited with code 3") {
		t.Fatalf("exit 3 = %v", err)
	}
	// Run error with result message.
	sentinel := errors.New("runner failed")
	_, err = RunHelperWithResult("", "x", func(args []string, _ time.Duration) (int, error) {
		_ = WriteJSONAtomic(args[1], ElevatedResult{OK: false, Message: "detail"})
		return -1, sentinel
	}, argsFn, map[string]any{}, time.Second)
	if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), "detail") {
		t.Fatalf("runErr with detail = %v", err)
	}
	// Run error without result file.
	if _, err := RunHelperWithResult("", "x", func([]string, time.Duration) (int, error) { return -1, sentinel }, argsFn, map[string]any{}, time.Second); !errors.Is(err, sentinel) {
		t.Fatalf("runErr = %v", err)
	}
	// Corrupt result file on exit 0.
	if _, err := RunHelperWithResult("", "x", func(args []string, _ time.Duration) (int, error) {
		return 0, os.WriteFile(args[1], []byte("{bad"), 0600)
	}, argsFn, map[string]any{}, time.Second); err == nil {
		t.Error("expected decode error for corrupt result")
	}
	// Corrupt result file with runErr joins both errors.
	_, err = RunHelperWithResult("", "x", func(args []string, _ time.Duration) (int, error) {
		_ = os.WriteFile(args[1], []byte("{bad"), 0600)
		return -1, sentinel
	}, argsFn, map[string]any{}, time.Second)
	if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), "decode json") {
		t.Fatalf("corrupt result + runErr = %v; want joined sentinel and decode error", err)
	}
}

func TestValidateHelperResultPath(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	req := filepath.Join(dir, "apply-request.json")
	res := filepath.Join(dir, "apply-result.json")
	if err := ValidateHelperResultPath(req, res, "apply"); err != nil {
		t.Fatalf("valid path rejected: %v", err)
	}
	if err := ValidateHelperResultPath("", res, "apply"); err == nil {
		t.Error("expected empty reqPath error")
	}
	if err := ValidateHelperResultPath(req, `\\server\share\apply-result.json`, "apply"); err == nil {
		t.Error("expected UNC rejection")
	}
	if err := ValidateHelperResultPath(req, `/\server\share\apply-result.json`, "apply"); err == nil {
		t.Error("expected mixed-slash UNC rejection")
	}
	if err := ValidateHelperResultPath(req, "apply-result.json", "apply"); err == nil {
		t.Error("expected relative path rejection")
	}
	if err := ValidateHelperResultPath(req, filepath.Join(dir, "wrong.json"), "apply"); err == nil {
		t.Error("expected bad filename rejection")
	}
	otherDir := t.TempDir()
	if err := ValidateHelperResultPath(req, filepath.Join(otherDir, "apply-result.json"), "apply"); err == nil {
		t.Error("expected different directory rejection")
	}
	if err := ValidateHelperResultPath(req, filepath.Join(dir, "helper-result.json"), ""); err != nil {
		t.Errorf("default prefix helper-result.json rejected: %v", err)
	}
	if err := ValidateHelperResultPath(`\\server\share\req.json`, `\\server\share\apply-result.json`, "apply"); err == nil {
		t.Error("expected UNC reqPath rejection")
	}
	if err := ValidateHelperResultPath(filepath.Join(dir, "apply-request.json"), filepath.Join(dir, "sub", "apply-result.json"), "apply"); err == nil {
		t.Error("expected mismatched dir rejection")
	}
	// Existing directory at resPath fails non-regular check.
	dirRes := filepath.Join(dir, "apply-result.json")
	if err := os.Mkdir(dirRes, 0700); err == nil {
		if err := ValidateHelperResultPath(req, dirRes, "apply"); err == nil {
			t.Error("expected non-regular dir result rejection")
		}
		_ = os.Remove(dirRes)
	}
	// Missing parent directory fails lstat.
	missingDir := filepath.Join(dir, "nope")
	if err := ValidateHelperResultPath(filepath.Join(missingDir, "apply-request.json"), filepath.Join(missingDir, "apply-result.json"), "apply"); err == nil {
		t.Error("expected missing dir rejection")
	}
}

func TestIPCResultNameAndStaleCleanup(t *testing.T) {
	t.Parallel()
	name, err := GenerateIPCResultName("apply")
	if err != nil {
		t.Fatalf("GenerateIPCResultName: %v", err)
	}
	if err := ValidateIPCResultName(name, "apply"); err != nil {
		t.Fatalf("ValidateIPCResultName(%q): %v", name, err)
	}
	for _, bad := range []string{
		"",
		"../res-apply-0123456789abcdef0123456789abcdef.json",
		"res-other-0123456789abcdef0123456789abcdef.json",
		"res-apply-short.json",
		"res-apply-ZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZ.json",
		"apply-result.json",
	} {
		if err := ValidateIPCResultName(bad, "apply"); err == nil {
			t.Errorf("expected ValidateIPCResultName(%q) error", bad)
		}
	}

	ipcDir := t.TempDir()
	stale := filepath.Join(ipcDir, "res-apply-0123456789abcdef0123456789abcdef.json")
	fresh := filepath.Join(ipcDir, "res-apply-fedcba9876543210fedcba9876543210.json")
	other := filepath.Join(ipcDir, "keep.txt")
	for _, p := range []string{stale, fresh, other} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(stale, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	CleanupStaleIPCResults(ipcDir, 5*time.Minute)
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale IPC result deleted, stat err=%v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh IPC result should survive: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("non-IPC file should survive: %v", err)
	}

	// Edge cases for CleanupStaleIPCResults, normalizeIPCPrefix, writeJSONTemp, checkNotSymlinkOrReparse.
	CleanupStaleIPCResults("", time.Minute)
	CleanupStaleIPCResults(ipcDir, 0)
	CleanupStaleIPCResults(filepath.Join(ipcDir, "missing"), time.Minute)
	if err := os.Mkdir(filepath.Join(ipcDir, "res-sub-dir.json"), 0o700); err == nil {
		CleanupStaleIPCResults(ipcDir, time.Nanosecond)
	}
	if got := normalizeIPCPrefix(" "); got != "helper" {
		t.Errorf("normalizeIPCPrefix(blank) = %q", got)
	}
	f, err := os.CreateTemp(ipcDir, "closed-*")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if err := writeJSONTemp(f, []byte("{}")); err == nil {
		t.Error("expected writeJSONTemp error on closed file")
	}
	if err := checkNotSymlinkOrReparse(other, true); err == nil {
		t.Error("expected checkNotSymlinkOrReparse error for regular file when mustExistDir=true")
	}
}

func TestRunHelperWithResult_PrefersProtectedIPCDir(t *testing.T) {
	t.Parallel()
	runtimeDir := t.TempDir()
	ipcDir := t.TempDir()

	res, err := runHelperWithResultIn(runtimeDir, ipcDir, "apply",
		func(args []string, _ time.Duration) (int, error) {
			var req ElevatedApplyRequest
			if err := ReadJSONBounded(args[0], DefaultMaxJSONBytes, &req); err != nil {
				return -1, err
			}
			if err := ValidateIPCResultName(req.IPCResultName, "apply"); err != nil {
				return -1, err
			}
			// Simulate attacker writing spoofed result into temp dir while elevated helper writes to ipcDir.
			_ = WriteJSONAtomic(args[1], ElevatedResult{OK: false, Message: "spoofed"})
			if err := WriteJSONAtomic(filepath.Join(ipcDir, req.IPCResultName), ElevatedResult{OK: true, Message: "from-ipc", Changed: true}); err != nil {
				return -1, err
			}
			return 0, nil
		},
		func(reqPath, resPath string) []string { return []string{reqPath, resPath} },
		ElevatedApplyRequest{IP: "1.1.1.1", Lang: "en"},
		5*time.Second,
	)
	if err != nil {
		t.Fatalf("runHelperWithResultIn: %v", err)
	}
	if !res.OK || res.Message != "from-ipc" || !res.Changed {
		t.Fatalf("res = %+v; want from-ipc", res)
	}
}
