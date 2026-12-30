// Package ui provides a minimalist Spotify-themed terminal UI powered by Lip Gloss and Bubble Tea.
package ui

import (
	"io"
	"os"
	"strings"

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
)

func init() {
	trueColorRenderer = lipgloss.NewRenderer(io.Discard)
	trueColorRenderer.SetColorProfile(termenv.TrueColor)
	asciiRenderer = lipgloss.NewRenderer(io.Discard)
	asciiRenderer.SetColorProfile(termenv.Ascii)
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

func (t Theme) renderFG(fg lipgloss.Color, bold bool, s string) string {
	if !t.Color || s == "" {
		return s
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
	return t.renderer().NewStyle().Bold(true).Render(s)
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

// VisibleWidth returns the terminal column count of s using Lip Gloss width rules.
func VisibleWidth(s string) int {
	return lipgloss.Width(s)
}
