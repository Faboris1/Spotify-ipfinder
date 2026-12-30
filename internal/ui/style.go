// Package ui provides a minimalist Spotify-themed terminal UI using only the Go standard library.
package ui

import (
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const (
	ansiGreen       = "38;2;29;185;84"     // #1DB954 Spotify green (7.9:1 on #121212)
	ansiBrightGreen = "38;2;30;215;96"     // #1ED760 bright green (9.9:1 on #121212)
	ansiBold        = "1"                  // bold
	ansiBoldWhite   = "1;38;2;255;255;255" // #FFFFFF bold white (18.7:1 on #121212)
	ansiSecondary   = "38;2;179;179;179"   // #B3B3B3 secondary text (8.9:1 on #121212)
	ansiMuted       = "38;2;122;130;136"   // #7A8288 muted gray (4.9:1 WCAG AA on #121212)
	ansiAmber       = "38;2;245;158;11"    // #F59E0B amber warning (9.0:1 on #121212)
	ansiRed         = "38;2;241;94;108"    // #F15E6C Spotify coral red (5.9:1 on #121212)
)

// Theme controls ANSI color and animation rendering.
type Theme struct {
	Color   bool
	Animate bool
}

// NewTheme returns a Theme enabling color and animation only when w is a TTY,
// noColor is false, and NO_COLOR is unset or empty.
func NewTheme(w io.Writer, noColor bool) Theme {
	val, _ := os.LookupEnv("NO_COLOR")
	enabled := themeEnabled(IsTTY(w), noColor, val)
	return Theme{Color: enabled, Animate: enabled}
}

func themeEnabled(isTTY, noColor bool, noColorEnv string) bool {
	return isTTY && !noColor && noColorEnv == ""
}

func (t Theme) wrap(code, s string) string {
	if !t.Color || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// Green styles s with Spotify brand green (#1DB954).
func (t Theme) Green(s string) string { return t.wrap(ansiGreen, s) }

// BrightGreen styles s with bright Spotify green (#1ED760).
func (t Theme) BrightGreen(s string) string { return t.wrap(ansiBrightGreen, s) }

// Bold styles s as bold text.
func (t Theme) Bold(s string) string { return t.wrap(ansiBold, s) }

// BoldWhite styles s as crisp bold white text (#FFFFFF).
func (t Theme) BoldWhite(s string) string { return t.wrap(ansiBoldWhite, s) }

// Secondary styles s with secondary gray (#B3B3B3).
func (t Theme) Secondary(s string) string { return t.wrap(ansiSecondary, s) }

// Muted styles s with WCAG AA muted gray (#7A8288).
func (t Theme) Muted(s string) string { return t.wrap(ansiMuted, s) }

// Amber styles s with amber (#F59E0B).
func (t Theme) Amber(s string) string { return t.wrap(ansiAmber, s) }

// Red styles s with Spotify coral red (#F15E6C).
func (t Theme) Red(s string) string { return t.wrap(ansiRed, s) }

func (t Theme) boldGreen(s string) string { return t.wrap(ansiBold+";"+ansiGreen, s) }

// AccentDot returns the Spotify brand status dot in green (#1DB954).
func (t Theme) AccentDot() string { return t.Green("●") }

// MutedDot returns an inactive status dot in muted gray (#7A8288).
func (t Theme) MutedDot() string { return t.Muted("●") }

// StripANSI removes ANSI CSI escape sequences from s.
func StripANSI(s string) string {
	if !strings.ContainsRune(s, '\x1b') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	inCSI := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inCSI {
			if c >= 0x40 && c <= 0x7e {
				inCSI = false
			}
			continue
		}
		if c == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			inCSI = true
			i++
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// VisibleWidth returns the terminal column count of s after stripping ANSI sequences.
func VisibleWidth(s string) int {
	return utf8.RuneCountInString(StripANSI(s))
}
