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
)

// RenderDoctor prints a 64-column Lip Gloss left-accent diagnostic report for doctor.Report.
// In Color: false mode the output contains zero ANSI escape sequences.
func RenderDoctor(w io.Writer, t Theme, r doctor.Report) {
	lines := make([]string, 0, 18)
	lines = append(lines, doctorRow(t, "hosts", formatHostsStatus(t, StatusInfo{
		Active:      r.HostsStatus.Active,
		IP:          r.HostsStatus.IP,
		DomainCount: len(r.HostsStatus.Domains),
	})))
	lines = append(lines, doctorRow(t, "Проверка связи", formatDoctorLive(t, r)))
	lines = append(lines, doctorRow(t, "Обложки Liked Songs", formatCoverStatus(t, r.HostsStatus.HasLikedCover)))
	lines = append(lines, formatDoctorIPv6Lines(t, r.IPv6)...)
	lines = append(lines, formatDoctorConflictLines(t, r.Conflicts)...)
	lines = append(lines, doctorRow(t, "Права администратора", formatDoctorAdmin(t, r.IsAdmin)))
	lines = append(lines, doctorRow(t, "Автозапуск", formatDoctorAutostart(t, r.AutostartInstalled)))
	lines = append(lines, formatDoctorSpotifyLines(t, r.SpotifyRunning, r.SpotifyPath)...)
	lines = append(lines, formatDoctorDataDirLines(t, r.DataDir, r.DataDirWritable)...)
	lines = append(lines, doctorRow(t, "Локальный список", t.Secondary(fmt.Sprintf("%d IP в ips.txt", r.SavedIPCount))))
	lines = append(lines, formatDoctorUpdateLines(t, r)...)

	writeBorderBlock(w, t, doctorAccentColor(r), lines)
}

func doctorAccentColor(r doctor.Report) lipgloss.Color {
	if r.LiveChecked && !r.LiveOK {
		return colorRed
	}
	if r.IPv6.LeakWarning || len(r.Conflicts) > 0 || r.UpdateAvailable || !r.DataDirWritable {
		return colorAmber
	}
	if r.HostsStatus.Active {
		return colorGreen
	}
	return colorMuted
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
			doctorRow(t, "IPv6", t.Amber("▲ Обнаружена утечка IPv6 (AAAA поверх IPv4 hosts)")),
		}
		limit := len(st.SpotifyRecords)
		if limit > doctorMaxListItems {
			limit = doctorMaxListItems
		}
		for i := 0; i < limit; i++ {
			lines = append(lines, doctorSubLine(t.Amber("• "+fitVisible(st.SpotifyRecords[i], doctorMaxPathCols))))
		}
		if extra := len(st.SpotifyRecords) - limit; extra > 0 {
			lines = append(lines, doctorSubLine(t.Muted(fmt.Sprintf("+ ещё %d", extra))))
		}
		lines = append(lines, doctorSubLine(t.Secondary("Совет: отключите IPv6 на адаптере или проверьте DNS.")))
		return lines
	}
	if st.HasGlobal {
		return []string{doctorRow(t, "IPv6", "✅ "+t.Green("Глобальный IPv6 есть, конфликтов AAAA нет"))}
	}
	return []string{doctorRow(t, "IPv6", "✅ "+t.Green("Утечек IPv6 не обнаружено"))}
}

func formatDoctorConflictLines(t Theme, conflicts []hosts.Conflict) []string {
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
		entry := fmt.Sprintf("стр. %d: %s → %s", c.Line, c.IP, c.Host)
		lines = append(lines, doctorSubLine(t.Amber("• "+fitVisible(entry, doctorMaxPathCols))))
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

func formatDoctorAutostart(t Theme, installed bool) string {
	if installed {
		return "✅ " + t.Green("Включена")
	}
	return t.Muted("— Выключена")
}

func formatDoctorSpotifyLines(t Theme, running bool, path string) []string {
	lines := []string{doctorRow(t, "Spotify Desktop", formatSpotifyStatus(t, running))}
	if path != "" {
		lines = append(lines, doctorSubLine(t.Muted(fitVisible(path, doctorMaxPathCols))))
	}
	return lines
}

func formatDoctorDataDirLines(t Theme, dir string, writable bool) []string {
	status := t.Amber("▲ только чтение (резерв)")
	if writable {
		status = "✅ " + t.Secondary("доступен для записи")
	}
	lines := []string{doctorRow(t, "Каталог данных", status)}
	if dir != "" {
		lines = append(lines, doctorSubLine(t.Muted(fitVisible(dir, doctorMaxPathCols))))
	}
	return lines
}

func formatDoctorUpdateLines(t Theme, r doctor.Report) []string {
	if r.UpdateAvailable {
		msg := "▲ Доступна " + r.LatestVersion
		if r.ReleaseURL != "" {
			msg += " — " + r.ReleaseURL
		}
		return []string{doctorRow(t, "Обновления", t.Amber(msg))}
	}
	if r.UpdateCheckErr != "" {
		return []string{doctorRow(t, "Обновления", t.Muted("— Не удалось проверить ("+shortDoctorErr(r.UpdateCheckErr)+")"))}
	}
	if r.LatestVersion != "" {
		ver := r.CurrentVersion
		if ver == "" {
			ver = r.LatestVersion
		}
		return []string{doctorRow(t, "Обновления", "✅ "+t.Green("Актуальная версия ("+ver+")"))}
	}
	return []string{doctorRow(t, "Обновления", t.Muted("— Не проверялось"))}
}

func shortDoctorErr(s string) string {
	clean := strings.Join(strings.Fields(s), " ")
	runes := []rune(clean)
	if len(runes) <= doctorMaxErrRunes {
		return clean
	}
	return string(runes[:doctorMaxErrRunes-1]) + "…"
}
