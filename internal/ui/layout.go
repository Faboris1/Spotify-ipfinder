package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func runeWidth(r rune) int {
	if r >= 0x20 && r < 0x7f {
		return 1
	}
	if r >= 0x00A0 && r <= 0x04FF {
		if r == 0x00AD || (r >= 0x0300 && r <= 0x036F) || (r >= 0x0483 && r <= 0x0489) {
			return 0
		}
		return 1
	}
	return lipgloss.Width(string(r))
}

func fitVisible(s string, width int) string {
	if width <= 0 || s == "" {
		return ""
	}
	plain := StripANSI(s)
	if lipgloss.Width(plain) <= width {
		return plain
	}
	var b strings.Builder
	cur := 0
	for _, r := range plain {
		rw := runeWidth(r)
		if cur+rw > width {
			break
		}
		b.WriteRune(r)
		cur += rw
	}
	return b.String()
}

func padRight(s string, width int) string {
	pad := width - VisibleWidth(s)
	if pad <= 0 {
		return s
	}
	return s + strings.Repeat(" ", pad)
}

func padLeft(s string, width int) string {
	pad := width - VisibleWidth(s)
	if pad <= 0 {
		return s
	}
	return strings.Repeat(" ", pad) + s
}

func padCenter(s string, width int) string {
	pad := width - VisibleWidth(s)
	if pad <= 0 {
		return s
	}
	left := pad / 2
	right := pad - left
	return strings.Repeat(" ", left) + s + strings.Repeat(" ", right)
}
