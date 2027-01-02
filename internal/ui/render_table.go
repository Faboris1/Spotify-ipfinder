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

// Default column widths sum to 50; plus 5 separators (10) + 2 border spaces = 62 inner width.
var tableColWidths = [6]int{2, 15, 7, 7, 7, 12}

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

// FormatWorkingTable returns a rounded 64-column Unicode table.
// When selectedIdx matches a 0-based row index, that row is highlighted while
// preserving the exact 64-column visual width on every line.
func FormatWorkingTable(t Theme, rows []TableRow, totalDomains, selectedIdx int) string {
	return formatWorkingTableWithTotal(t, rows, totalDomains, selectedIdx, len(rows))
}

func tableWidthsFor(rows []TableRow, totalRows int) [6]int {
	maxIdx := totalRows
	for _, r := range rows {
		if r.Index > maxIdx {
			maxIdx = r.Index
		}
	}
	if maxIdx >= 1000 {
		return [6]int{4, 15, 7, 6, 7, 11}
	}
	if maxIdx >= 100 {
		return [6]int{3, 15, 7, 7, 7, 11}
	}
	return tableColWidths
}

func formatWorkingTableWithTotal(t Theme, rows []TableRow, totalDomains, selectedIdx, totalRows int) string {
	widths := tableWidthsFor(rows, totalRows)
	var b strings.Builder
	writeBoxTop(&b, t, i18n.Tf("ui.table.title", totalRows), tableInnerWidth)
	writeTableHeader(&b, t, widths)
	writeBoxSep(&b, t, tableInnerWidth)
	writeTableBody(&b, t, rows, totalDomains, selectedIdx, widths)
	writeBoxBottom(&b, t, tableInnerWidth)
	if len(rows) > 0 {
		fmt.Fprintf(&b, "%s\n", t.Muted("  "+i18n.T("ui.tcp_caption")))
	}
	return b.String()
}

func writeTableHeader(b *strings.Builder, t Theme, widths [6]int) {
	headers := [6]string{
		i18n.T("ui.table.col_index"),
		i18n.T("ui.table.col_ip"),
		i18n.T("ui.table.col_domains"),
		i18n.T("ui.table.col_ping"),
		i18n.T("ui.table.col_covers"),
		i18n.T("ui.table.col_status"),
	}
	aligns := [6]int{1, -1, 1, 1, 0, -1}
	var cells [6]string
	for i, h := range headers {
		cells[i] = alignStyled(t, colorMuted, false, fitVisible(h, widths[i]), widths[i], aligns[i])
	}
	writeTableRow(b, t, cells)
}

func writeTableBody(b *strings.Builder, t Theme, rows []TableRow, totalDomains, selectedIdx int, widths [6]int) {
	if len(rows) == 0 {
		msg := padRight(t.Muted(i18n.T("ui.table.empty")), tableInnerWidth-2)
		fmt.Fprintf(b, "%s %s %s\n", t.Muted("│"), msg, t.Muted("│"))
		return
	}
	for i, r := range rows {
		if i == selectedIdx {
			writeSelectedTableRow(b, t, r, totalDomains, widths)
		} else {
			writeTableRow(b, t, formatDataRow(t, r, totalDomains, widths))
		}
	}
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

func buildRowCellData(r TableRow, totalDomains int, widths [6]int) [6]rowCellData {
	tot := r.Total
	if tot == 0 {
		tot = totalDomains
	}
	domFG, domBold := colorSecondary, false
	if r.Passed == tot && tot > 0 {
		domFG, domBold = colorWhite, true
	}
	latText := fitVisible(formatLatencyPlain(r.Latency, r.LatencyFailed), widths[3])
	latFG := latencyColor(r.Latency, r.LatencyFailed)
	miscText, miscFG := "—", colorMuted
	if r.MiscOK {
		miscText, miscFG = "✅", colorGreen
	}
	isBest := r.Working && r.Index == 1
	statText := fitVisible(formatStatusPlain(isBest, r.Working), widths[5])
	statFG := statusColor(isBest, r.Working)
	return [6]rowCellData{
		{text: fitVisible(strconv.Itoa(r.Index), widths[0]), fg: colorMuted, align: 1},
		{text: fitVisible(SanitizeText(r.IP), widths[1]), fg: colorWhite, bold: true, align: -1},
		{text: fitVisible(fmt.Sprintf("%d/%d", r.Passed, tot), widths[2]), fg: domFG, bold: domBold, align: 1},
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

func alignStyled(t Theme, fg lipgloss.Color, bold bool, plain string, width, align int) string {
	pad := width - VisibleWidth(plain)
	styled := t.renderFG(fg, bold, plain)
	if pad <= 0 {
		return styled
	}
	switch align {
	case 1:
		return strings.Repeat(" ", pad) + styled
	case 0:
		left := pad / 2
		return strings.Repeat(" ", left) + styled + strings.Repeat(" ", pad-left)
	default:
		return styled + strings.Repeat(" ", pad)
	}
}

func formatDataRow(t Theme, r TableRow, totalDomains int, widths [6]int) [6]string {
	data := buildRowCellData(r, totalDomains, widths)
	var cells [6]string
	for i, c := range data {
		cells[i] = alignStyled(t, c.fg, c.bold, c.text, widths[i], c.align)
	}
	return cells
}

func writeSelectedTableRow(w io.Writer, t Theme, r TableRow, totalDomains int, widths [6]int) {
	data := buildRowCellData(r, totalDomains, widths)
	var inner strings.Builder
	inner.WriteString(t.renderRowCell(colorBrightGreen, true, "❯"))
	sep := t.renderRowCell(colorMuted, false, tableColSpacing)
	for i, c := range data {
		if i > 0 {
			inner.WriteString(sep)
		}
		padded := alignPlain(c.text, widths[i], c.align)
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

func formatStatusPlain(isBest, working bool) string {
	if isBest {
		return i18n.T("ui.table.status_best")
	}
	if working {
		return i18n.T("ui.table.status_working")
	}
	return i18n.T("ui.table.status_partial")
}

func statusColor(isBest, working bool) lipgloss.Color {
	if isBest {
		return colorBrightGreen
	}
	if working {
		return colorSecondary
	}
	return colorMuted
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
