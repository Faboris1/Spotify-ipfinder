package ui

import (
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/Faboris1/Spotify-ipfinder/internal/doctor"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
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
	lines = append(lines, doctorRow(t, i18n.T("ui.doctor.label_live"), formatDoctorLive(t, r)))
	lines = append(lines, doctorRow(t, i18n.T("ui.status.label_covers"), formatCoverStatus(t, r.HostsStatus.HasLikedCover)))
	lines = append(lines, formatDoctorIPv6Lines(t, r.IPv6)...)
	lines = append(lines, formatDoctorConflictLines(t, r.Conflicts, r.ConflictsErr)...)
	lines = append(lines, doctorRow(t, i18n.T("ui.doctor.label_admin"), formatDoctorAdmin(t, r.IsAdmin)))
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
	label := i18n.T("ui.status.label_hosts")
	if r.HostsErr != "" {
		return formatDoctorErrLines(t, label, i18n.T("ui.doctor.hosts_read_err"), r.HostsErr, t.Red)
	}
	return []string{doctorRow(t, label, formatHostsStatus(t, StatusInfo{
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
		return t.Muted(i18n.T("ui.doctor.live_skipped"))
	}
	if !r.LiveOK {
		return t.Red(i18n.T("ui.doctor.live_fail"))
	}
	out := "✅ " + t.Green(i18n.T("ui.doctor.live_ok"))
	if r.LivePing > 0 {
		out += t.Secondary(" · " + formatLatencyPlain(r.LivePing, false))
	}
	return out
}

func formatDoctorIPv6Lines(t Theme, st doctor.IPv6Status) []string {
	label := i18n.T("ui.doctor.label_ipv6")
	if st.LeakWarning {
		lines := []string{
			doctorRow(t, label, t.Amber(i18n.T("ui.doctor.ipv6_leak"))),
			doctorSubLine(t.Muted(i18n.T("ui.doctor.ipv6_leak_sub"))),
		}
		limit := len(st.SpotifyRecords)
		if limit > doctorMaxListItems {
			limit = doctorMaxListItems
		}
		for i := 0; i < limit; i++ {
			lines = appendBulletSubLines(lines, SanitizeText(st.SpotifyRecords[i]), t.Amber)
		}
		if extra := len(st.SpotifyRecords) - limit; extra > 0 {
			lines = append(lines, doctorSubLine(t.Muted(i18n.Tf("ui.doctor.more", extra))))
		}
		lines = appendIPv6ErrLines(lines, t, st)
		for _, chunk := range wrapVisible(i18n.T("ui.doctor.ipv6_leak_hint"), doctorMaxPathCols) {
			lines = append(lines, doctorSubLine(t.Secondary(chunk)))
		}
		return lines
	}
	if st.AddrErr != "" || len(st.LookupErrs) > 0 {
		lines := []string{doctorRow(t, label, t.Amber(i18n.T("ui.doctor.ipv6_incomplete")))}
		return appendIPv6ErrLines(lines, t, st)
	}
	if st.HasGlobal {
		return []string{doctorRow(t, label, "✅ "+t.Green(i18n.T("ui.doctor.ipv6_global_ok")))}
	}
	return []string{doctorRow(t, label, "✅ "+t.Green(i18n.T("ui.doctor.ipv6_clean")))}
}

func appendIPv6ErrLines(lines []string, t Theme, st doctor.IPv6Status) []string {
	if st.AddrErr != "" {
		msg := i18n.Tf("ui.doctor.ipv6_addr_err", normalizeSingleLine(st.AddrErr))
		lines = appendBulletSubLines(lines, msg, t.Amber)
	}
	limit := len(st.LookupErrs)
	if limit > doctorMaxListItems {
		limit = doctorMaxListItems
	}
	for i := 0; i < limit; i++ {
		msg := i18n.Tf("ui.doctor.ipv6_aaaa_err", normalizeSingleLine(st.LookupErrs[i]))
		lines = appendBulletSubLines(lines, msg, t.Amber)
	}
	if extra := len(st.LookupErrs) - limit; extra > 0 {
		lines = append(lines, doctorSubLine(t.Muted(i18n.Tf("ui.doctor.more_aaaa_errs", extra))))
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
	label := i18n.T("ui.doctor.label_conflicts")
	if conflictsErr != "" {
		return formatDoctorErrLines(t, label, i18n.T("ui.doctor.check_err"), conflictsErr, t.Amber)
	}
	if len(conflicts) == 0 {
		return []string{doctorRow(t, label, "✅ "+t.Green(i18n.T("ui.doctor.conflicts_none")))}
	}
	lines := []string{
		doctorRow(t, label, t.Amber(i18n.Tf("ui.doctor.conflicts_found", len(conflicts)))),
	}
	limit := len(conflicts)
	if limit > doctorMaxListItems {
		limit = doctorMaxListItems
	}
	for i := 0; i < limit; i++ {
		c := conflicts[i]
		entry := i18n.Tf("ui.doctor.conflict_entry", c.Line, SanitizeText(c.IP), SanitizeText(c.Host))
		lines = append(lines, doctorSubLine(t.Amber("• "+fitVisible(entry, doctorMaxPathCols-2))))
	}
	if extra := len(conflicts) - limit; extra > 0 {
		lines = append(lines, doctorSubLine(t.Muted(i18n.Tf("ui.doctor.more", extra))))
	}
	return lines
}

func formatDoctorAdmin(t Theme, isAdmin bool) string {
	if isAdmin {
		return "✅ " + t.Green(i18n.T("ui.doctor.admin_yes"))
	}
	return t.Muted(i18n.T("ui.doctor.admin_no"))
}

func formatDoctorAutostartLines(t Theme, installed bool, errText string) []string {
	label := i18n.T("ui.doctor.label_autostart")
	if errText != "" {
		return formatDoctorErrLines(t, label, i18n.T("ui.doctor.check_err"), errText, t.Amber)
	}
	return []string{doctorRow(t, label, formatDoctorAutostart(t, installed))}
}

func formatDoctorAutostart(t Theme, installed bool) string {
	if installed {
		return "✅ " + t.Green(i18n.T("ui.doctor.autostart_on"))
	}
	return t.Muted(i18n.T("ui.doctor.autostart_off"))
}

func formatDoctorSavedIPsLines(t Theme, count int, errText string) []string {
	label := i18n.T("ui.status.label_local")
	if errText != "" {
		return formatDoctorErrLines(t, label, i18n.T("ui.doctor.read_err"), errText, t.Amber)
	}
	return []string{doctorRow(t, label, t.Secondary(i18n.Tf("ui.status.local_count", count)))}
}

func abbreviateUserProfile(p string) string {
	profile := os.Getenv("USERPROFILE")
	if profile == "" || p == "" {
		return p
	}
	profile = strings.TrimRight(profile, `\/`)
	if profile == "" || len(p) < len(profile) {
		return p
	}
	if !strings.EqualFold(p[:len(profile)], profile) {
		return p
	}
	rest := p[len(profile):]
	if rest == "" {
		return "~"
	}
	if rest[0] == '\\' || rest[0] == '/' {
		return "~" + rest
	}
	return p
}

func formatDoctorSpotifyLines(t Theme, running bool, path string) []string {
	lines := []string{doctorRow(t, i18n.T("ui.status.label_spotify"), formatSpotifyStatus(t, running))}
	for _, chunk := range wrapVisible(abbreviateUserProfile(SanitizeText(path)), doctorMaxPathCols) {
		lines = append(lines, doctorSubLine(t.Muted(chunk)))
	}
	return lines
}

func formatDoctorDataDirLines(t Theme, dir string, writable bool) []string {
	status := t.Amber(i18n.T("ui.doctor.datadir_readonly"))
	if writable {
		status = "✅ " + t.Secondary(i18n.T("ui.doctor.datadir_writable"))
	}
	lines := []string{doctorRow(t, i18n.T("ui.doctor.label_datadir"), status)}
	for _, chunk := range wrapVisible(abbreviateUserProfile(SanitizeText(dir)), doctorMaxPathCols) {
		lines = append(lines, doctorSubLine(t.Muted(chunk)))
	}
	return lines
}

func formatDoctorUpdateLines(t Theme, r doctor.Report) []string {
	label := i18n.T("ui.doctor.label_updates")
	if r.UpdateAvailable {
		return formatDoctorUpdateAvailable(t, label, r.LatestVersion, r.ReleaseURL)
	}
	if r.UpdateCheckErr != "" {
		lines := []string{
			doctorRow(t, label, t.Muted(i18n.T("ui.doctor.update_err"))),
		}
		for _, chunk := range wrapVisible(shortDoctorErr(r.UpdateCheckErr), doctorMaxPathCols) {
			lines = append(lines, doctorSubLine(t.Muted(chunk)))
		}
		return lines
	}
	if r.LatestVersion != "" {
		return formatDoctorUpdateCurrent(t, label, r.CurrentVersion, r.LatestVersion)
	}
	return []string{doctorRow(t, label, t.Muted(i18n.T("ui.doctor.update_none")))}
}

func formatDoctorUpdateAvailable(t Theme, label, latestVersion, releaseURL string) []string {
	ver := SanitizeText(latestVersion)
	prefixWidth := VisibleWidth(i18n.Tf("ui.doctor.update_available", ""))
	maxVer := doctorMaxValueCols - prefixWidth
	if maxVer < 0 {
		maxVer = 0
	}
	lines := []string{
		doctorRow(t, label, t.Amber(i18n.Tf("ui.doctor.update_available", fitVisible(ver, maxVer)))),
	}
	if url := SanitizeText(releaseURL); url != "" {
		for _, chunk := range wrapVisible(url, doctorMaxPathCols) {
			lines = append(lines, doctorSubLine(t.Amber(chunk)))
		}
	}
	return lines
}

func formatDoctorUpdateCurrent(t Theme, label, currentVersion, latestVersion string) []string {
	ver := SanitizeText(currentVersion)
	if ver == "" {
		ver = SanitizeText(latestVersion)
	}
	curLabel := i18n.Tf("ui.doctor.update_current_ver", ver)
	if VisibleWidth("✅ "+curLabel) <= doctorMaxValueCols {
		return []string{doctorRow(t, label, "✅ "+t.Green(curLabel))}
	}
	lines := []string{doctorRow(t, label, "✅ "+t.Green(i18n.T("ui.doctor.update_current")))}
	for _, chunk := range wrapVisible(ver, doctorMaxPathCols) {
		lines = append(lines, doctorSubLine(t.Green(chunk)))
	}
	return lines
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
		rw := runeWidth(r)
		if curW+rw > width && len(cur) > 0 {
			split := chooseWrapSplit(cur, lastBreak)
			if seg := strings.TrimRight(string(cur[:split]), " "); seg != "" {
				lines = append(lines, seg)
			}
			if split == len(cur) {
				cur = cur[:0]
				curW = 0
				lastBreak = -1
			} else {
				cur = trimLeadingSpace(cur[split:])
				curW = runeSliceWidth(cur)
				lastBreak = findLastBreak(cur)
			}
		}
		cur = append(cur, r)
		curW += rw
		if r == ' ' || r == '/' || r == '\\' {
			lastBreak = len(cur)
		}
	}
	if seg := strings.TrimRight(string(cur), " "); seg != "" {
		lines = append(lines, seg)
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
		w += runeWidth(r)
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
