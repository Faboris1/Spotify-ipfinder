package ui

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

const (
	watchTickInterval = time.Second
	watchMaxEvents    = 6
	watchSparkWidth   = 18
	watchCardInner    = tableInnerWidth - 2 // 60 visible columns between "│ " and " │"
)

var sparkBlocks = []rune{'▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}

// RenderSparkline maps positive ping ms samples to Unicode block characters
// styled by latency thresholds (#1ED760 <100ms, #B3B3B3 <=200ms, #F59E0B >200ms).
func RenderSparkline(t Theme, samples []int, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	pos := make([]int, 0, len(samples))
	for _, v := range samples {
		if v > 0 {
			pos = append(pos, v)
		}
	}
	if len(pos) == 0 {
		return t.Muted("—")
	}
	if len(pos) > maxWidth {
		pos = pos[len(pos)-maxWidth:]
	}
	minVal, maxVal := pos[0], pos[0]
	for _, v := range pos[1:] {
		if v < minVal {
			minVal = v
		}
		if v > maxVal {
			maxVal = v
		}
	}
	return buildSparkString(t, pos, minVal, maxVal)
}

func buildSparkString(t Theme, pos []int, minVal, maxVal int) string {
	var out strings.Builder
	var run strings.Builder
	var curColor lipgloss.Color
	hasRun := false

	flush := func() {
		if run.Len() == 0 {
			return
		}
		out.WriteString(t.renderFG(curColor, false, run.String()))
		run.Reset()
	}

	for _, v := range pos {
		r := sparkRune(v, minVal, maxVal)
		fg := pingMsColor(v)
		if !t.Color {
			out.WriteRune(r)
			continue
		}
		if !hasRun || fg != curColor {
			flush()
			curColor = fg
			hasRun = true
		}
		run.WriteRune(r)
	}
	flush()
	return out.String()
}

func sparkRune(val, minVal, maxVal int) rune {
	if maxVal <= minVal {
		return sparkBlocks[3]
	}
	idx := (val - minVal) * (len(sparkBlocks) - 1) / (maxVal - minVal)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sparkBlocks) {
		idx = len(sparkBlocks) - 1
	}
	return sparkBlocks[idx]
}

func pingMsColor(ms int) lipgloss.Color {
	if ms < 100 {
		return colorBrightGreen
	}
	if ms <= 200 {
		return colorSecondary
	}
	return colorAmber
}

type watchTickMsg time.Time

type watchActionDoneMsg struct {
	action string
}

type watchModel struct {
	theme    Theme
	snapFn   func() watchdog.Snapshot
	onAction func(action string)
	snap     watchdog.Snapshot
	now      time.Time
	quitting bool
}

func newWatchModel(t Theme, snapFn func() watchdog.Snapshot, onAction func(action string)) watchModel {
	if snapFn == nil {
		snapFn = func() watchdog.Snapshot { return watchdog.Snapshot{} }
	}
	return watchModel{
		theme:    t,
		snapFn:   snapFn,
		onAction: onAction,
		snap:     snapFn(),
		now:      time.Now(),
	}
}

func watchTickCmd() tea.Cmd {
	return tea.Tick(watchTickInterval, func(ts time.Time) tea.Msg {
		return watchTickMsg(ts)
	})
}

func (m watchModel) Init() tea.Cmd {
	return watchTickCmd()
}

func (m watchModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case watchTickMsg:
		if m.quitting {
			return m, nil
		}
		m.now = time.Time(msg)
		m.snap = m.snapFn()
		return m, watchTickCmd()
	case watchActionDoneMsg:
		m.now = time.Now()
		m.snap = m.snapFn()
		return m, nil
	case tea.KeyMsg:
		return m.handleKey(msg.String())
	}
	return m, nil
}

func (m watchModel) handleKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "q", "Q", "esc", "ctrl+c":
		m.quitting = true
		return m, tea.Quit
	case "r", "R":
		return m, m.dispatchAction("scan")
	case "l", "L":
		return m, m.dispatchAction("light")
	case "p", "P":
		return m, m.dispatchAction("pause")
	case "s", "S":
		return m, m.dispatchAction("spotify")
	}
	return m, nil
}

