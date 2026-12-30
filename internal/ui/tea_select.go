package ui

import (
	"context"
	"fmt"
	"io"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

type selectModel struct {
	theme        Theme
	rows         []TableRow
	totalDomains int
	cursor       int
	selected     int
	done         bool
	cancelled    bool
}

func newSelectModel(t Theme, rows []TableRow, totalDomains int) selectModel {
	return selectModel{
		theme:        t,
		rows:         rows,
		totalDomains: totalDomains,
		selected:     -1,
	}
}

func (m selectModel) Init() tea.Cmd { return nil }

func (m selectModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	key := km.String()
	switch key {
	case "up", "k":
		if len(m.rows) > 0 {
			m.cursor = (m.cursor - 1 + len(m.rows)) % len(m.rows)
		}
		return m, nil
	case "down", "j":
		if len(m.rows) > 0 {
			m.cursor = (m.cursor + 1) % len(m.rows)
		}
		return m, nil
	case "enter":
		if len(m.rows) == 0 {
			m.cancelled = true
		} else {
			m.selected = m.cursor
		}
		m.done = true
		return m, tea.Quit
	case "q", "esc", "ctrl+c":
		m.cancelled = true
		m.done = true
		return m, tea.Quit
	}
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		idx := int(key[0] - '1')
		if idx < len(m.rows) {
			m.cursor = idx
			m.selected = idx
			m.done = true
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m selectModel) View() string {
	sel := m.cursor
	if m.done {
		if m.cancelled {
			sel = -1
		} else {
			sel = m.selected
		}
	}
	var b strings.Builder
	b.WriteString(FormatWorkingTable(m.theme, m.rows, m.totalDomains, sel))
	if !m.done && len(m.rows) > 0 {
		maxKey := len(m.rows)
		if maxKey > 9 {
			maxKey = 9
		}
		hint := fmt.Sprintf("↑/↓ выбор IP · Enter применить · 1–%d быстрый выбор · Esc отмена", maxKey)
		b.WriteString(m.theme.Muted(textIndent + hint))
		b.WriteByte('\n')
	}
	return b.String()
}

// RunSelectIP runs an inline Bubble Tea table selector and returns the 0-based selected row index.
func RunSelectIP(ctx context.Context, in io.Reader, out io.Writer, t Theme, rows []TableRow, totalDomains int) (int, error) {
	if len(rows) == 0 {
		return 0, ErrCancelled
	}
	prog := tea.NewProgram(
		newSelectModel(t, rows, totalDomains),
		tea.WithInput(in),
		tea.WithOutput(out),
		tea.WithContext(ctx),
	)
	final, err := prog.Run()
	if err != nil {
		return 0, err
	}
	m, ok := final.(selectModel)
	if !ok || m.cancelled || m.selected < 0 {
		return 0, ErrCancelled
	}
	return m.selected, nil
}
