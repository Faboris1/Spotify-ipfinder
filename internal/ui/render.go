package ui

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

const (
	layoutWidth      = 64
	tableInnerWidth  = layoutWidth - 2 // │ + 62 + │ = 64 visible chars
	textIndent       = "  "
	tableColSpacing  = "  "
	statusLabelWidth = 21
	defaultSubtitle  = "Быстрый поиск рабочих IP и обложек для Spotify"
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

// TableRow represents a single row in RenderWorkingTable.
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
	title := t.BoldWhite(appName)
	if version != "" {
		title += "  " + t.Muted(version)
	}
	sub := statusLine
	if sub == "" {
		sub = defaultSubtitle
	}
	_, _ = fmt.Fprintf(w, "\n%s%s %s\n", textIndent, t.AccentDot(), title)
	_, _ = fmt.Fprintf(w, "%s%s\n", textIndent, t.Secondary(sub))
	_, _ = fmt.Fprintf(w, "%s\n", t.Muted(strings.Repeat("─", layoutWidth)))
}

// RenderMenu prints a calm, scannable home menu aligned to the 64-column grid.
func RenderMenu(w io.Writer, t Theme, items []MenuItem) {
	keyWidth := 0
	for _, it := range items {
		if kw := VisibleWidth(it.Key); kw > keyWidth {
			keyWidth = kw
		}
	}
	for _, it := range items {
		if it.Key == "0" && len(items) > 1 {
			_, _ = io.WriteString(w, "\n")
		}
		keyLabel := "[" + padRight(it.Key, keyWidth) + "]"
		styledKey := t.Muted(keyLabel)
		styledTitle := t.Secondary(it.Title)
		if it.Primary {
			styledKey = t.boldGreen(keyLabel)
			styledTitle = t.BoldWhite(it.Title)
		}
		line := textIndent + styledKey + "  " + styledTitle
		if it.Hint != "" {
			line = formatMenuWithHint(t, line, it.Hint)
		}
		_, _ = io.WriteString(w, line+"\n")
	}
}

func formatMenuWithHint(t Theme, left, hint string) string {
	styledHint := t.Muted(hint)
	gap := layoutWidth - VisibleWidth(left) - VisibleWidth(hint) - len(textIndent)
	if gap < 2 {
		return left + "  " + styledHint
	}
	return left + strings.Repeat(" ", gap) + styledHint
}

// RenderStatus prints aligned key/value diagnostics with a left-accent bar.
func RenderStatus(w io.Writer, t Theme, info StatusInfo) {
	bar := t.Muted("┃")
	if info.Active {
		bar = t.Green("┃")
	}
	rows := [][2]string{
		{"hosts", formatHostsStatus(t, info)},
		{"Обложки Liked Songs", formatCoverStatus(t, info.HasLikedCover)},
		{"Резервная копия", formatBackupStatus(t, info.HasOrigBackup)},
		{"Локальный список", t.Secondary(fmt.Sprintf("%d IP в ips.txt", info.SavedIPCount))},
		{"Spotify Desktop", formatSpotifyStatus(t, info.SpotifyRunning)},
	}
	for _, r := range rows {
		label := t.Muted(padRight(r[0], statusLabelWidth))
		_, _ = fmt.Fprintf(w, "%s  %s  %s\n", bar, label, r[1])
	}
}

func formatHostsStatus(t Theme, info StatusInfo) string {
	if !info.Active {
		return t.Secondary("Стандартный (не изменён)")
	}
	return t.BoldWhite("Активен · "+info.IP) + t.Secondary(fmt.Sprintf(" (%d доменов)", info.DomainCount))
}

func formatCoverStatus(t Theme, ok bool) string {
	if ok {
		return t.Green("✓ Включены (misc.scdn.co)")
	}
	return t.Muted("— Не настроены")
}

func formatBackupStatus(t Theme, ok bool) string {
	if ok {
		return t.Green("✓") + " " + t.Secondary("hosts.orig.backup")
	}
	return t.Muted("— Будет создана при применении")
}

func formatSpotifyStatus(t Theme, running bool) string {
	if running {
		return t.AccentDot() + " " + t.Secondary("Запущен")
	}
	return t.Muted("○ Не запущен")
}

