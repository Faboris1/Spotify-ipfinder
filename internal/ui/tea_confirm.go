package ui

import (
	"context"
	"io"

	tea "github.com/charmbracelet/bubbletea"
)

type confirmModel struct {
	theme     Theme
	prompt    string
	choice    bool
	done      bool
	cancelled bool
}

func newConfirmModel(t Theme, prompt string, defaultYes bool) confirmModel {
	return confirmModel{
		theme:  t,
		prompt: prompt,
		choice: defaultYes,
	}
}

func (m confirmModel) Init() tea.Cmd { return nil }

func (m confirmModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch km.String() {
	case "left", "right", "h", "l", "tab":
		m.choice = !m.choice
		return m, nil
	case "y", "Y", "д", "Д":
		m.choice = true
		m.done = true
		return m, tea.Quit
	case "n", "N", "н", "Н":
		m.choice = false
		m.done = true
		return m, tea.Quit
	case "enter":
		m.done = true
		return m, tea.Quit
	case "esc", "ctrl+c":
		m.cancelled = true
		m.done = true
		return m, tea.Quit
	}
	return m, nil
}

func (m confirmModel) View() string {
	prompt := textIndent + m.theme.Green("›") + " " + m.theme.BoldWhite(m.prompt)
	if m.done {
		if m.cancelled {
			return prompt + "  " + m.theme.Muted("отменено") + "\n"
		}
		if m.choice {
			return prompt + "  " + m.theme.BrightGreen("Да") + "\n"
		}
		return prompt + "  " + m.theme.Muted("Нет") + "\n"
	}
	yesPill := m.formatPill(" Да ", m.choice, true)
	noPill := m.formatPill(" Нет ", !m.choice, false)
	return prompt + "  " + yesPill + "  " + noPill + "\n"
}

func (m confirmModel) formatPill(label string, active, isYes bool) string {
	text := "[" + label + "]"
	if !active {
		return "  " + m.theme.Muted(text)
	}
	marker := m.theme.BrightGreen("❯") + " "
	if !m.theme.Color {
		return marker + text
	}
	bg := colorRed
	if isYes {
		bg = colorGreen
	}
	pill := m.theme.renderer().NewStyle().
		Foreground(colorDarkText).
		Background(bg).
		Bold(true).
		Render(text)
	return marker + pill
}

// RunConfirm runs an inline Bubble Tea Да/Нет toggle confirmation prompt.
func RunConfirm(ctx context.Context, in io.Reader, out io.Writer, t Theme, prompt string, defaultYes bool) (bool, error) {
	prog := tea.NewProgram(
		newConfirmModel(t, prompt, defaultYes),
		tea.WithInput(in),
		tea.WithOutput(out),
		tea.WithContext(ctx),
	)
	final, err := prog.Run()
	if err != nil {
		return false, err
	}
	m, ok := final.(confirmModel)
	if !ok || m.cancelled {
		return false, ErrCancelled
	}
	return m.choice, nil
}
