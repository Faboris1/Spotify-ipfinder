package winutil

import "strings"

// FormatCommandLine quotes and escapes args according to Windows
// CommandLineToArgvW rules so arguments containing spaces, tabs, quotes, or
// trailing backslashes round-trip losslessly without invoking a shell.
func FormatCommandLine(args []string) string {
	if len(args) == 0 {
		return ""
	}
	var sb strings.Builder
	for i, arg := range args {
		if i > 0 {
			sb.WriteByte(' ')
		}
		appendQuotedArg(&sb, arg)
	}
	return sb.String()
}

func needsCommandLineQuote(arg string) bool {
	for i := 0; i < len(arg); i++ {
		if arg[i] == ' ' || arg[i] == '\t' || arg[i] == '"' {
			return true
		}
	}
	return false
}

func appendQuotedArg(sb *strings.Builder, arg string) {
	if len(arg) == 0 {
		sb.WriteString(`""`)
		return
	}
	if !needsCommandLineQuote(arg) {
		sb.WriteString(arg)
		return
	}
	sb.Grow(len(arg) + 2)
	sb.WriteByte('"')
	backslashes := 0
	for i := 0; i < len(arg); i++ {
		switch arg[i] {
		case '\\':
			backslashes++
		case '"':
			writeBackslashes(sb, backslashes*2+1)
			sb.WriteByte('"')
			backslashes = 0
		default:
			writeBackslashes(sb, backslashes)
			backslashes = 0
			sb.WriteByte(arg[i])
		}
	}
	// Double trailing backslashes before the closing quote.
	writeBackslashes(sb, backslashes*2)
	sb.WriteByte('"')
}

func writeBackslashes(sb *strings.Builder, n int) {
	for i := 0; i < n; i++ {
		sb.WriteByte('\\')
	}
}
