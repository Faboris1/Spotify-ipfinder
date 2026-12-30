package ui

import (
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/Faboris1/Spotify-ipfinder/internal/doctor"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
)

const (
	doctorMaxListItems = 4
	doctorMaxErrRunes  = 40
	doctorMaxPathCols  = layoutWidth - 7 // border (1) + padding (2) + indent (2) + slack (2)
	doctorMaxValueCols = layoutWidth - 3 - statusLabelWidth - 2
)

// RenderDoctor prints a 64-column Lip Gloss left-accent diagnostic report for doctor.Report.
// In Color: false mode the output contains zero ANSI escape sequences.
func RenderDoctor(w io.Writer, t Theme, r doctor.Report) {
	lines := make([]string, 0, 20)
	lines = append(lines, formatDoctorHostsLines(t, r)...)
	lines = append(lines, doctorRow(t, "Проверка связи", formatDoctorLive(t, r)))
	lines = append(lines, doctorRow(t, "Обложки Liked Songs", formatCoverStatus(t, r.HostsStatus.HasLikedCover)))
	lines = append(lines, formatDoctorIPv6Lines(t, r.IPv6)...)
	lines = append(lines, formatDoctorConflictLines(t, r.Conflicts, r.ConflictsErr)...)
	lines = append(lines, doctorRow(t, "Права администратора", formatDoctorAdmin(t, r.IsAdmin)))
	lines = append(lines, formatDoctorAutostartLines(t, r.AutostartInstalled, r.AutostartErr)...)
	lines = append(lines, formatDoctorSpotifyLines(t, r.SpotifyRunning, r.SpotifyPath)...)
	lines = append(lines, formatDoctorDataDirLines(t, r.DataDir, r.DataDirWritable)...)
	lines = append(lines, formatDoctorSavedIPsLines(t, r.SavedIPCount, r.LoadIPsErr)...)
	lines = append(lines, formatDoctorUpdateLines(t, r)...)

	writeBorderBlock(w, t, doctorAccentColor(r), lines)
}

func doctorAccentColor(r doctor.Report) lipgloss.Color {
	if (r.LiveChecked && !r.LiveOK) || r.HostsErr != "" {
		return colorRed
	}
	if r.IPv6.LeakWarning || len(r.Conflicts) > 0 || r.UpdateAvailable || !r.DataDirWritable || hasDoctorCheckErr(r) {
		return colorAmber
	}
	if r.HostsStatus.Active {
		return colorGreen
	}
	return colorMuted
}

func hasDoctorCheckErr(r doctor.Report) bool {
	return r.ConflictsErr != "" || r.LoadIPsErr != "" || r.AutostartErr != "" ||
		r.IPv6.AddrErr != "" || len(r.IPv6.LookupErrs) > 0
}

func formatDoctorHostsLines(t Theme, r doctor.Report) []string {
	if r.HostsErr != "" {
		return formatDoctorErrLines(t, "hosts", "✖ Ошибка чтения", r.HostsErr, t.Red)
	}
	return []string{doctorRow(t, "hosts", formatHostsStatus(t, StatusInfo{
		Active:      r.HostsStatus.Active,
		IP:          r.HostsStatus.IP,
		DomainCount: len(r.HostsStatus.Domains),
	}))}
}

func formatDoctorErrLines(t Theme, label, headline, errText string, colorFn func(string) string) []string {
	lines := []string{doctorRow(t, label, colorFn(headline))}
	for _, chunk := range wrapVisible(normalizeSingleLine(errText), doctorMaxPathCols) {
		lines = append(lines, doctorSubLine(colorFn(chunk)))
	}
	return lines
}

func doctorRow(t Theme, label, value string) string {
	return t.Muted(padRight(label, statusLabelWidth)) + "  " + value
}

func doctorSubLine(s string) string {
	return "  " + s
}

func formatDoctorLive(t Theme, r doctor.Report) string {
	if !r.LiveChecked {
		return t.Muted("— Не выполнялась")
	}
	if !r.LiveOK {
		return t.Red("✖ Недоступен")
	}
	out := "✅ " + t.Green("Работает")
	if r.LivePing > 0 {
		out += t.Secondary(" · " + formatLatencyPlain(r.LivePing, false))
	}
	return out
}

