package elevate

import (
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
		HostsPath:    `C:\Windows\System32\drivers\etc\hosts`,
		BackupDir:    `C:\bk`,
		IP:           "35.186.224.25",
		Domains:      []string{"spotify.com"},
		ManagedHosts: []string{"spotify.com"},
		KeepBackups:  20,
		FlushDNS:     true,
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

	res, err := RunHelperWithResult(blocker, "", func(args []string, _ time.Duration) (int, error) {
		return 0, nil
	}, argsFn, ElevatedActionRequest{FlushDNS: true}, time.Second)
	if err != nil || res.OK {
		t.Fatalf("no-result exit 0 = (%+v, %v)", res, err)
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
	// Non-object JSON request passes through.
	if _, err := RunHelperWithResult("", "x", func([]string, time.Duration) (int, error) { return 0, nil }, argsFn, []string{"a"}, time.Second); err != nil {
		t.Errorf("array req unexpected error: %v", err)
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
	// Corrupt result file with runErr returns runErr.
	if _, err := RunHelperWithResult("", "x", func(args []string, _ time.Duration) (int, error) {
		_ = os.WriteFile(args[1], []byte("{bad"), 0600)
		return -1, sentinel
	}, argsFn, map[string]any{}, time.Second); !errors.Is(err, sentinel) {
		t.Fatalf("corrupt result + runErr = %v; want sentinel", err)
	}
}
