//go:build windows

package elevate

import (
	"errors"
	"syscall"
	"testing"
	"unsafe"
)

func TestRelaunchWith(t *testing.T) {
	t.Parallel()

	okExe := func() (string, error) { return `C:\Program Files\App\spotify-ipfinder.exe`, nil }
	okCwd := func() (string, error) { return `C:\Users\Макс\work dir`, nil }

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
		if gotCwd != `C:\Users\Макс\work dir` {
			t.Errorf("cwd = %q", gotCwd)
		}
	})

	t.Run("returns error when ShellExecuteW code <= 32", func(t *testing.T) {
		t.Parallel()
		execFn := func(verb, exe, params, cwd string) (uintptr, error) {
			return 5, errors.New("access denied")
		}
		if err := relaunchWith(execFn, okExe, okCwd, nil); err == nil {
			t.Fatal("expected error for return code 5")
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
		{`C:\Users\Макс\Новая папка\test.txt`, "a&b|c;d^e%f"},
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
}