func formatDoctorIPv6Lines(t Theme, st doctor.IPv6Status) []string {
	if st.LeakWarning {
		lines := []string{
			doctorRow(t, "IPv6", t.Amber("▲ Обнаружена утечка IPv6")),
			doctorSubLine(t.Muted("AAAA поверх IPv4 hosts")),
		}
		limit := len(st.SpotifyRecords)
		if limit > doctorMaxListItems {
			limit = doctorMaxListItems
		}
		for i := 0; i < limit; i++ {
			lines = appendBulletSubLines(lines, SanitizeText(st.SpotifyRecords[i]), t.Amber)
		}
		if extra := len(st.SpotifyRecords) - limit; extra > 0 {
			lines = append(lines, doctorSubLine(t.Muted(fmt.Sprintf("+ ещё %d", extra))))
		}
		lines = appendIPv6ErrLines(lines, t, st)
		for _, chunk := range wrapVisible("Совет: отключите IPv6 на адаптере или проверьте DNS.", doctorMaxPathCols) {
			lines = append(lines, doctorSubLine(t.Secondary(chunk)))
		}
		return lines
	}
	if st.AddrErr != "" || len(st.LookupErrs) > 0 {
		lines := []string{doctorRow(t, "IPv6", t.Amber("▲ Неполная проверка IPv6"))}
		return appendIPv6ErrLines(lines, t, st)
	}
	if st.HasGlobal {
		return []string{doctorRow(t, "IPv6", "✅ "+t.Green("Глобальный IPv6, AAAA в норме"))}
	}
	return []string{doctorRow(t, "IPv6", "✅ "+t.Green("Утечек IPv6 не обнаружено"))}
}

func appendIPv6ErrLines(lines []string, t Theme, st doctor.IPv6Status) []string {
	if st.AddrErr != "" {
		msg := "Адреса: " + normalizeSingleLine(st.AddrErr)
		lines = appendBulletSubLines(lines, msg, t.Amber)
	}
	limit := len(st.LookupErrs)
	if limit > doctorMaxListItems {
		limit = doctorMaxListItems
	}
	for i := 0; i < limit; i++ {
		msg := "AAAA: " + normalizeSingleLine(st.LookupErrs[i])
		lines = appendBulletSubLines(lines, msg, t.Amber)
	}
	if extra := len(st.LookupErrs) - limit; extra > 0 {
		lines = append(lines, doctorSubLine(t.Muted(fmt.Sprintf("+ ещё %d ошибок AAAA", extra))))
	}
	return lines
}

func appendBulletSubLines(lines []string, text string, colorFn func(string) string) []string {
	for j, chunk := range wrapVisible(text, doctorMaxPathCols-2) {
		prefix := "  "
		if j == 0 {
			prefix = "• "
		}
		lines = append(lines, doctorSubLine(colorFn(prefix+chunk)))
	}
	return lines
}

func formatDoctorConflictLines(t Theme, conflicts []hosts.Conflict, conflictsErr string) []string {
	if conflictsErr != "" {
		return formatDoctorErrLines(t, "Конфликты hosts", "▲ Ошибка проверки", conflictsErr, t.Amber)
	}
	if len(conflicts) == 0 {
		return []string{doctorRow(t, "Конфликты hosts", "✅ "+t.Green("Конфликтов нет"))}
	}
	lines := []string{
		doctorRow(t, "Конфликты hosts", t.Amber(fmt.Sprintf("▲ Найдено: %d", len(conflicts)))),
	}
	limit := len(conflicts)
	if limit > doctorMaxListItems {
		limit = doctorMaxListItems
	}
	for i := 0; i < limit; i++ {
		c := conflicts[i]
		entry := fmt.Sprintf("стр. %d: %s → %s", c.Line, SanitizeText(c.IP), SanitizeText(c.Host))
		lines = append(lines, doctorSubLine(t.Amber("• "+fitVisible(entry, doctorMaxPathCols-2))))
	}
	if extra := len(conflicts) - limit; extra > 0 {
		lines = append(lines, doctorSubLine(t.Muted(fmt.Sprintf("+ ещё %d", extra))))
	}
	return lines
}

func formatDoctorAdmin(t Theme, isAdmin bool) string {
	if isAdmin {
		return "✅ " + t.Green("Есть")
	}
	return t.Muted("— Нет (UAC при записи hosts)")
}

func formatDoctorAutostartLines(t Theme, installed bool, errText string) []string {
	if errText != "" {
		return formatDoctorErrLines(t, "Автозапуск", "▲ Ошибка проверки", errText, t.Amber)
	}
	return []string{doctorRow(t, "Автозапуск", formatDoctorAutostart(t, installed))}
}

func formatDoctorAutostart(t Theme, installed bool) string {
	if installed {
		return "✅ " + t.Green("Включена")
	}
	return t.Muted("— Выключена")
}

func formatDoctorSavedIPsLines(t Theme, count int, errText string) []string {
	if errText != "" {
		return formatDoctorErrLines(t, "Локальный список", "▲ Ошибка чтения", errText, t.Amber)
	}
	return []string{doctorRow(t, "Локальный список", t.Secondary(fmt.Sprintf("%d IP в ips.txt", count)))}
}

