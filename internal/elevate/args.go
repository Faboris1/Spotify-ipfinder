package elevate

import (
	"errors"
	"strings"
)

// ErrUACCancelled is returned when the user declines the Windows UAC prompt.
var ErrUACCancelled = errors.New("uac cancelled")

// ErrWaitTimeout is returned when waiting for an elevated helper process times out.
var ErrWaitTimeout = errors.New("elevated helper timed out")

// FormatArgs quotes and escapes args according to Windows CommandLineToArgvW
// rules so arguments containing spaces, tabs, quotes, or trailing backslashes
// round-trip losslessly without invoking a shell.
func FormatArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	var sb strings.Builder
	for i, arg := range args {
		if i > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteString(quoteArg(arg))
	}
	return sb.String()
}

func quoteArg(arg string) string {
	if len(arg) == 0 {
		return `""`
	}
	needsQuote := false
	for i := 0; i < len(arg); i++ {
		if arg[i] == ' ' || arg[i] == '\t' || arg[i] == '"' {
			needsQuote = true
			break
		}
	}
	if !needsQuote {
		return arg
	}

	var sb strings.Builder
	sb.WriteByte('"')
	backslashes := 0
	for i := 0; i < len(arg); i++ {
		switch arg[i] {
		case '\\':
			backslashes++
		case '"':
			for j := 0; j < backslashes*2+1; j++ {
				sb.WriteByte('\\')
			}
			sb.WriteByte('"')
			backslashes = 0
		default:
			for j := 0; j < backslashes; j++ {
				sb.WriteByte('\\')
			}
			backslashes = 0
			sb.WriteByte(arg[i])
		}
	}
	// Double trailing backslashes before the closing quote.
	for j := 0; j < backslashes*2; j++ {
		sb.WriteByte('\\')
	}
	sb.WriteByte('"')
	return sb.String()
}