// RenderStepOK prints a completed step line with green checkmark.
func RenderStepOK(w io.Writer, t Theme, label, detail, elapsed string) {
	var b strings.Builder
	b.WriteString(textIndent)
	b.WriteString(t.Green("✓"))
	b.WriteByte(' ')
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
	_, _ = io.WriteString(w, b.String())
}

// RenderStepWarn prints an amber warning line.
func RenderStepWarn(w io.Writer, t Theme, msg string) {
	_, _ = fmt.Fprintf(w, "%s%s %s\n", textIndent, t.Amber("▲"), t.Amber(msg))
}

// RenderStepErr prints a coral-red error line.
func RenderStepErr(w io.Writer, t Theme, msg string) {
	_, _ = fmt.Fprintf(w, "%s%s %s\n", textIndent, t.Red("✗"), t.Red(msg))
}

// RenderStepInfo prints an info step line with green chevron.
func RenderStepInfo(w io.Writer, t Theme, label, detail string) {
	line := textIndent + t.Green("›") + " " + t.Secondary(label)
	if detail != "" {
		line += "  " + t.Muted(detail)
	}
	_, _ = io.WriteString(w, line+"\n")
}

// RenderWorkingTable renders a rounded 64-column Unicode table with aligned columns.
func RenderWorkingTable(w io.Writer, t Theme, rows []TableRow, totalDomains int) {
	headers := [6]string{"#", "IP-адрес", "Домены", "Пинг", "Обложки", "Статус"}
	titleText := fmt.Sprintf("Рабочие IP (%d)", len(rows))

	writeBoxTop(w, t, titleText, tableInnerWidth)
	headerCells := [6]string{
		padLeft(t.Muted(headers[0]), tableColWidths[0]),
		padRight(t.Muted(headers[1]), tableColWidths[1]),
		padLeft(t.Muted(headers[2]), tableColWidths[2]),
		padLeft(t.Muted(headers[3]), tableColWidths[3]),
		padCenter(t.Muted(headers[4]), tableColWidths[4]),
		padRight(t.Muted(headers[5]), tableColWidths[5]),
	}
	writeTableRow(w, t, headerCells)
	writeBoxSep(w, t, tableInnerWidth)

	if len(rows) == 0 {
		msg := padRight(t.Muted("Рабочие IP не найдены"), tableInnerWidth-2)
		_, _ = fmt.Fprintf(w, "%s %s %s\n", t.Muted("│"), msg, t.Muted("│"))
	} else {
		for i, r := range rows {
			writeTableRow(w, t, formatDataRow(t, i, r, totalDomains))
		}
	}
	writeBoxBottom(w, t, tableInnerWidth)
	if len(rows) > 0 {
		_, _ = fmt.Fprintf(w, "%s\n", t.Muted("  Пинг — медиана TCP-подключения (3 замера) поверх HTTPS"))
	}
}

func formatDataRow(t Theme, rowPos int, r TableRow, totalDomains int) [6]string {
	tot := r.Total
	if tot == 0 {
		tot = totalDomains
	}
	idx := fitPlain(strconv.Itoa(r.Index), tableColWidths[0])
	ip := fitPlain(r.IP, tableColWidths[1])
	domainsPlain := fitPlain(fmt.Sprintf("%d/%d", r.Passed, tot), tableColWidths[2])
	domainsStr := t.Secondary(domainsPlain)
	if r.Passed == tot && tot > 0 {
		domainsStr = t.BoldWhite(domainsPlain)
	}
	return [6]string{
		padLeft(t.Muted(idx), tableColWidths[0]),
		padRight(t.BoldWhite(ip), tableColWidths[1]),
		padLeft(domainsStr, tableColWidths[2]),
		padLeft(formatLatency(t, r.Latency, r.LatencyFailed), tableColWidths[3]),
		padCenter(formatMisc(t, r.MiscOK), tableColWidths[4]),
		padRight(formatStatus(t, rowPos, r.Working), tableColWidths[5]),
	}
}

func formatLatencyPlain(d time.Duration, failed bool) string {
	if failed {
		return "ошибка"
	}
	if d <= 0 {
		return "—"
	}
	if d < time.Millisecond {
		return "<1 мс"
	}
	return fmt.Sprintf("%d мс", d.Milliseconds())
}

func formatLatency(t Theme, d time.Duration, failed bool) string {
	s := fitPlain(formatLatencyPlain(d, failed), tableColWidths[3])
	if failed {
		return t.Red(s)
	}
	if d <= 0 {
		return t.Muted(s)
	}
	if d < 100*time.Millisecond {
		return t.BrightGreen(s)
	}
	if d <= 200*time.Millisecond {
		return t.Secondary(s)
	}
	return t.Amber(s)
}

