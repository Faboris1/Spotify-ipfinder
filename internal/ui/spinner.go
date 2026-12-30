package ui

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

const (
	spinnerInterval = 80 * time.Millisecond
	defaultBarWidth = 20
	ansiClearLine   = "\r\x1b[2K"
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

// Spinner renders an animated Braille spinner with optional progress bar when Animate is enabled.
type Spinner struct {
	w        io.Writer
	theme    Theme
	label    string
	interval time.Duration

	mu      sync.Mutex
	frame   int
	done    int
	total   int
	detail  string
	started bool
	stopped bool
	stopCh  chan struct{}
	wg      sync.WaitGroup
}

// NewSpinner creates a Spinner writing to w using theme t.
func NewSpinner(w io.Writer, t Theme, label string) *Spinner {
	return &Spinner{
		w:        w,
		theme:    t,
		label:    label,
		interval: spinnerInterval,
		stopCh:   make(chan struct{}),
	}
}

// Start begins animating the spinner when theme.Animate is true.
func (s *Spinner) Start() {
	if !s.theme.Animate {
		return
	}
	s.mu.Lock()
	if s.started || s.stopped {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.renderLocked()
	interval := s.interval
	stopCh := s.stopCh
	s.wg.Add(1)
	s.mu.Unlock()

	go s.run(interval, stopCh)
}

func (s *Spinner) run(interval time.Duration, stopCh <-chan struct{}) {
	defer s.wg.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			s.mu.Lock()
			if s.stopped {
				s.mu.Unlock()
				return
			}
			s.frame = (s.frame + 1) % len(spinnerFrames)
			s.renderLocked()
			s.mu.Unlock()
		}
	}
}

func (s *Spinner) renderLocked() {
	_, _ = io.WriteString(s.w, ansiClearLine+s.formatLineLocked())
}

func (s *Spinner) formatLineLocked() string {
	var b strings.Builder
	b.WriteString(textIndent)
	b.WriteString(s.theme.Green(spinnerFrames[s.frame]))
	b.WriteByte(' ')
	b.WriteString(s.theme.BoldWhite(s.label))
	if s.total > 0 {
		b.WriteString("  ")
		b.WriteString(RenderProgressBar(s.theme, s.done, s.total, defaultBarWidth))
		fmt.Fprintf(&b, " %s", s.theme.Secondary(fmt.Sprintf("%d/%d", s.done, s.total)))
	}
	if s.detail != "" {
		b.WriteString("  ")
		b.WriteString(s.theme.Muted(s.detail))
	}
	return b.String()
}

// Update updates the spinner progress counts and trailing detail text safely.
func (s *Spinner) Update(done, total int, detail string) {
	s.mu.Lock()
	s.done = done
	s.total = total
	s.detail = detail
	s.mu.Unlock()
}

// Success stops the spinner, clears the line if animated, and prints a completion line.
func (s *Spinner) Success(label, summary, elapsed string) {
	s.stopAndClear()
	RenderStepOK(s.w, s.theme, label, summary, elapsed)
}

// Fail stops the spinner, clears the line if animated, and prints a failure line.
func (s *Spinner) Fail(label, summary string) {
	s.stopAndClear()
	var b strings.Builder
	b.WriteString(textIndent)
	b.WriteString(s.theme.Red("✗"))
	b.WriteByte(' ')
	b.WriteString(s.theme.BoldWhite(label))
	if summary != "" {
		b.WriteString("   ")
		b.WriteString(s.theme.Red(summary))
	}
	b.WriteByte('\n')
	_, _ = io.WriteString(s.w, b.String())
}

// Stop stops the spinner goroutine idempotently.
func (s *Spinner) Stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	close(s.stopCh)
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Spinner) stopAndClear() {
	s.Stop()
	if s.theme.Animate {
		_, _ = io.WriteString(s.w, ansiClearLine)
	}
}
