package ui

import (
	"context"
	"errors"
	"io"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

// ErrCancelled is returned by interactive Bubble Tea prompts when cancelled by the user.
var ErrCancelled = errors.New("cancelled")

type menuModel struct {
	theme      Theme
	appName    string
	version    string
	statusLine string
	items      []MenuItem
	cursor     int
	selected   string
	done       bool
}

func newMenuModel(t Theme, appName, version, statusLine string, items []MenuItem) menuModel {
	return menuModel{
		theme:      t,
		appName:    appName,
		version:    version,
		statusLine: statusLine,
		items:      items,
	}
}

func (m menuModel) Init() tea.Cmd { return nil }

func (m menuModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	key := km.String()
	switch key {
	case "up", "k":
		if len(m.items) > 0 {
			m.cursor = (m.cursor - 1 + len(m.items)) % len(m.items)
		}
		return m, nil
	case "down", "j":
		if len(m.items) > 0 {
			m.cursor = (m.cursor + 1) % len(m.items)
		}
		return m, nil
	case "enter", " ":
		if len(m.items) == 0 {
			m.selected = "0"
		} else {
			m.selected = m.items[m.cursor].Key
		}
		m.done = true
		return m, tea.Quit
	case "q", "esc", "ctrl+c":
		m.selected = "0"
		m.done = true
		return m, tea.Quit
	}
	for i, it := range m.items {
		if it.Key == key {
			m.cursor = i
			m.selected = it.Key
			m.done = true
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m menuModel) View() string {
	var b strings.Builder
	b.WriteString(formatHeader(m.theme, m.appName, m.version, m.statusLine))
	focused := m.cursor
	if m.done {
		focused = -1
	}
	b.WriteString(formatMenuLines(m.theme, m.items, focused))
	if !m.done {
		b.WriteByte('\n')
		b.WriteString(m.theme.Muted(textIndent + i18n.T("ui.menu.footer")))
		b.WriteByte('\n')
	}
	return b.String()
}

func newInlineProgram(ctx context.Context, in io.Reader, out io.Writer, model tea.Model) *tea.Program {
	opts := []tea.ProgramOption{
		tea.WithInput(in),
		tea.WithOutput(out),
		tea.WithContext(ctx),
	}
	if ctx != nil {
		opts = append(opts, tea.WithoutSignalHandler())
	}
	return tea.NewProgram(model, opts...)
}

// RunMenu runs an inline Bubble Tea menu selector and returns the chosen MenuItem.Key.
// Pressing q, Esc, or Ctrl+C returns "0", nil.
func RunMenu(ctx context.Context, in io.Reader, out io.Writer, t Theme, appName, version, statusLine string, items []MenuItem) (string, error) {
	prog := newInlineProgram(ctx, in, out, newMenuModel(t, appName, version, statusLine, items))
	final, err := prog.Run()
	if err != nil {
		return "", err
	}
	m, ok := final.(menuModel)
	if !ok {
		return "0", nil
	}
	if m.selected == "" {
		return "0", nil
	}
	return m.selected, nil
}
