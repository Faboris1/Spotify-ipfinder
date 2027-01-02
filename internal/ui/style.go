// Package ui provides a minimalist Spotify-themed terminal UI powered by Lip Gloss and Bubble Tea.
package ui

import (
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

const (
	colorGreen       = lipgloss.Color("#1DB954") // Spotify green (7.9:1 on #121212)
	colorBrightGreen = lipgloss.Color("#1ED760") // bright green (9.9:1 on #121212)
	colorWhite       = lipgloss.Color("#FFFFFF") // crisp white (18.7:1 on #121212)
	colorDarkText    = lipgloss.Color("#121212") // dark ink for bright pill backgrounds
	colorSecondary   = lipgloss.Color("#B3B3B3") // secondary text (8.9:1 on #121212)
	colorMuted       = lipgloss.Color("#7A8288") // muted gray (4.9:1 WCAG AA on #121212)
	colorAmber       = lipgloss.Color("#F59E0B") // amber warning (9.0:1 on #121212)
	colorRed         = lipgloss.Color("#F15E6C") // Spotify coral red (5.9:1 on #121212)
	colorSelectedBG  = lipgloss.Color("#1A2E22") // subtle dark-green row highlight
)

var (
	trueColorRenderer *lipgloss.Renderer
	asciiRenderer     *lipgloss.Renderer
	fgStyles          map[fgStyleKey]lipgloss.Style
	rowStyles         map[fgStyleKey]lipgloss.Style
	borderColorStyles map[lipgloss.Color]lipgloss.Style
	borderPlainStyle  lipgloss.Style
	yesPillStyle      lipgloss.Style
	noPillStyle       lipgloss.Style
	boldStyle         lipgloss.Style
)

type fgStyleKey struct {
	fg   lipgloss.Color
	bold bool
}

func init() {
	trueColorRenderer = lipgloss.NewRenderer(io.Discard)
	trueColorRenderer.SetColorProfile(termenv.TrueColor)
	asciiRenderer = lipgloss.NewRenderer(io.Discard)
	asciiRenderer.SetColorProfile(termenv.Ascii)
	boldStyle = trueColorRenderer.NewStyle().Bold(true)
	yesPillStyle = trueColorRenderer.NewStyle().Foreground(colorDarkText).Background(colorGreen).Bold(true)
	noPillStyle = trueColorRenderer.NewStyle().Foreground(colorDarkText).Background(colorRed).Bold(true)
	borderPlainStyle = asciiRenderer.NewStyle().
		Border(lipgloss.ThickBorder(), false, false, false, true).
		PaddingLeft(2)
	borderColors := []lipgloss.Color{colorGreen, colorAmber, colorRed, colorMuted}
	borderColorStyles = make(map[lipgloss.Color]lipgloss.Style, len(borderColors))
	for _, c := range borderColors {
		borderColorStyles[c] = trueColorRenderer.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(c).
			PaddingLeft(2)
	}
	colors := []lipgloss.Color{
		colorGreen, colorBrightGreen, colorWhite,
		colorSecondary, colorMuted, colorAmber, colorRed,
	}
	fgStyles = make(map[fgStyleKey]lipgloss.Style, len(colors)*2)
	rowStyles = make(map[fgStyleKey]lipgloss.Style, len(colors)*2)
	for _, c := range colors {
		for _, bold := range []bool{false, true} {
			st := trueColorRenderer.NewStyle().Foreground(c)
			rst := trueColorRenderer.NewStyle().Foreground(c).Background(colorSelectedBG)
			if bold {
				st = st.Bold(true)
				rst = rst.Bold(true)
			}
			k := fgStyleKey{fg: c, bold: bold}
			fgStyles[k] = st
			rowStyles[k] = rst
		}
	}
}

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

func (t Theme) renderer() *lipgloss.Renderer {
	if t.Color {
		return trueColorRenderer
	}
	return asciiRenderer
}

func (t Theme) borderStyle(barColor lipgloss.Color) lipgloss.Style {
	if !t.Color {
		return borderPlainStyle
	}
	if st, ok := borderColorStyles[barColor]; ok {
		return st
	}
	return trueColorRenderer.NewStyle().
		Border(lipgloss.ThickBorder(), false, false, false, true).
		BorderForeground(barColor).
		PaddingLeft(2)
}

func (t Theme) renderFG(fg lipgloss.Color, bold bool, s string) string {
	if !t.Color || s == "" {
		return s
	}
	if st, ok := fgStyles[fgStyleKey{fg: fg, bold: bold}]; ok {
		return st.Render(s)
	}
	st := t.renderer().NewStyle().Foreground(fg)
	if bold {
		st = st.Bold(true)
	}
	return st.Render(s)
}

func (t Theme) renderRowCell(fg lipgloss.Color, bold bool, s string) string {
	if !t.Color || s == "" {
		return s
	}
	if st, ok := rowStyles[fgStyleKey{fg: fg, bold: bold}]; ok {
		return st.Render(s)
	}
	st := t.renderer().NewStyle().Foreground(fg).Background(colorSelectedBG)
	if bold {
		st = st.Bold(true)
	}
	return st.Render(s)
}

// Green styles s with Spotify brand green (#1DB954).
func (t Theme) Green(s string) string { return t.renderFG(colorGreen, false, s) }

// BrightGreen styles s with bright Spotify green (#1ED760).
func (t Theme) BrightGreen(s string) string { return t.renderFG(colorBrightGreen, false, s) }

// Bold styles s as bold text.
func (t Theme) Bold(s string) string {
	if !t.Color || s == "" {
		return s
	}
	return boldStyle.Render(s)
}

// BoldWhite styles s as crisp bold white text (#FFFFFF).
func (t Theme) BoldWhite(s string) string { return t.renderFG(colorWhite, true, s) }

// Secondary styles s with secondary gray (#B3B3B3).
func (t Theme) Secondary(s string) string { return t.renderFG(colorSecondary, false, s) }

// Muted styles s with WCAG AA muted gray (#7A8288).
func (t Theme) Muted(s string) string { return t.renderFG(colorMuted, false, s) }

// Amber styles s with amber (#F59E0B).
func (t Theme) Amber(s string) string { return t.renderFG(colorAmber, false, s) }

// Red styles s with Spotify coral red (#F15E6C).
func (t Theme) Red(s string) string { return t.renderFG(colorRed, false, s) }

func (t Theme) boldGreen(s string) string { return t.renderFG(colorGreen, true, s) }

// AccentDot returns the Spotify brand status dot in green (#1DB954).
func (t Theme) AccentDot() string { return t.Green("●") }

// StripANSI removes ANSI CSI, OSC, DCS/SOS/PM/APC, C1 control introducers, and 2-byte/nF ESC sequences from s.
func StripANSI(s string) string {
	if !hasEscapeLead(s) {
		return s
	}
	return stripEscapes(s, false)
}

// SanitizeText strips ANSI escape sequences, C0/C1 control characters
// (including \r, \n, \x00..\x1f, \x7f, and U+0080..U+009f), Unicode line/paragraph
// separators (U+2028..U+2029), and BiDi override/isolate controls (U+202A..U+202E,
// U+2066..U+2069) while preserving valid UTF-8.
func SanitizeText(s string) string {
	if s == "" || isCleanUTF8(s) {
		return s
	}
	return stripEscapes(s, true)
}

func stripEscapes(s string, stripControls bool) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\x1b' {
			i = skipESCSequence(s, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if next, ok := skipC1Introducer(s, i+size, r); ok {
			i = next
			continue
		}
		if stripControls && isForbiddenRune(r) {
			i += size
			continue
		}
		b.WriteRune(r)
		i += size
	}
	return b.String()
}

