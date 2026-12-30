package elevate

import (
	"testing"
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
		{name: "cyrillic path with space", args: []string{`C:\Users\Иван\Новая папка\ips.txt`}, want: `"C:\Users\Иван\Новая папка\ips.txt"`},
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

func TestIsAdmin_Smoke(t *testing.T) {
	t.Parallel()
	first := IsAdmin()
	second := IsAdmin()
	if first != second {
		t.Errorf("IsAdmin() returned inconsistent values across consecutive calls: %v vs %v", first, second)
	}
}

func TestRelaunchElevatedWithArgs_Signature(t *testing.T) {
	t.Parallel()
	var fn func([]string) error = RelaunchElevatedWithArgs
	if fn == nil {
		t.Fatal("RelaunchElevatedWithArgs must not be nil")
	}
}
