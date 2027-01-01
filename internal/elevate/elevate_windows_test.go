//go:build windows

package elevate

import (
	"errors"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

func TestRelaunchWith(t *testing.T) {
	t.Parallel()

	okExe := func() (string, error) { return `C:\Program Files\App\spotify-ipfinder.exe`, nil }
	okCwd := func() (string, error) { return `C:\Users\User\work dir`, nil }

	t.Run("passes runas verb, exe, escaped args, and cwd", func(t *testing.T) {
		t.Parallel()
		var gotVerb, gotExe, gotParams, gotCwd string
		execFn := func(verb, exe, params, cwd string) (uintptr, error) {
			gotVerb, gotExe, gotParams, gotCwd = verb, exe, params, cwd
			return 42, nil
		}

		err := relaunchWith(execFn, okExe, okCwd, []string{"--apply", `C:\My Dir\ips.txt`})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotVerb != "runas" {
			t.Errorf("verb = %q; want runas", gotVerb)
		}
		if gotExe != `C:\Program Files\App\spotify-ipfinder.exe` {
			t.Errorf("exe = %q", gotExe)
		}
		if gotParams != `--apply "C:\My Dir\ips.txt"` {
			t.Errorf("params = %q", gotParams)
		}
		if gotCwd != `C:\Users\User\work dir` {
			t.Errorf("cwd = %q", gotCwd)
		}
	})

	t.Run("maps ERROR_CANCELLED to ErrUACCancelled", func(t *testing.T) {
		t.Parallel()
		execCancel := func(verb, exe, params, cwd string) (uintptr, error) {
			return 5, syscall.Errno(1223)
		}
		if err := relaunchWith(execCancel, okExe, okCwd, nil); !errors.Is(err, ErrUACCancelled) {
			t.Fatalf("relaunchWith(ERROR_CANCELLED) = %v; want ErrUACCancelled", err)
		}
		if err := formatShellExecuteError(0, syscall.Errno(1223)); !errors.Is(err, ErrUACCancelled) {
			t.Fatalf("formatShellExecuteError(1223) = %v; want ErrUACCancelled", err)
		}
	})

	t.Run("returns error when ShellExecuteW code <= 32", func(t *testing.T) {
		t.Parallel()
		execFn := func(verb, exe, params, cwd string) (uintptr, error) {
			return 5, errors.New("access denied")
		}
		err := relaunchWith(execFn, okExe, okCwd, nil)
		if err == nil {
			t.Fatal("expected error for return code 5")
		}
		if !strings.Contains(err.Error(), "code 5: access denied") {
			t.Errorf("unexpected error message: %v", err)
		}
	})

	t.Run("boundary code 32 fails and code 33 succeeds", func(t *testing.T) {
		t.Parallel()
		exec32 := func(verb, exe, params, cwd string) (uintptr, error) {
			return 32, syscall.Errno(0)
		}
		err := relaunchWith(exec32, okExe, okCwd, nil)
		if err == nil {
			t.Fatal("expected error for return code 32")
		}
		if !strings.Contains(err.Error(), "code 32: DLL not found") {
			t.Errorf("unexpected code 32 message: %v", err)
		}
		if strings.Contains(strings.ToLower(err.Error()), "completed successfully") {
			t.Errorf("errno 0 must not leak into error message: %v", err)
		}

		exec33 := func(verb, exe, params, cwd string) (uintptr, error) {
			return 33, syscall.Errno(0)
		}
		if err := relaunchWith(exec33, okExe, okCwd, nil); err != nil {
			t.Fatalf("expected success for return code 33, got: %v", err)
		}
	})

	t.Run("errno 0 omits misleading callErr for mapped codes", func(t *testing.T) {
		t.Parallel()
		codes := map[uintptr]string{
			0:  "out of memory or resources",
			2:  "file not found",
			3:  "path not found",
			5:  "access denied",
			8:  "not enough memory",
			26: "sharing violation",
			27: "filename association incomplete or invalid",
			28: "DDE transaction timed out",
			29: "DDE transaction failed",
			30: "DDE transaction busy",
			31: "no application associated with file extension",
			32: "DLL not found",
			99: "unknown ShellExecuteW error",
		}
		for code, wantMsg := range codes {
			err := formatShellExecuteError(code, syscall.Errno(0))
			if !strings.Contains(err.Error(), wantMsg) {
				t.Errorf("code %d: got %q, want substring %q", code, err.Error(), wantMsg)
			}
			if strings.Contains(strings.ToLower(err.Error()), "completed successfully") {
				t.Errorf("code %d: errno 0 leaked into %q", code, err.Error())
			}
		}
	})

	t.Run("empty args slice passes empty params", func(t *testing.T) {
		t.Parallel()
		var gotParams string
		execFn := func(verb, exe, params, cwd string) (uintptr, error) {
			gotParams = params
			return 42, nil
		}
		if err := relaunchWith(execFn, okExe, okCwd, []string{}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotParams != "" {
			t.Errorf("params = %q; want empty", gotParams)
		}
	})

	t.Run("rejects NUL byte in args before calling execFn", func(t *testing.T) {
		t.Parallel()
		execFn := func(verb, exe, params, cwd string) (uintptr, error) {
			t.Fatal("execFn must not be called for NUL arg")
			return 0, nil
		}
		err := relaunchWith(execFn, okExe, okCwd, []string{"--check", "bad\x00arg"})
		if err == nil {
			t.Fatal("expected error for NUL byte arg")
		}
		if !strings.Contains(err.Error(), "NUL") {
			t.Errorf("unexpected error: %v", err)
		}
	})

	t.Run("returns error when executable resolution fails", func(t *testing.T) {
		t.Parallel()
		badExe := func() (string, error) { return "", errors.New("no exe") }
		execFn := func(verb, exe, params, cwd string) (uintptr, error) {
			t.Fatal("execFn must not be called")
			return 0, nil
		}
		if err := relaunchWith(execFn, badExe, okCwd, nil); err == nil {
			t.Fatal("expected error when exe resolution fails")
		}
	})

	t.Run("returns error when getwd fails", func(t *testing.T) {
		t.Parallel()
		badCwd := func() (string, error) { return "", errors.New("no cwd") }
		execFn := func(verb, exe, params, cwd string) (uintptr, error) {
			t.Fatal("execFn must not be called")
			return 0, nil
		}
		if err := relaunchWith(execFn, okExe, badCwd, nil); err == nil {
			t.Fatal("expected error when getwd fails")
		}
	})
}

func TestFormatArgs_WindowsRoundTrip(t *testing.T) {
	cases := [][]string{
		{"--apply", "--hosts", `C:\Users\O'Brien\My! Dir\hosts`},
		{"", "simple", `with spaces`, `embedded"quote`, `trail\`, `trail space\`, `two\\`, `mixed\\"end\`},
		{`C:\Users\Иван\Новая папка\test.txt`, "a&b|c;d^e%f"},
	}

	for _, args := range cases {
		cmdLine := `"app.exe" ` + FormatArgs(args)
		ptr, err := syscall.UTF16PtrFromString(cmdLine)
		if err != nil {
			t.Fatalf("UTF16PtrFromString(%q): %v", cmdLine, err)
		}
		var argc int32
		argv, err := syscall.CommandLineToArgv(ptr, &argc)
		if err != nil {
			t.Fatalf("CommandLineToArgv(%q): %v", cmdLine, err)
		}
		got := make([]string, 0, argc-1)
		for i := int32(1); i < argc; i++ {
			got = append(got, syscall.UTF16ToString(argv[i][:]))
		}
		_, _ = syscall.LocalFree(syscall.Handle(unsafe.Pointer(argv)))
		if len(got) != len(args) {
			t.Fatalf("round-trip len mismatch for %q -> %q: got %q (%d), want %d", args, cmdLine, got, len(got), len(args))
		}
		for i := range args {
			if got[i] != args[i] {
				t.Errorf("round-trip arg[%d] mismatch for %q: got %q, want %q", i, cmdLine, got[i], args[i])
			}
		}
	}
}

func TestEncodeShellExecuteArgs(t *testing.T) {
	t.Parallel()

	v, e, p, c, err := encodeShellExecuteArgs("runas", `C:\App\app.exe`, `--apply`, `C:\Work`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v == nil || e == nil || p == nil || c == nil {
		t.Fatal("expected all UTF-16 pointers to be non-nil")
	}

	cases := []struct {
		name                   string
		verb, exe, params, cwd string
	}{
		{name: "NUL in verb", verb: "run\x00as", exe: "a", params: "b", cwd: "c"},
		{name: "NUL in exe", verb: "runas", exe: "a\x00", params: "b", cwd: "c"},
		{name: "NUL in params", verb: "runas", exe: "a", params: "b\x00", cwd: "c"},
		{name: "NUL in cwd", verb: "runas", exe: "a", params: "b", cwd: "c\x00"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, _, _, _, err := encodeShellExecuteArgs(tc.verb, tc.exe, tc.params, tc.cwd); err == nil {
				t.Errorf("expected encoding error for %s", tc.name)
			}
		})
	}
	if _, err := defaultShellExecute("run\x00as", "a", "b", "c"); err == nil {
		t.Error("expected defaultShellExecute NUL encode error")
	}
	if err := RelaunchElevatedWithArgs([]string{"bad\x00arg"}); err == nil {
		t.Error("expected RelaunchElevatedWithArgs NUL error")
	}
}
