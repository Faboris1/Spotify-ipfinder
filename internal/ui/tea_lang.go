package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

const (
	langPickerHeader  = "Выберите язык / Choose language"
	langPickerMaxTry  = 3
	langPickerPrompt  = "Выберите номер [1–2] / Choose [1–2]:"
	langPickerInvalid = "Введите 1 или 2 / Enter 1 or 2"
)

type langOption struct {
	key  string
	lang i18n.Lang
	name string
}

var langOptions = [2]langOption{
	{key: "1", lang: i18n.LangRU, name: i18n.DisplayName(i18n.LangRU)},
	{key: "2", lang: i18n.LangEN, name: i18n.DisplayName(i18n.LangEN)},
}

type langModel struct {
	theme     Theme
	appName   string
	version   string
	cursor    int
	selected  i18n.Lang
	done      bool
	cancelled bool
}

func newLangModel(t Theme, appName, version string) langModel {
	cursor := 0
	if i18n.Current() == i18n.LangEN {
		cursor = 1
	}
	return langModel{
		theme:   t,
		appName: appName,
		version: version,
		cursor:  cursor,
	}
}

func (m langModel) Init() tea.Cmd { return nil }

func (m langModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch km.String() {
	case "up", "k":
		m.cursor = (m.cursor - 1 + len(langOptions)) % len(langOptions)
		return m, nil
	case "down", "j":
		m.cursor = (m.cursor + 1) % len(langOptions)
		return m, nil
	case "1":
		return m.pickIndex(0)
	case "2":
		return m.pickIndex(1)
	case "enter", " ":
		return m.pickIndex(m.cursor)
	case "q", "esc", "ctrl+c":
		m.cancelled = true
		m.done = true
		return m, tea.Quit
	}
	return m, nil
}

func (m langModel) pickIndex(idx int) (tea.Model, tea.Cmd) {
	m.cursor = idx
	m.selected = langOptions[idx].lang
	m.done = true
	return m, tea.Quit
}

func (m langModel) View() string {
	var b strings.Builder
	b.WriteString(formatHeader(m.theme, m.appName, m.version, langPickerHeader))
	if m.done {
		if m.cancelled {
			b.WriteString(textIndent + m.theme.Muted(i18n.T("ui.confirm.cancelled")) + "\n")
			return b.String()
		}
		msg := i18n.Forf(m.selected, "ui.lang.saved", i18n.DisplayName(m.selected))
		b.WriteString(textIndent + "✅ " + m.theme.BrightGreen(msg) + "\n")
		return b.String()
	}
	items := langMenuItems()
	b.WriteString(formatMenuLines(m.theme, items, m.cursor))
	b.WriteByte('\n')
	b.WriteString(m.theme.Muted(textIndent + i18n.T("ui.lang.footer")))
	b.WriteByte('\n')
	return b.String()
}

func langMenuItems() []MenuItem {
	items := make([]MenuItem, len(langOptions))
	cur := i18n.Current()
	for i, opt := range langOptions {
		items[i] = MenuItem{
			Key:     opt.key,
			Title:   opt.name,
			Primary: opt.lang == cur,
		}
	}
	return items
}

// RunLanguagePicker lets the user choose Russian or English.
// It uses an inline Bubble Tea menu (without alt-screen) when t.Animate is true,
// and falls back to a plain-text prompt otherwise. Returns ErrCancelled on Esc/q/Ctrl+C.
func RunLanguagePicker(ctx context.Context, in io.Reader, out io.Writer, t Theme, appName, version string) (i18n.Lang, error) {
	if !t.Animate {
		return runPlainLanguagePicker(ctx, in, out, t, appName, version)
	}
	opts := []tea.ProgramOption{
		tea.WithInput(in),
		tea.WithOutput(out),
		tea.WithContext(ctx),
	}
	if ctx != nil {
		opts = append(opts, tea.WithoutSignalHandler())
	}
	prog := tea.NewProgram(newLangModel(t, appName, version), opts...)
	final, err := prog.Run()
	if err != nil {
		return "", err
	}
	m, ok := final.(langModel)
	if !ok || m.cancelled || m.selected == "" {
		return "", ErrCancelled
	}
	return m.selected, nil
}

func runPlainLanguagePicker(ctx context.Context, in io.Reader, out io.Writer, t Theme, appName, version string) (i18n.Lang, error) {
	if in == nil {
		return "", ErrCancelled
	}
	if out == nil {
		out = io.Discard
	}
	RenderHeader(out, t, appName, version, langPickerHeader)
	RenderMenu(out, t, langMenuItems())
	fmt.Fprintln(out)
	for attempt := 0; attempt < langPickerMaxTry; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
		RenderPrompt(out, t, langPickerPrompt)
		line, err := readLineCtx(ctx, in)
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		if errors.Is(err, io.EOF) && strings.TrimSpace(line) == "" {
			return "", ErrCancelled
		}
		if lang, cancelled, ok := parseLangChoice(line); ok {
			if cancelled {
				return "", ErrCancelled
			}
			return lang, nil
		}
		if errors.Is(err, io.EOF) {
			return "", ErrCancelled
		}
		RenderStepWarn(out, t, langPickerInvalid)
	}
	return "", ErrCancelled
}

func readLineCtx(ctx context.Context, in io.Reader) (string, error) {
	if ctx == nil || ctx.Done() == nil {
		return readLineByteByByte(nil, in)
	}
	type result struct {
		line string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := readLineByteByByte(ctx, in)
		ch <- result{line: line, err: err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		return res.line, res.err
	}
}

func readLineByteByByte(ctx context.Context, in io.Reader) (string, error) {
	var b strings.Builder
	var buf [1]byte
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return b.String(), err
			}
		}
		n, err := in.Read(buf[:])
		if n > 0 {
			b.WriteByte(buf[0])
			if buf[0] == '\n' {
				return b.String(), nil
			}
		}
		if err != nil {
			return b.String(), err
		}
	}
}

func parseLangChoice(raw string) (lang i18n.Lang, cancelled, ok bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "":
		return i18n.Current(), false, true
	case "1", "ru", "ru-ru", "ru_ru", "russian", "русский":
		return i18n.LangRU, false, true
	case "2", "en", "en-us", "en-gb", "en_us", "en_gb", "english":
		return i18n.LangEN, false, true
	case "0", "q", "quit", "esc", "cancel":
		return "", true, true
	default:
		return "", false, false
	}
}
