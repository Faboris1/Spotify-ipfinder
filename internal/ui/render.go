package ui

import (
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

const (
	layoutWidth      = 64
	tableInnerWidth  = layoutWidth - 2 // │ + 62 + │ = 64 visible chars
	textIndent       = "  "
	tableColSpacing  = "  "
	statusLabelWidth = 21
)

// MenuItem represents a single entry in the interactive home menu.
type MenuItem struct {
	Key     string
	Title   string
	Hint    string
	Primary bool
}

// StatusInfo holds system diagnostics displayed by RenderStatus.
type StatusInfo struct {
	Active         bool
	IP             string
	DomainCount    int
	HasLikedCover  bool
	HasOrigBackup  bool
	SpotifyRunning bool
	SavedIPCount   int
}

// RenderHeader prints the minimalist Spotify Dark banner aligned to the 64-column grid.
func RenderHeader(w io.Writer, t Theme, appName, version, statusLine string) {
	_, _ = io.WriteString(w, formatHeader(t, appName, version, statusLine))
}

func formatHeader(t Theme, appName, version, statusLine string) string {
	title := t.BoldWhite(SanitizeText(appName))
	if version != "" {
		title += "  " + t.Muted(SanitizeText(version))
	}
	sub := SanitizeText(statusLine)
	if sub == "" {
		sub = i18n.T("ui.subtitle.default")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n%s%s %s\n", textIndent, t.AccentDot(), title)
	fmt.Fprintf(&b, "%s%s\n", textIndent, t.Secondary(sub))
	fmt.Fprintf(&b, "%s\n", t.Muted(strings.Repeat("─", layoutWidth)))
	return b.String()
}

// RenderMenu prints a calm, scannable home menu aligned to the 64-column grid.
func RenderMenu(w io.Writer, t Theme, items []MenuItem) {
	_, _ = io.WriteString(w, formatMenuLines(t, items, -1))
}

func formatMenuLines(t Theme, items []MenuItem, focused int) string {
	keyWidth := 0
	for _, it := range items {
		if kw := VisibleWidth(SanitizeText(it.Key)); kw > keyWidth {
			keyWidth = kw
		}
	}
	var b strings.Builder
	for i, it := range items {
		if it.Key == "0" && len(items) > 1 {
			b.WriteByte('\n')
		}
		b.WriteString(formatMenuItem(t, it, keyWidth, i == focused))
		b.WriteByte('\n')
	}
	return b.String()
}

func formatMenuItem(t Theme, it MenuItem, keyWidth int, focused bool) string {
	lead := textIndent
	if focused {
		lead = t.BrightGreen("❯") + " "
	}
	key := SanitizeText(it.Key)
	title := SanitizeText(it.Title)
	hint := SanitizeText(it.Hint)
	keyLabel := "[" + padRight(key, keyWidth) + "]"
	styledKey := t.Muted(keyLabel)
	styledTitle := t.Secondary(title)
	if it.Primary || focused {
		styledKey = t.boldGreen(keyLabel)
		styledTitle = t.BoldWhite(title)
	}
	line := lead + styledKey + "  " + styledTitle
	if hint != "" {
		line = formatMenuWithHint(t, line, hint)
	}
	return line
}

func formatMenuWithHint(t Theme, left, hint string) string {
	styledHint := t.Muted(hint)
	gap := layoutWidth - VisibleWidth(left) - VisibleWidth(hint) - len(textIndent)
	if gap < 2 {
		return left + "  " + styledHint
	}
	return left + strings.Repeat(" ", gap) + styledHint
}

// RenderStatus prints aligned key/value diagnostics with a Lip Gloss left-accent border.
func RenderStatus(w io.Writer, t Theme, info StatusInfo) {
	barColor := colorMuted
	if info.Active {
		barColor = colorGreen
	}
	rows := [][2]string{
		{i18n.T("ui.status.label_hosts"), formatHostsStatus(t, info)},
		{i18n.T("ui.status.label_covers"), formatCoverStatus(t, info.HasLikedCover)},
		{i18n.T("ui.status.label_backup"), formatBackupStatus(t, info.HasOrigBackup)},
		{i18n.T("ui.status.label_local"), t.Secondary(i18n.Tf("ui.status.local_count", info.SavedIPCount))},
		{i18n.T("ui.status.label_spotify"), formatSpotifyStatus(t, info.SpotifyRunning)},
	}
	lines := make([]string, len(rows))
	for i, r := range rows {
		lines[i] = t.Muted(padRight(r[0], statusLabelWidth)) + "  " + r[1]
	}
	writeBorderBlock(w, t, barColor, lines)
}

func formatHostsStatus(t Theme, info StatusInfo) string {
	if !info.Active {
		return t.Secondary(i18n.T("ui.status.hosts_default"))
	}
	return t.BoldWhite(i18n.Tf("ui.status.hosts_active", SanitizeText(info.IP))) + t.Secondary(i18n.Tf("ui.status.hosts_domains", info.DomainCount))
}

func formatCoverStatus(t Theme, ok bool) string {
	if ok {
		return "✅ " + t.Green(i18n.T("ui.status.covers_on"))
	}
	return t.Muted(i18n.T("ui.status.covers_off"))
}

func formatBackupStatus(t Theme, ok bool) string {
	if ok {
		return "✅ " + t.Secondary(i18n.T("ui.status.backup_exists"))
	}
	return t.Muted(i18n.T("ui.status.backup_missing"))
}

func formatSpotifyStatus(t Theme, running bool) string {
	if running {
		return t.AccentDot() + " " + t.Secondary(i18n.T("ui.status.spotify_running"))
	}
	return t.Muted(i18n.T("ui.status.spotify_stopped"))
}

// RenderStepOK prints a completed step line with a crisp green checkmark emoji.
func RenderStepOK(w io.Writer, t Theme, label, detail, elapsed string) {
	_, _ = io.WriteString(w, formatStepOKLine(t, label, detail, elapsed))
}

func formatStepOKLine(t Theme, label, detail, elapsed string) string {
	var b strings.Builder
	b.WriteString(textIndent)
	b.WriteString("✅ ")
	b.WriteString(t.BoldWhite(SanitizeText(label)))
	if detail != "" {
		b.WriteString("   ")
		b.WriteString(t.Secondary(SanitizeText(detail)))
	}
	if elapsed != "" {
		b.WriteString("  ")
		b.WriteString(t.Muted(SanitizeText(elapsed)))
	}
	b.WriteByte('\n')
	return b.String()
}

// RenderStepWarn prints an amber warning line.
func RenderStepWarn(w io.Writer, t Theme, msg string) {
	_, _ = fmt.Fprintf(w, "%s%s %s\n", textIndent, t.Amber("▲"), t.Amber(SanitizeText(msg)))
}

// RenderStepErr prints a coral-red error line.
func RenderStepErr(w io.Writer, t Theme, msg string) {
	_, _ = fmt.Fprintf(w, "%s❌ %s\n", textIndent, t.Red(SanitizeText(msg)))
}

func formatStepFailLine(t Theme, label, summary string) string {
	var b strings.Builder
	b.WriteString(textIndent)
	b.WriteString("❌ ")
	b.WriteString(t.BoldWhite(SanitizeText(label)))
	if summary != "" {
		b.WriteString("   ")
		b.WriteString(t.Red(SanitizeText(summary)))
	}
	b.WriteByte('\n')
	return b.String()
}

// RenderStepInfo prints an info step line with green chevron.
func RenderStepInfo(w io.Writer, t Theme, label, detail string) {
	line := textIndent + t.Green("›") + " " + t.Secondary(SanitizeText(label))
	if detail != "" {
		line += "  " + t.Muted(SanitizeText(detail))
	}
	_, _ = io.WriteString(w, line+"\n")
}

// RenderPrompt prints a generic interactive prompt without a trailing newline.
func RenderPrompt(w io.Writer, t Theme, prompt string) {
	_, _ = fmt.Fprintf(w, "%s%s %s ", textIndent, t.Green("›"), SanitizeText(prompt))
}

// RenderSelectPrompt prints the interactive numbered selection prompt without a trailing newline.
func RenderSelectPrompt(w io.Writer, t Theme, count int) {
	RenderPrompt(w, t, i18n.Tf("ui.select.prompt", count))
}

// RenderSummary prints a left-accent summary block (#1DB954 for success, #F15E6C for error).
func RenderSummary(w io.Writer, t Theme, title, elapsed string, lines []string, isError bool) {
	barColor := colorGreen
	icon := "✅"
	if isError {
		barColor = colorRed
		icon = "❌"
	}
	header := icon + " " + t.BoldWhite(SanitizeText(title))
	if elapsed != "" {
		header += "  " + t.Muted(SanitizeText(elapsed))
	}
	cleanLines := make([]string, len(lines))
	for i, line := range lines {
		cleanLines[i] = SanitizeText(line)
	}
	writeAccentBlock(w, t, barColor, header, cleanLines)
}

// RenderEmptyState prints an amber-accent empty state with actionable recovery hints.
func RenderEmptyState(w io.Writer, t Theme, title string, hints []string) {
	header := t.Amber("▲") + " " + t.BoldWhite(SanitizeText(title))
	formatted := make([]string, len(hints))
	for i, h := range hints {
		formatted[i] = fmt.Sprintf("%d. %s", i+1, SanitizeText(h))
	}
	writeAccentBlock(w, t, colorAmber, header, formatted)
}

// RenderPermissionNotice explains why Windows UAC elevation is needed for action.
func RenderPermissionNotice(w io.Writer, t Theme, action string) {
	if action == "" {
		action = i18n.T("ui.permission.default")
	}
	header := t.Amber("▲") + " " + t.BoldWhite(i18n.T("ui.permission.title"))
	lines := []string{
		i18n.Tf("ui.permission.body", SanitizeText(action)),
		i18n.T("ui.permission.note"),
	}
	writeAccentBlock(w, t, colorAmber, header, lines)
}

func writeAccentBlock(w io.Writer, t Theme, barColor lipgloss.Color, header string, lines []string) {
	all := make([]string, 0, len(lines)+1)
	all = append(all, header)
	for _, line := range lines {
		all = append(all, t.Secondary(line))
	}
	writeBorderBlock(w, t, barColor, all)
}

func writeBorderBlock(w io.Writer, t Theme, barColor lipgloss.Color, lines []string) {
	_, _ = io.WriteString(w, t.borderStyle(barColor).Render(strings.Join(lines, "\n"))+"\n")
}
