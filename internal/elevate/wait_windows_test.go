//go:build windows

package elevate

import (
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMapShellExecuteExError(t *testing.T) {
	t.Parallel()
	if err := mapShellExecuteExError(syscall.Errno(1223)); !errors.Is(err, ErrUACCancelled) {
		t.Fatalf("1223 -> %v; want ErrUACCancelled", err)
	}
	other := syscall.Errno(5)
	if err := mapShellExecuteExError(other); !errors.Is(err, other) {
		t.Fatalf("5 -> %v; want %v", err, other)
	}
}

func TestTimeoutMillis(t *testing.T) {
	t.Parallel()
	if got := timeoutMillis(0); got != infiniteWait {
		t.Errorf("0 -> %#x", got)
	}
	if got := timeoutMillis(-time.Second); got != infiniteWait {
		t.Errorf("-1s -> %#x", got)
	}
	if got := timeoutMillis(100 * time.Microsecond); got != 1 {
		t.Errorf("100us -> %d; want 1", got)
	}
	if got := timeoutMillis(2500 * time.Millisecond); got != 2500 {
		t.Errorf("2.5s -> %d; want 2500", got)
	}
	if got := timeoutMillis(2000 * time.Hour); got != infiniteWait-1 {
		t.Errorf("huge -> %#x", got)
	}
}

func TestRunElevatedWaitWith(t *testing.T) {
	t.Parallel()
	okExe := func() (string, error) { return `C:\app\spotify-ipfinder.exe`, nil }
	okCwd := func() (string, error) { return `C:\app`, nil }

	t.Run("success returns exit code and closes handle", func(t *testing.T) {
		t.Parallel()
		closed := false
		var gotVerb, gotParams string
		ops := waitOps{
			shellExecute: func(verb, exe, params, cwd string) (uintptr, error) {
				gotVerb, gotParams = verb, params
				return 0x1234, nil
			},
			wait:        func(h uintptr, ms uint32) (uint32, error) { return waitObject0, nil },
			exitCode:    func(h uintptr) (uint32, error) { return 7, nil },
			closeHandle: func(h uintptr) { closed = h == 0x1234 },
		}
		code, err := runElevatedWaitWith(ops, "runas", okExe, okCwd, []string{"--apply", `a b`}, 3*time.Second)
		if err != nil || code != 7 || !closed {
			t.Fatalf("code=%d err=%v closed=%v", code, err, closed)
		}
		if gotVerb != "runas" || gotParams != `--apply "a b"` {
			t.Fatalf("verb=%q params=%q", gotVerb, gotParams)
		}
	})

	t.Run("propagates UAC cancel", func(t *testing.T) {
		t.Parallel()
		ops := waitOps{
			shellExecute: func(string, string, string, string) (uintptr, error) { return 0, ErrUACCancelled },
		}
		if _, err := runElevatedWaitWith(ops, "runas", okExe, okCwd, nil, time.Second); !errors.Is(err, ErrUACCancelled) {
			t.Fatalf("err = %v; want ErrUACCancelled", err)
		}
	})

	t.Run("handles validation, missing handle, wait and exit errors", func(t *testing.T) {
		t.Parallel()
		noopClose := func(uintptr) {}
		if _, err := runElevatedWaitWith(waitOps{}, "runas", okExe, okCwd, []string{"bad\x00"}, time.Second); err == nil {
			t.Error("expected NUL error")
		}
		if _, err := runElevatedWaitWith(waitOps{}, "runas", func() (string, error) { return "", errors.New("exe") }, okCwd, nil, time.Second); err == nil {
			t.Error("expected exe error")
		}
		if _, err := runElevatedWaitWith(waitOps{}, "runas", okExe, func() (string, error) { return "", errors.New("cwd") }, nil, time.Second); err == nil {
			t.Error("expected cwd error")
		}
		noHandle := waitOps{
			shellExecute: func(string, string, string, string) (uintptr, error) { return 0, nil },
		}
		if _, err := runElevatedWaitWith(noHandle, "runas", okExe, okCwd, nil, time.Second); !errors.Is(err, errElevatedNoProcessHandle) {
			t.Errorf("no handle err = %v", err)
		}
		timeoutOps := waitOps{
			shellExecute: func(string, string, string, string) (uintptr, error) { return 1, nil },
			wait:         func(uintptr, uint32) (uint32, error) { return waitTimeout, nil },
			closeHandle:  noopClose,
		}
		if _, err := runElevatedWaitWith(timeoutOps, "runas", okExe, okCwd, nil, time.Second); !errors.Is(err, errElevatedWaitTimeout) {
			t.Errorf("timeout err = %v", err)
		}
		waitErrOps := waitOps{
			shellExecute: func(string, string, string, string) (uintptr, error) { return 1, nil },
			wait:         func(uintptr, uint32) (uint32, error) { return 0, errors.New("wait fail") },
			closeHandle:  noopClose,
		}
		if _, err := runElevatedWaitWith(waitErrOps, "runas", okExe, okCwd, nil, time.Second); err == nil || !strings.Contains(err.Error(), "wait fail") {
			t.Errorf("wait err = %v", err)
		}
		badStatusOps := waitOps{
			shellExecute: func(string, string, string, string) (uintptr, error) { return 1, nil },
			wait:         func(uintptr, uint32) (uint32, error) { return 0x80, nil },
			closeHandle:  noopClose,
		}
		if _, err := runElevatedWaitWith(badStatusOps, "runas", okExe, okCwd, nil, time.Second); err == nil || !strings.Contains(err.Error(), "0x80") {
			t.Errorf("bad status err = %v", err)
		}
		exitErrOps := waitOps{
			shellExecute: func(string, string, string, string) (uintptr, error) { return 1, nil },
			wait:         func(uintptr, uint32) (uint32, error) { return waitObject0, nil },
			exitCode:     func(uintptr) (uint32, error) { return 0, errors.New("exit fail") },
			closeHandle:  noopClose,
		}
		if _, err := runElevatedWaitWith(exitErrOps, "runas", okExe, okCwd, nil, time.Second); err == nil || !strings.Contains(err.Error(), "exit fail") {
			t.Errorf("exit err = %v", err)
		}
	})
}

func TestWaitHelpers_InvalidHandle(t *testing.T) {
	t.Parallel()
	if _, err := waitForSingleObject(0, 1); err == nil {
		t.Error("expected waitForSingleObject error on null handle")
	}
	if _, err := getExitCodeProcess(0); err == nil {
		t.Error("expected getExitCodeProcess error on null handle")
	}
	closeProcessHandle(0)
}
