package ui

import (
	"context"
	"io"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

type selectModel struct {
	theme        Theme
	rows         []TableRow
	totalDomains int
	cursor       int
	offset       int
	height       int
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

func (m selectModel) maxVisibleRows() int {
	if m.height <= 0 {
		return len(m.rows)
	}
	// Reserve header, column line, separators, caption, and footer (~7 lines).
	return max(3, m.height-7)
}

func (m *selectModel) clampOffset() {
	vis := m.maxVisibleRows()
	if vis <= 0 || len(m.rows) <= vis {
		m.offset = 0
		return
	}
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+vis {
		m.offset = m.cursor - vis + 1
	}
	maxOff := len(m.rows) - vis
	if m.offset > maxOff {
		m.offset = maxOff
	}
	if m.offset < 0 {
		m.offset = 0
	}
}

func (m selectModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if ws, ok := msg.(tea.WindowSizeMsg); ok {
		m.height = ws.Height
		m.clampOffset()
		return m, nil
	}
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	key := km.String()
	switch key {
	case "up", "k":
		if len(m.rows) > 0 {
			m.cursor = (m.cursor - 1 + len(m.rows)) % len(m.rows)
			m.clampOffset()
		}
		return m, nil
	case "down", "j":
		if len(m.rows) > 0 {
			m.cursor = (m.cursor + 1) % len(m.rows)
			m.clampOffset()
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
			m.clampOffset()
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
	rows := m.rows
	if vis := m.maxVisibleRows(); vis > 0 && len(rows) > vis {
		end := min(m.offset+vis, len(rows))
		rows = rows[m.offset:end]
		if sel >= 0 {
			sel -= m.offset
		}
	}
	var b strings.Builder
	b.WriteString(formatWorkingTableWithTotal(m.theme, rows, m.totalDomains, sel, len(m.rows)))
	if !m.done && len(m.rows) > 0 {
		maxKey := len(m.rows)
		if maxKey > 9 {
			maxKey = 9
		}
		hint := i18n.Tf("ui.select.footer", maxKey)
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
	opts := []tea.ProgramOption{
		tea.WithInput(in),
		tea.WithOutput(out),
		tea.WithContext(ctx),
	}
	if ctx != nil {
		opts = append(opts, tea.WithoutSignalHandler())
	}
	prog := tea.NewProgram(newSelectModel(t, rows, totalDomains), opts...)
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
