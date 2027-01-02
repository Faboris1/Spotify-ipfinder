//go:build windows

package elevate

import (
	"context"
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMapShellExecuteExError(t *testing.T) {
	t.Parallel()
	if shellExecExFlags&(seeMaskNoCloseProcess|seeMaskFlagNoUI) != seeMaskNoCloseProcess|seeMaskFlagNoUI {
		t.Fatalf("shellExecExFlags = %#x; want SEE_MASK_NOCLOSEPROCESS | SEE_MASK_FLAG_NO_UI", shellExecExFlags)
	}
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
	okSysDir := func() (string, error) { return `C:\Windows\System32`, nil }
	ctx := context.Background()

	t.Run("success returns exit code, uses system dir cwd, and closes handle", func(t *testing.T) {
		t.Parallel()
		closed := false
		var gotVerb, gotParams, gotCwd string
		ops := waitOps{
			shellExecute: func(verb, exe, params, cwd string) (uintptr, error) {
				gotVerb, gotParams, gotCwd = verb, params, cwd
				return 0x1234, nil
			},
			wait:        func(h uintptr, ms uint32) (uint32, error) { return waitObject0, nil },
			exitCode:    func(h uintptr) (uint32, error) { return 7, nil },
			closeHandle: func(h uintptr) { closed = h == 0x1234 },
		}
		code, err := runElevatedWaitWith(ctx, ops, "runas", okExe, okSysDir, []string{"--apply", `a b`}, 3*time.Second)
		if err != nil || code != 7 || !closed {
			t.Fatalf("code=%d err=%v closed=%v", code, err, closed)
		}
		if gotVerb != "runas" || gotParams != `--apply "a b"` || gotCwd != `C:\Windows\System32` {
			t.Fatalf("verb=%q params=%q cwd=%q", gotVerb, gotParams, gotCwd)
		}
	})

	t.Run("propagates UAC cancel and context cancel", func(t *testing.T) {
		t.Parallel()
		ops := waitOps{
			shellExecute: func(string, string, string, string) (uintptr, error) { return 0, ErrUACCancelled },
		}
		if _, err := runElevatedWaitWith(ctx, ops, "runas", okExe, okSysDir, nil, time.Second); !errors.Is(err, ErrUACCancelled) {
			t.Fatalf("err = %v; want ErrUACCancelled", err)
		}
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := runElevatedWaitWith(canceled, ops, "runas", okExe, okSysDir, nil, time.Second); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled err = %v", err)
		}
	})

	t.Run("handles validation, invalid handles, timeout, wait and exit errors", func(t *testing.T) {
		t.Parallel()
		noopClose := func(uintptr) {}
		if _, err := runElevatedWaitWith(ctx, waitOps{}, "runas", okExe, okSysDir, []string{"bad\x00"}, time.Second); err == nil {
			t.Error("expected NUL error")
		}
		if _, err := runElevatedWaitWith(ctx, waitOps{}, "runas", func() (string, error) { return "", errors.New("exe") }, okSysDir, nil, time.Second); err == nil {
			t.Error("expected exe error")
		}
		if _, err := runElevatedWaitWith(ctx, waitOps{}, "runas", okExe, func() (string, error) { return "", errors.New("sysdir") }, nil, time.Second); err == nil {
			t.Error("expected sysdir error")
		}
		for _, badHandle := range []uintptr{0, ^uintptr(0)} {
			noHandle := waitOps{
				shellExecute: func(string, string, string, string) (uintptr, error) { return badHandle, nil },
			}
			if _, err := runElevatedWaitWith(ctx, noHandle, "runas", okExe, okSysDir, nil, time.Second); !errors.Is(err, errElevatedNoProcessHandle) {
				t.Errorf("bad handle %#x err = %v", badHandle, err)
			}
		}
		timeoutOps := waitOps{
			shellExecute: func(string, string, string, string) (uintptr, error) { return 1, nil },
			wait:         func(uintptr, uint32) (uint32, error) { return waitTimeout, nil },
			closeHandle:  noopClose,
		}
		if _, err := runElevatedWaitWith(ctx, timeoutOps, "runas", okExe, okSysDir, nil, 15*time.Millisecond); !errors.Is(err, ErrWaitTimeout) {
			t.Errorf("timeout err = %v", err)
		}
		waitErrOps := waitOps{
			shellExecute: func(string, string, string, string) (uintptr, error) { return 1, nil },
			wait:         func(uintptr, uint32) (uint32, error) { return 0, errors.New("wait fail") },
			closeHandle:  noopClose,
		}
		if _, err := runElevatedWaitWith(ctx, waitErrOps, "runas", okExe, okSysDir, nil, time.Second); err == nil || !strings.Contains(err.Error(), "wait fail") {
			t.Errorf("wait err = %v", err)
		}
		badStatusOps := waitOps{
			shellExecute: func(string, string, string, string) (uintptr, error) { return 1, nil },
			wait:         func(uintptr, uint32) (uint32, error) { return 0x80, nil },
			closeHandle:  noopClose,
		}
		if _, err := runElevatedWaitWith(ctx, badStatusOps, "runas", okExe, okSysDir, nil, time.Second); err == nil || !strings.Contains(err.Error(), "0x80") {
			t.Errorf("bad status err = %v", err)
		}
		exitErrOps := waitOps{
			shellExecute: func(string, string, string, string) (uintptr, error) { return 1, nil },
			wait:         func(uintptr, uint32) (uint32, error) { return waitObject0, nil },
			exitCode:     func(uintptr) (uint32, error) { return 0, errors.New("exit fail") },
			closeHandle:  noopClose,
		}
		if _, err := runElevatedWaitWith(ctx, exitErrOps, "runas", okExe, okSysDir, nil, time.Second); err == nil || !strings.Contains(err.Error(), "exit fail") {
			t.Errorf("exit err = %v", err)
		}
	})

	t.Run("pollWait stops promptly on context cancel", func(t *testing.T) {
		t.Parallel()
		c, cancel := context.WithCancel(context.Background())
		calls := 0
		err := pollWait(c, func(uintptr, uint32) (uint32, error) {
			calls++
			cancel()
			return waitTimeout, nil
		}, 1, 5*time.Second, 200*time.Millisecond)
		if !errors.Is(err, context.Canceled) || calls != 1 {
			t.Fatalf("err=%v calls=%d", err, calls)
		}
		// slice <= 0 falls back safely to waitPollSlice instead of hanging indefinitely.
		err = pollWait(context.Background(), func(_ uintptr, ms uint32) (uint32, error) {
			if ms == infiniteWait {
				t.Error("pollWait with slice<=0 must not pass infiniteWait")
			}
			return waitObject0, nil
		}, 1, 0, 0)
		if err != nil {
			t.Fatalf("pollWait(slice=0): %v", err)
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
	if _, err := shellExecuteEx("run\x00as", "a", "b", "c"); err == nil {
		t.Error("expected shellExecuteEx NUL encode error")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := RunElevatedWaitCtx(canceled, nil, time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("RunElevatedWaitCtx(canceled) = %v; want context.Canceled", err)
	}
}