func formatMisc(t Theme, ok bool) string {
	if ok {
		return t.Green("✓")
	}
	return t.Muted("—")
}

func formatStatusPlain(rowPos int, working bool) string {
	if working && rowPos == 0 {
		return "★ Лучший"
	}
	if working {
		return "● Работает"
	}
	return "— Частичный"
}

func formatStatus(t Theme, rowPos int, working bool) string {
	s := fitPlain(formatStatusPlain(rowPos, working), tableColWidths[5])
	if working && rowPos == 0 {
		return t.BrightGreen(s)
	}
	if working {
		return t.Secondary(s)
	}
	return t.Muted(s)
}

func writeTableRow(w io.Writer, t Theme, cells [6]string) {
	line := strings.Join(cells[:], tableColSpacing)
	_, _ = fmt.Fprintf(w, "%s %s %s\n", t.Muted("│"), line, t.Muted("│"))
}

func writeBoxTop(w io.Writer, t Theme, title string, innerWidth int) {
	title = fitPlain(title, innerWidth-4)
	dashes := innerWidth - VisibleWidth(title) - 3
	if dashes < 1 {
		dashes = 1
	}
	_, _ = fmt.Fprintf(w, "%s %s %s\n",
		t.Muted("╭─"),
		t.BoldWhite(title),
		t.Muted(strings.Repeat("─", dashes)+"╮"),
	)
}

func writeBoxSep(w io.Writer, t Theme, innerWidth int) {
	_, _ = fmt.Fprintf(w, "%s\n", t.Muted("├"+strings.Repeat("─", innerWidth)+"┤"))
}

func writeBoxBottom(w io.Writer, t Theme, innerWidth int) {
	_, _ = fmt.Fprintf(w, "%s\n", t.Muted("╰"+strings.Repeat("─", innerWidth)+"╯"))
}

func fitPlain(s string, width int) string {
	if width <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= width {
		return s
	}
	return string(runes[:width])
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
	RenderPrompt(w, t, fmt.Sprintf("Выберите номер [1–%d] (Enter = 1):", count))
}

// RenderSummary prints a left-accent summary block (#1DB954 for success, #F15E6C for error).
func RenderSummary(w io.Writer, t Theme, title, elapsed string, lines []string, isError bool) {
	bar := t.Green("┃")
	icon := t.Green("✓")
	if isError {
		bar = t.Red("┃")
		icon = t.Red("✗")
	}
	header := icon + " " + t.BoldWhite(title)
	if elapsed != "" {
		header += "  " + t.Muted(elapsed)
	}
	writeAccentBlock(w, t, bar, header, lines)
}

// RenderFooter delegates to RenderSummary for success summaries.
func RenderFooter(w io.Writer, t Theme, title, elapsed string, details []string) {
	RenderSummary(w, t, title, elapsed, details, false)
}

// RenderEmptyState prints an amber-accent empty state with actionable recovery hints.
func RenderEmptyState(w io.Writer, t Theme, title string, hints []string) {
	bar := t.Amber("┃")
	header := t.Amber("▲") + " " + t.BoldWhite(title)
	formatted := make([]string, len(hints))
	for i, h := range hints {
		formatted[i] = fmt.Sprintf("%d. %s", i+1, h)
	}
	writeAccentBlock(w, t, bar, header, formatted)
}

// RenderPermissionNotice explains why Windows UAC elevation is needed for action.
func RenderPermissionNotice(w io.Writer, t Theme, action string) {
	if action == "" {
		action = "изменение системного файла hosts"
	}
	bar := t.Amber("┃")
	header := t.Amber("▲") + " " + t.BoldWhite("Требуются права администратора")
	lines := []string{
		"Для действия «" + action + "» Windows запросит UAC.",
		"Проверка IP и статус работают без прав администратора.",
	}
	writeAccentBlock(w, t, bar, header, lines)
}

func writeAccentBlock(w io.Writer, t Theme, bar, header string, lines []string) {
	_, _ = fmt.Fprintf(w, "%s  %s\n", bar, header)
	for _, line := range lines {
		_, _ = fmt.Fprintf(w, "%s  %s\n", bar, t.Secondary(line))
	}
}
