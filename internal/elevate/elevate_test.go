package elevate

import (
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

func TestFormatArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "nil slice", args: nil, want: ""},
		{name: "empty slice", args: []string{}, want: ""},
		{name: "single simple arg", args: []string{"--check"}, want: "--check"},
		{name: "empty string arg", args: []string{""}, want: `""`},
		{name: "multiple simple args", args: []string{"--apply", "--concurrency", "16"}, want: "--apply --concurrency 16"},
		{name: "arg with spaces", args: []string{`C:\Program Files\Spotify\app.exe`}, want: `"C:\Program Files\Spotify\app.exe"`},
		{name: "arg with tab", args: []string{"foo\tbar"}, want: `"foo	bar"`},
		{name: "embedded quote", args: []string{`a"b`}, want: `"a\"b"`},
		{name: "trailing backslash with space", args: []string{`C:\My Dir\`}, want: `"C:\My Dir\\"`},
		{name: "trailing backslashes no space", args: []string{`C:\Dir\`}, want: `C:\Dir\`},
		{name: "backslashes before quote", args: []string{`a\\"b`}, want: `"a\\\\\"b"`},
		{name: "path with apostrophe and bang", args: []string{`C:\Users\O'Brien\My!Dir\ips.txt`}, want: `C:\Users\O'Brien\My!Dir\ips.txt`},
		{name: "path with spaces apostrophe and bang", args: []string{`C:\Users\O'Brien\My Dir!\ips.txt`}, want: `"C:\Users\O'Brien\My Dir!\ips.txt"`},
		{name: "shell metacharacters preserved", args: []string{`a&b|c;d>e<f^g%PATH%`}, want: `a&b|c;d>e<f^g%PATH%`},
		{name: "cyrillic path with space", args: []string{`C:\Users\Макс\Новая папка\ips.txt`}, want: `"C:\Users\Макс\Новая папка\ips.txt"`},
		{name: "mixed empty and complex", args: []string{"", `a b`, `c\"d\`, "plain"}, want: `"" "a b" "c\\\"d\\" plain`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := FormatArgs(tt.args)
			if got != tt.want {
				t.Errorf("FormatArgs(%q) = %q; want %q", tt.args, got, tt.want)
			}
		})
	}
}

func TestFormatArgs_WindowsRoundTrip(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("CommandLineToArgvW only available on Windows")
	}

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

func TestIsAdmin_Smoke(t *testing.T) {
	t.Parallel()
	_ = IsAdmin()
}