func skipC1Introducer(s string, next int, r rune) (int, bool) {
	switch r {
	case 0x9b:
		return skipCSI(s, next), true
	case 0x9d:
		return skipOSC(s, next), true
	case 0x90, 0x98, 0x9e, 0x9f:
		return skipStringSeq(s, next), true
	default:
		return 0, false
	}
}

func isForbiddenRune(r rune) bool {
	return r <= 0x1f || r == 0x7f || (r >= 0x80 && r <= 0x9f) ||
		(r >= 0x2028 && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

func hasEscapeLead(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == '\x1b' {
			return true
		}
		if b == 0xc2 && i+1 < len(s) {
			switch s[i+1] {
			case 0x90, 0x98, 0x9b, 0x9d, 0x9e, 0x9f:
				return true
			}
		}
	}
	return false
}

func isCleanUTF8(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 {
			return false
		}
		if b < 0x7f {
			continue
		}
		if b == 0x7f {
			return false
		}
		if b == 0xc2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9f {
			return false
		}
		if b == 0xe2 && i+2 < len(s) {
			b1, b2 := s[i+1], s[i+2]
			if (b1 == 0x80 && b2 >= 0xa8 && b2 <= 0xae) || (b1 == 0x81 && b2 >= 0xa6 && b2 <= 0xa9) {
				return false
			}
		}
	}
	return true
}

func skipESCSequence(s string, i int) int {
	if i+1 >= len(s) {
		return i + 1
	}
	next := s[i+1]
	switch next {
	case '[':
		return skipCSI(s, i+2)
	case ']':
		return skipOSC(s, i+2)
	case 'P', 'X', '^', '_':
		return skipStringSeq(s, i+2)
	}
	if next >= 0x20 && next <= 0x2f {
		return skipNF(s, i+2)
	}
	return i + 2
}

func skipNF(s string, i int) int {
	for i < len(s) {
		c := s[i]
		if c == '\x1b' {
			return i
		}
		i++
		if c >= 0x30 && c <= 0x7e {
			return i
		}
	}
	return i
}

func skipCSI(s string, i int) int {
	for i < len(s) {
		c := s[i]
		if c == '\x1b' {
			return i
		}
		i++
		if c >= 0x40 && c <= 0x7e {
			return i
		}
	}
	return i
}

func skipOSC(s string, i int) int {
	for i < len(s) {
		if s[i] == '\x07' {
			return i + 1
		}
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '\\' {
			return i + 2
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == 0x9c {
			return i + size
		}
		i += size
	}
	return i
}

func skipStringSeq(s string, i int) int {
	for i < len(s) {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '\\' {
			return i + 2
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == 0x9c {
			return i + size
		}
		i += size
	}
	return i
}

// VisibleWidth returns the terminal column count of s using Lip Gloss width rules.
func VisibleWidth(s string) int {
	return lipgloss.Width(s)
}
