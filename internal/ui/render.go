package ui

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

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

// Column widths sum to 50; plus 5 separators (10) + 2 border spaces = 62 inner width.
var tableColWidths = [6]int{2, 15, 7, 7, 7, 12}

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

// TableRow represents a single row in FormatWorkingTable / RenderWorkingTable.
type TableRow struct {
	Index         int
	IP            string
	Passed        int
	Total         int
	Latency       time.Duration
	LatencyFailed bool
	Working       bool
	MiscOK        bool
}

// RenderHeader prints the minimalist Spotify Dark banner aligned to the 64-column grid.
func RenderHeader(w io.Writer, t Theme, appName, version, statusLine string) {
	_, _ = io.WriteString(w, formatHeader(t, appName, version, statusLine))
}

func formatHeader(t Theme, appName, version, statusLine string) string {
	title := t.BoldWhite(appName)
	if version != "" {
		title += "  " + t.Muted(version)
	}
	sub := statusLine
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
		if kw := VisibleWidth(it.Key); kw > keyWidth {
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
	keyLabel := "[" + padRight(it.Key, keyWidth) + "]"
	styledKey := t.Muted(keyLabel)
	styledTitle := t.Secondary(it.Title)
	if it.Primary || focused {
		styledKey = t.boldGreen(keyLabel)
		styledTitle = t.BoldWhite(it.Title)
	}
	line := lead + styledKey + "  " + styledTitle
	if it.Hint != "" {
		line = formatMenuWithHint(t, line, it.Hint)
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
	return t.BoldWhite(i18n.Tf("ui.status.hosts_active", info.IP)) + t.Secondary(i18n.Tf("ui.status.hosts_domains", info.DomainCount))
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
	b.WriteString(t.BoldWhite(label))
	if detail != "" {
		b.WriteString("   ")
		b.WriteString(t.Secondary(detail))
	}
	if elapsed != "" {
		b.WriteString("  ")
		b.WriteString(t.Muted(elapsed))
	}
	b.WriteByte('\n')
	return b.String()
}

// RenderStepWarn prints an amber warning line.
func RenderStepWarn(w io.Writer, t Theme, msg string) {
	_, _ = fmt.Fprintf(w, "%s%s %s\n", textIndent, t.Amber("▲"), t.Amber(msg))
}

// RenderStepErr prints a coral-red error line.
func RenderStepErr(w io.Writer, t Theme, msg string) {
	_, _ = fmt.Fprintf(w, "%s%s %s\n", textIndent, t.Red("✖"), t.Red(msg))
}

func formatStepFailLine(t Theme, label, summary string) string {
	var b strings.Builder
	b.WriteString(textIndent)
	b.WriteString(t.Red("✖"))
	b.WriteByte(' ')
	b.WriteString(t.BoldWhite(label))
	if summary != "" {
		b.WriteString("   ")
		b.WriteString(t.Red(summary))
	}
	b.WriteByte('\n')
	return b.String()
}

// RenderStepInfo prints an info step line with green chevron.
func RenderStepInfo(w io.Writer, t Theme, label, detail string) {
	line := textIndent + t.Green("›") + " " + t.Secondary(label)
	if detail != "" {
		line += "  " + t.Muted(detail)
	}
	_, _ = io.WriteString(w, line+"\n")
}

// FormatWorkingTable returns a rounded 64-column Unicode table.
// When selectedIdx matches a 0-based row index, that row is highlighted while
// preserving the exact 64-column visual width on every line.
func FormatWorkingTable(t Theme, rows []TableRow, totalDomains, selectedIdx int) string {
	headers := [6]string{
		i18n.T("ui.table.col_index"),
		i18n.T("ui.table.col_ip"),
		i18n.T("ui.table.col_domains"),
		i18n.T("ui.table.col_ping"),
		i18n.T("ui.table.col_covers"),
		i18n.T("ui.table.col_status"),
	}
	titleText := i18n.Tf("ui.table.title", len(rows))

	var b strings.Builder
	writeBoxTop(&b, t, titleText, tableInnerWidth)
	headerCells := [6]string{
		padLeft(t.Muted(headers[0]), tableColWidths[0]),
		padRight(t.Muted(headers[1]), tableColWidths[1]),
		padLeft(t.Muted(headers[2]), tableColWidths[2]),
		padLeft(t.Muted(headers[3]), tableColWidths[3]),
		padCenter(t.Muted(headers[4]), tableColWidths[4]),
		padRight(t.Muted(headers[5]), tableColWidths[5]),
	}
	writeTableRow(&b, t, headerCells)
	writeBoxSep(&b, t, tableInnerWidth)

	if len(rows) == 0 {
		msg := padRight(t.Muted(i18n.T("ui.table.empty")), tableInnerWidth-2)
		fmt.Fprintf(&b, "%s %s %s\n", t.Muted("│"), msg, t.Muted("│"))
	} else {
		for i, r := range rows {
			if i == selectedIdx {
				writeSelectedTableRow(&b, t, i, r, totalDomains)
			} else {
				writeTableRow(&b, t, formatDataRow(t, i, r, totalDomains))
			}
		}
	}
	writeBoxBottom(&b, t, tableInnerWidth)
	if len(rows) > 0 {
		fmt.Fprintf(&b, "%s\n", t.Muted("  "+i18n.T("ui.tcp_caption")))
	}
	return b.String()
}

// RenderWorkingTable writes FormatWorkingTable with no highlighted row.
func RenderWorkingTable(w io.Writer, t Theme, rows []TableRow, totalDomains int) {
	_, _ = io.WriteString(w, FormatWorkingTable(t, rows, totalDomains, -1))
}

type rowCellData struct {
	text  string
	fg    lipgloss.Color
	bold  bool
	align int // -1 left, 0 center, 1 right
}

func buildRowCellData(rowPos int, r TableRow, totalDomains int) [6]rowCellData {
	tot := r.Total
	if tot == 0 {
		tot = totalDomains
	}
	domFG, domBold := colorSecondary, false
	if r.Passed == tot && tot > 0 {
		domFG, domBold = colorWhite, true
	}
	latText := fitVisible(formatLatencyPlain(r.Latency, r.LatencyFailed), tableColWidths[3])
	latFG := latencyColor(r.Latency, r.LatencyFailed)
	miscText, miscFG := "—", colorMuted
	if r.MiscOK {
		miscText, miscFG = "✅", colorGreen
	}
	statText := fitVisible(formatStatusPlain(rowPos, r.Working), tableColWidths[5])
	statFG := statusColor(rowPos, r.Working)
	return [6]rowCellData{
		{text: fitVisible(strconv.Itoa(r.Index), tableColWidths[0]), fg: colorMuted, align: 1},
		{text: fitVisible(r.IP, tableColWidths[1]), fg: colorWhite, bold: true, align: -1},
		{text: fitVisible(fmt.Sprintf("%d/%d", r.Passed, tot), tableColWidths[2]), fg: domFG, bold: domBold, align: 1},
		{text: latText, fg: latFG, align: 1},
		{text: miscText, fg: miscFG, align: 0},
		{text: statText, fg: statFG, align: -1},
	}
}

func alignPlain(s string, width, align int) string {
	switch align {
	case 1:
		return padLeft(s, width)
	case 0:
		return padCenter(s, width)
	default:
		return padRight(s, width)
	}
}

func formatDataRow(t Theme, rowPos int, r TableRow, totalDomains int) [6]string {
	data := buildRowCellData(rowPos, r, totalDomains)
	var cells [6]string
	for i, c := range data {
		cells[i] = alignPlain(t.renderFG(c.fg, c.bold, c.text), tableColWidths[i], c.align)
	}
	return cells
}

func writeSelectedTableRow(w io.Writer, t Theme, rowPos int, r TableRow, totalDomains int) {
	data := buildRowCellData(rowPos, r, totalDomains)
	var inner strings.Builder
	inner.WriteString(t.renderRowCell(colorBrightGreen, true, "❯"))
	sep := t.renderRowCell(colorMuted, false, tableColSpacing)
	for i, c := range data {
		if i > 0 {
			inner.WriteString(sep)
		}
		padded := alignPlain(c.text, tableColWidths[i], c.align)
		fg := c.fg
		bold := c.bold
		if i == 0 {
			fg = colorBrightGreen
			bold = true
		}
		inner.WriteString(t.renderRowCell(fg, bold, padded))
	}
	inner.WriteString(t.renderRowCell(colorMuted, false, " "))
	fmt.Fprintf(w, "%s%s%s\n", t.Muted("│"), inner.String(), t.Muted("│"))
}

func formatLatencyPlain(d time.Duration, failed bool) string {
	if failed {
		return i18n.T("ui.latency.error")
	}
	if d <= 0 {
		return "—"
	}
	if d < time.Millisecond {
		return i18n.T("ui.latency.subms")
	}
	return i18n.Tf("ui.latency.ms", d.Milliseconds())
}

func latencyColor(d time.Duration, failed bool) lipgloss.Color {
	if failed {
		return colorRed
	}
	if d <= 0 {
		return colorMuted
	}
	if d < 100*time.Millisecond {
		return colorBrightGreen
	}
	if d <= 200*time.Millisecond {
		return colorSecondary
	}
	return colorAmber
}

func formatLatency(t Theme, d time.Duration, failed bool) string {
	s := fitVisible(formatLatencyPlain(d, failed), tableColWidths[3])
	return t.renderFG(latencyColor(d, failed), false, s)
}

func formatMisc(t Theme, ok bool) string {
	if ok {
		return "✅"
	}
	return t.Muted("—")
}

func formatStatusPlain(rowPos int, working bool) string {
	if working && rowPos == 0 {
		return i18n.T("ui.table.status_best")
	}
	if working {
		return i18n.T("ui.table.status_working")
	}
	return i18n.T("ui.table.status_partial")
}

func statusColor(rowPos int, working bool) lipgloss.Color {
	if working && rowPos == 0 {
		return colorBrightGreen
	}
	if working {
		return colorSecondary
	}
	return colorMuted
}

func formatStatus(t Theme, rowPos int, working bool) string {
	s := fitVisible(formatStatusPlain(rowPos, working), tableColWidths[5])
	return t.renderFG(statusColor(rowPos, working), false, s)
}

func writeTableRow(w io.Writer, t Theme, cells [6]string) {
	line := strings.Join(cells[:], tableColSpacing)
	fmt.Fprintf(w, "%s %s %s\n", t.Muted("│"), line, t.Muted("│"))
}

func writeBoxTop(w io.Writer, t Theme, title string, innerWidth int) {
	title = fitVisible(title, innerWidth-4)
	dashes := innerWidth - VisibleWidth(title) - 3
	if dashes < 1 {
		dashes = 1
	}
	fmt.Fprintf(w, "%s %s %s\n",
		t.Muted("╭─"),
		t.BoldWhite(title),
		t.Muted(strings.Repeat("─", dashes)+"╮"),
	)
}

func writeBoxSep(w io.Writer, t Theme, innerWidth int) {
	fmt.Fprintf(w, "%s\n", t.Muted("├"+strings.Repeat("─", innerWidth)+"┤"))
}

func writeBoxBottom(w io.Writer, t Theme, innerWidth int) {
	fmt.Fprintf(w, "%s\n", t.Muted("╰"+strings.Repeat("─", innerWidth)+"╯"))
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
		rw := lipgloss.Width(string(r))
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

// RenderPrompt prints a generic interactive prompt without a trailing newline.
func RenderPrompt(w io.Writer, t Theme, prompt string) {
	_, _ = fmt.Fprintf(w, "%s%s %s ", textIndent, t.Green("›"), prompt)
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
		icon = t.Red("✖")
	}
	header := icon + " " + t.BoldWhite(title)
	if elapsed != "" {
		header += "  " + t.Muted(elapsed)
	}
	writeAccentBlock(w, t, barColor, header, lines)
}

// RenderFooter delegates to RenderSummary for success summaries.
func RenderFooter(w io.Writer, t Theme, title, elapsed string, details []string) {
	RenderSummary(w, t, title, elapsed, details, false)
}

// RenderEmptyState prints an amber-accent empty state with actionable recovery hints.
func RenderEmptyState(w io.Writer, t Theme, title string, hints []string) {
	header := t.Amber("▲") + " " + t.BoldWhite(title)
	formatted := make([]string, len(hints))
	for i, h := range hints {
		formatted[i] = fmt.Sprintf("%d. %s", i+1, h)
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
		i18n.Tf("ui.permission.body", action),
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
	blockStyle := t.renderer().NewStyle().
		Border(lipgloss.ThickBorder(), false, false, false, true).
		BorderForeground(barColor).
		PaddingLeft(2)
	_, _ = io.WriteString(w, blockStyle.Render(strings.Join(lines, "\n"))+"\n")
}