func formatDoctorSpotifyLines(t Theme, running bool, path string) []string {
	lines := []string{doctorRow(t, "Spotify Desktop", formatSpotifyStatus(t, running))}
	for _, chunk := range wrapVisible(SanitizeText(path), doctorMaxPathCols) {
		lines = append(lines, doctorSubLine(t.Muted(chunk)))
	}
	return lines
}

func formatDoctorDataDirLines(t Theme, dir string, writable bool) []string {
	status := t.Amber("▲ только чтение (резерв)")
	if writable {
		status = "✅ " + t.Secondary("доступен для записи")
	}
	lines := []string{doctorRow(t, "Каталог данных", status)}
	for _, chunk := range wrapVisible(SanitizeText(dir), doctorMaxPathCols) {
		lines = append(lines, doctorSubLine(t.Muted(chunk)))
	}
	return lines
}

func formatDoctorUpdateLines(t Theme, r doctor.Report) []string {
	if r.UpdateAvailable {
		ver := SanitizeText(r.LatestVersion)
		lines := []string{
			doctorRow(t, "Обновления", t.Amber("▲ Доступна "+fitVisible(ver, doctorMaxValueCols-11))),
		}
		if url := SanitizeText(r.ReleaseURL); url != "" {
			for _, chunk := range wrapVisible(url, doctorMaxPathCols) {
				lines = append(lines, doctorSubLine(t.Amber(chunk)))
			}
		}
		return lines
	}
	if r.UpdateCheckErr != "" {
		lines := []string{
			doctorRow(t, "Обновления", t.Muted("— Не удалось проверить")),
		}
		errMsg := shortDoctorErr(r.UpdateCheckErr)
		for _, chunk := range wrapVisible(errMsg, doctorMaxPathCols) {
			lines = append(lines, doctorSubLine(t.Muted(chunk)))
		}
		return lines
	}
	if r.LatestVersion != "" {
		ver := SanitizeText(r.CurrentVersion)
		if ver == "" {
			ver = SanitizeText(r.LatestVersion)
		}
		label := "Актуальная версия (" + ver + ")"
		if VisibleWidth("✅ "+label) <= doctorMaxValueCols {
			return []string{doctorRow(t, "Обновления", "✅ "+t.Green(label))}
		}
		lines := []string{doctorRow(t, "Обновления", "✅ "+t.Green("Актуальная версия"))}
		for _, chunk := range wrapVisible(ver, doctorMaxPathCols) {
			lines = append(lines, doctorSubLine(t.Green(chunk)))
		}
		return lines
	}
	return []string{doctorRow(t, "Обновления", t.Muted("— Не проверялось"))}
}

func shortDoctorErr(s string) string {
	clean := normalizeSingleLine(s)
	runes := []rune(clean)
	if len(runes) <= doctorMaxErrRunes {
		return clean
	}
	return string(runes[:doctorMaxErrRunes-1]) + "…"
}

func wrapVisible(s string, width int) []string {
	if s == "" {
		return nil
	}
	if width <= 0 {
		return []string{s}
	}
	var lines []string
	var cur []rune
	curW := 0
	lastBreak := -1
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if curW+rw > width && len(cur) > 0 {
			split := chooseWrapSplit(cur, lastBreak)
			lines = append(lines, strings.TrimRight(string(cur[:split]), " "))
			cur = trimLeadingSpace(cur[split:])
			curW = runeSliceWidth(cur)
			lastBreak = findLastBreak(cur)
		}
		cur = append(cur, r)
		curW += rw
		if r == ' ' || r == '/' || r == '\\' {
			lastBreak = len(cur)
		}
	}
	if len(cur) > 0 {
		lines = append(lines, string(cur))
	}
	return lines
}

func chooseWrapSplit(cur []rune, lastBreak int) int {
	if lastBreak > len(cur)/2 && lastBreak < len(cur) {
		return lastBreak
	}
	return len(cur)
}

func trimLeadingSpace(runes []rune) []rune {
	i := 0
	for i < len(runes) && runes[i] == ' ' {
		i++
	}
	return runes[i:]
}

func runeSliceWidth(runes []rune) int {
	w := 0
	for _, r := range runes {
		w += lipgloss.Width(string(r))
	}
	return w
}

func findLastBreak(runes []rune) int {
	for i := len(runes) - 1; i >= 0; i-- {
		if runes[i] == ' ' || runes[i] == '/' || runes[i] == '\\' {
			return i + 1
		}
	}
	return -1
}