func (m watchModel) dispatchAction(action string) tea.Cmd {
	if m.onAction == nil {
		return nil
	}
	fn := m.onAction
	return func() tea.Msg {
		fn(action)
		return watchActionDoneMsg{action: action}
	}
}

func (m watchModel) View() string {
	return renderWatchCard(m.theme, m.snap, m.now, !m.quitting)
}

// RunWatchDashboard displays a live inline Bubble Tea watchdog dashboard when t.Animate is true,
// or prints a single clean snapshot (zero ANSI bytes when !t.Color) and returns nil otherwise.
func RunWatchDashboard(
	ctx context.Context,
	in io.Reader,
	out io.Writer,
	t Theme,
	snapFn func() watchdog.Snapshot,
	onAction func(action string),
) error {
	if snapFn == nil {
		snapFn = func() watchdog.Snapshot { return watchdog.Snapshot{} }
	}
	if !t.Animate {
		_, err := io.WriteString(out, renderWatchCard(t, snapFn(), time.Now(), false))
		return err
	}
	opts := []tea.ProgramOption{
		tea.WithInput(in),
		tea.WithOutput(out),
		tea.WithContext(ctx),
	}
	if ctx != nil {
		opts = append(opts, tea.WithoutSignalHandler())
	}
	prog := tea.NewProgram(newWatchModel(t, snapFn, onAction), opts...)
	_, err := prog.Run()
	return err
}

func renderWatchCard(t Theme, s watchdog.Snapshot, now time.Time, showFooter bool) string {
	var b strings.Builder
	writeBoxTop(&b, t, i18n.T("ui.watch.title"), tableInnerWidth)
	writeCardLine(&b, t, formatWatchStatusRow(t, s))
	writeCardLine(&b, t, formatWatchPingRow(t, s))
	writeCardLine(&b, t, formatWatchScheduleRow(t, s, now))

	if s.PendingApply != nil {
		writeBoxSep(&b, t, tableInnerWidth)
		writeCardLine(&b, t, formatWatchPendingRow(t, s.PendingApply))
	}
	if len(s.Events) > 0 {
		writeBoxSep(&b, t, tableInnerWidth)
		start := len(s.Events) - watchMaxEvents
		if start < 0 {
			start = 0
		}
		for _, ev := range s.Events[start:] {
			writeCardLine(&b, t, formatWatchEventRow(t, ev))
		}
	}
	writeBoxBottom(&b, t, tableInnerWidth)
	if showFooter {
		b.WriteString(t.Muted(textIndent + i18n.T("ui.watch.footer")))
		b.WriteByte('\n')
	}
	return b.String()
}

func writeCardLine(b *strings.Builder, t Theme, content string) {
	pad := watchCardInner - VisibleWidth(content)
	if pad < 0 {
		pad = 0
	}
	fmt.Fprintf(b, "%s %s%s %s\n", t.Muted("│"), content, strings.Repeat(" ", pad), t.Muted("│"))
}

func formatWatchStatusRow(t Theme, s watchdog.Snapshot) string {
	badge := formatWatchStateBadge(t, s.State)
	ip := "—"
	if s.ActiveIP != "" {
		ip = s.ActiveIP
	}
	coverLabel := i18n.T("ui.watch.covers")
	cover := t.Muted(coverLabel + " —")
	if s.HasCovers {
		cover = t.Secondary(coverLabel+" ") + "✅"
	}
	left := badge + "  " + t.BoldWhite(fitVisible(ip, 18))
	gap := watchCardInner - VisibleWidth(left) - VisibleWidth(cover)
	if gap < 2 {
		gap = 2
	}
	return left + strings.Repeat(" ", gap) + cover
}

