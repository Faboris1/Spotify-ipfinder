package ui

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	spinnerInterval = 80 * time.Millisecond
	defaultBarWidth = 20
)

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// RenderProgressBar formats a fixed-width bar with green filled cells and muted empty cells.
func RenderProgressBar(t Theme, done, total, width int) string {
	if width <= 0 {
		return ""
	}
	filled := 0
	if total > 0 && done > 0 {
		if done >= total {
			filled = width
		} else {
			filled = done * width / total
		}
	}
	return t.Green(strings.Repeat("█", filled)) + t.Muted(strings.Repeat("░", width-filled))
}

// StepReporter receives live progress updates from a RunStep worker.
type StepReporter interface {
	Update(done, total int, detail string)
}

// StepOutcome describes the final summary of a RunStep worker.
type StepOutcome struct {
	Summary string
	Elapsed string
	Failed  bool
}

type noopStepReporter struct{}

func (noopStepReporter) Update(int, int, string) {}

type stepProgressState struct {
	done   atomic.Int64
	total  atomic.Int64
	detail atomic.Value // string
}

func (s *stepProgressState) update(done, total int, detail string) {
	for {
		cur := s.done.Load()
		if int64(done) <= cur || s.done.CompareAndSwap(cur, int64(done)) {
			break
		}
	}
	for {
		cur := s.total.Load()
		if int64(total) <= cur || s.total.CompareAndSwap(cur, int64(total)) {
			break
		}
	}
	if detail != "" {
		s.detail.Store(detail)
	}
}

func (s *stepProgressState) load() (done, total int, detail string) {
	done = int(s.done.Load())
	total = int(s.total.Load())
	if v, ok := s.detail.Load().(string); ok {
		detail = v
	}
	return done, total, detail
}

type teaStepReporter struct {
	stopped *atomic.Bool
	state   *stepProgressState
}

func (r teaStepReporter) Update(done, total int, detail string) {
	if r.stopped.Load() || r.state == nil {
		return
	}
	r.state.update(done, total, detail)
}

type stepTickMsg time.Time

type stepProgressMsg struct {
	done   int
	total  int
	detail string
}

type stepDoneMsg struct {
	outcome StepOutcome
	err     error
}

type stepModel struct {
	theme    Theme
	label    string
	frame    int
	done     int
	total    int
	detail   string
	progress *stepProgressState
	finished bool
	outcome  StepOutcome
	err      error
}

func newStepModel(t Theme, label string) stepModel {
	return stepModel{theme: t, label: label}
}

func stepTickCmd() tea.Cmd {
	return tea.Tick(spinnerInterval, func(ts time.Time) tea.Msg {
		return stepTickMsg(ts)
	})
}

func (m stepModel) Init() tea.Cmd {
	return stepTickCmd()
}

func (m stepModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case stepTickMsg:
		if m.finished {
			return m, nil
		}
		if m.progress != nil {
			d, tot, det := m.progress.load()
			if d > m.done {
				m.done = d
			}
			if tot > m.total {
				m.total = tot
			}
			if det != "" {
				m.detail = det
			}
		}
		m.frame = (m.frame + 1) % len(spinnerFrames)
		return m, stepTickCmd()
	case stepProgressMsg:
		m.done = msg.done
		m.total = msg.total
		m.detail = msg.detail
		return m, nil
	case stepDoneMsg:
		m.finished = true
		m.outcome = msg.outcome
		m.err = msg.err
		return m, tea.Quit
	}
	return m, nil
}

func (m stepModel) View() string {
	if m.finished {
		if m.err != nil || m.outcome.Failed {
			summary := m.outcome.Summary
			if summary == "" && m.err != nil {
				summary = m.err.Error()
			}
			return formatStepFailLine(m.theme, m.label, summary)
		}
		return formatStepOKLine(m.theme, m.label, m.outcome.Summary, m.outcome.Elapsed)
	}
	var b strings.Builder
	b.WriteString(textIndent)
	b.WriteString(m.theme.Green(spinnerFrames[m.frame]))
	b.WriteByte(' ')
	b.WriteString(m.theme.BoldWhite(m.label))
	if m.total > 0 {
		b.WriteString("  ")
		b.WriteString(RenderProgressBar(m.theme, m.done, m.total, defaultBarWidth))
		fmt.Fprintf(&b, " %s", m.theme.Secondary(fmt.Sprintf("%d/%d", m.done, m.total)))
	}
	if m.detail != "" {
		b.WriteString("  ")
		b.WriteString(m.theme.Muted(m.detail))
	}
	b.WriteByte('\n')
	return b.String()
}

// RunStep executes work while rendering an inline animated Bubble Tea spinner when t.Animate is true,
// or a static completion line when t.Animate is false. Never reads stdin or enters alt-screen.
func RunStep(ctx context.Context, out io.Writer, t Theme, label string, work func(ctx context.Context, rep StepReporter) (StepOutcome, error)) error {
	if !t.Animate {
		outcome, err := work(ctx, noopStepReporter{})
		writeStaticStepResult(out, t, label, outcome, err)
		return err
	}
	var stopped atomic.Bool
	var progress stepProgressState
	model := newStepModel(t, label)
	model.progress = &progress
	opts := []tea.ProgramOption{
		tea.WithOutput(out),
		tea.WithInput(nil),
		tea.WithContext(ctx),
	}
	if ctx != nil {
		opts = append(opts, tea.WithoutSignalHandler())
	}
	prog := tea.NewProgram(model, opts...)
	var (
		wg      sync.WaitGroup
		workErr error
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		outcome, err := work(ctx, teaStepReporter{stopped: &stopped, state: &progress})
		workErr = err
		if !stopped.Load() {
			prog.Send(stepDoneMsg{outcome: outcome, err: err})
		}
	}()
	_, runErr := prog.Run()
	stopped.Store(true)
	wg.Wait()
	if workErr != nil {
		return workErr
	}
	return runErr
}

func writeStaticStepResult(out io.Writer, t Theme, label string, outcome StepOutcome, err error) {
	if err != nil || outcome.Failed {
		summary := outcome.Summary
		if summary == "" && err != nil {
			summary = err.Error()
		}
		_, _ = io.WriteString(out, formatStepFailLine(t, label, summary))
		return
	}
	RenderStepOK(out, t, label, outcome.Summary, outcome.Elapsed)
}