func formatWatchStateBadge(t Theme, st watchdog.State) string {
	switch st {
	case watchdog.StateOK:
		return t.Green("●") + " " + t.Green(i18n.T("ui.watch.state_ok"))
	case watchdog.StateScanning:
		return t.BrightGreen("●") + " " + t.BrightGreen(i18n.T("ui.watch.state_scanning"))
	case watchdog.StateSuspect:
		return t.Amber("▲") + " " + t.Amber(i18n.T("ui.watch.state_suspect"))
	case watchdog.StateNeedsApply:
		return t.Amber("▲") + " " + t.Amber(i18n.T("ui.watch.state_pending"))
	case watchdog.StateOffline:
		return t.Muted("○ " + i18n.T("ui.watch.state_offline"))
	case watchdog.StatePaused:
		return t.Muted("— " + i18n.T("ui.watch.state_paused"))
	case watchdog.StateCooldown:
		return t.Secondary("○ " + i18n.T("ui.watch.state_cooldown"))
	case watchdog.StateError:
		return "❌ " + t.Red(i18n.T("ui.watch.state_error"))
	default:
		return t.Secondary("○ " + i18n.T("ui.watch.state_starting"))
	}
}

func formatWatchPingRow(t Theme, s watchdog.Snapshot) string {
	pingStr := t.Muted("—")
	if s.LastPingMs > 0 {
		pingStr = t.renderFG(pingMsColor(s.LastPingMs), false, i18n.Tf("ui.latency.ms", s.LastPingMs))
	}
	spark := RenderSparkline(t, s.PingHistory, watchSparkWidth)
	return t.Muted(i18n.T("ui.watch.label_ping")) + pingStr + "  " + spark
}

func formatWatchScheduleRow(t Theme, s watchdog.Snapshot, now time.Time) string {
	nextText := formatWatchCountdown(s, now)
	line := t.Muted(i18n.T("ui.watch.label_check")) + t.Secondary(nextText)
	if s.Failures > 0 {
		failLabel := i18n.Tf("ui.watch.failures", s.Failures)
		if s.FailThreshold > 0 {
			failLabel = i18n.Tf("ui.watch.failures_of", s.Failures, s.FailThreshold)
		}
		failStyled := t.Amber(failLabel)
		gap := watchCardInner - VisibleWidth(line) - VisibleWidth(failStyled)
		if gap < 2 {
			gap = 2
		}
		line += strings.Repeat(" ", gap) + failStyled
	}
	return line
}

func formatWatchCountdown(s watchdog.Snapshot, now time.Time) string {
	if !s.WatchdogEnabled || s.ManualPaused || s.State == watchdog.StatePaused {
		return i18n.T("ui.watch.paused")
	}
	if s.NextCheckAt.IsZero() {
		return "—"
	}
	diff := s.NextCheckAt.Sub(now)
	if diff <= 0 {
		return i18n.T("ui.watch.now")
	}
	sec := int(diff.Round(time.Second).Seconds())
	if sec <= 0 {
		return i18n.T("ui.watch.now")
	}
	if sec < 60 {
		return i18n.Tf("ui.watch.in_sec", sec)
	}
	min := sec / 60
	rem := sec % 60
	if rem == 0 {
		return i18n.Tf("ui.watch.in_min", min)
	}
	return i18n.Tf("ui.watch.in_min_sec", min, rem)
}

func formatWatchPendingRow(t Theme, p *watchdog.PendingApply) string {
	ip := SanitizeText(p.IP)
	txt := i18n.Tf("ui.watch.pending_apply", ip, p.PassedCount, p.TotalDomains)
	return t.Amber("▲ " + fitVisible(txt, watchCardInner-2))
}

func formatWatchEventRow(t Theme, ev watchdog.Event) string {
	ts := ev.At.Format("15:04:05")
	icon, msgColor := watchEventStyle(t, ev.Level)
	prefixWidth := VisibleWidth(ts) + 1 + VisibleWidth(icon) + 1
	clean := normalizeSingleLine(ev.Message)
	msg := fitVisible(clean, watchCardInner-prefixWidth)
	return t.Muted(ts) + " " + icon + " " + msgColor(msg)
}

func normalizeSingleLine(s string) string {
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(s)
	return strings.Join(strings.Fields(SanitizeText(s)), " ")
}

func watchEventStyle(t Theme, level string) (string, func(string) string) {
	switch strings.ToLower(level) {
	case "ok", "success":
		return "✅", t.Secondary
	case "warn", "warning":
		return t.Amber("▲"), t.Amber
	case "error", "err":
		return "❌", t.Red
	default:
		return t.Muted("•"), t.Secondary
	}
}
