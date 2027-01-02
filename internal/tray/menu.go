package tray

import (
	"fmt"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

// BuildMenuSpec constructs the localized Spotify-clean popup menu layout.
func BuildMenuSpec(s StateSnapshot) []MenuItemSpec {
	items := make([]MenuItemSpec, 0, 26)
	items = append(items, buildHeaderItems(s)...)
	items = append(items, separatorItem())
	items = append(items, buildActionItems(s)...)
	items = append(items, separatorItem())
	items = append(items, buildToggleItems(s)...)
	items = append(items, separatorItem())
	items = append(items, buildHostsItems()...)
	items = append(items, separatorItem())
	items = append(items, buildSystemItems(s)...)
	items = append(items, separatorItem())
	items = append(items, actionItem(CmdQuit, i18n.T("tray.quit")))
	return items
}

func buildHeaderItems(s StateSnapshot) []MenuItemSpec {
	status := cleanOneLine(s.StatusText)
	if status == "" {
		status = "—"
	}

	ipText := cleanOneLine(s.ActiveIP)
	if ipText == "" {
		ipText = i18n.T("tray.header_ip_unset")
	} else if s.DomainCount > 0 {
		ipText = fmt.Sprintf("%s (%d)", ipText, s.DomainCount)
	}

	covers := "—"
	if s.HasCovers {
		covers = "✅"
	}

	watchdog := i18n.T("tray.state_off")
	if s.WatchdogEnabled && s.ManualPaused {
		watchdog = i18n.T("tray.state_off_paused")
	} else if s.WatchdogEnabled {
		watchdog = i18n.T("tray.state_on")
	}

	return []MenuItemSpec{
		disabledItem(i18n.Tf("tray.header_status", status)),
		disabledItem(i18n.Tf("tray.header_hosts", ipText, covers)),
		disabledItem(i18n.Tf("tray.header_watchdog", watchdog)),
	}
}

func buildActionItems(s StateSnapshot) []MenuItemSpec {
	items := []MenuItemSpec{
		{ID: CmdScanNow, Label: i18n.T("tray.scan_now"), Enabled: true, Default: true},
		actionItem(CmdLightCheck, i18n.T("tray.light_check")),
	}
	if s.HasPending {
		items = append(items, actionItem(CmdApplyPending, i18n.T("tray.apply_pending")))
	}
	items = append(items, MenuItemSpec{
		Label:   i18n.T("tray.pick_ip_submenu"),
		Enabled: true,
		Submenu: buildIPSubmenu(s.Choices),
	})
	return items
}

func buildIPSubmenu(choices []IPChoice) []MenuItemSpec {
	var items []MenuItemSpec
	for i, c := range choices {
		if !c.Working || c.IP == "" {
			continue
		}
		if uint64(CmdPickIPBase)+uint64(i) > 0xFFFF || len(items) >= maxMenuChoices {
			break
		}
		label := formatChoiceLabel(c, len(items) == 0)
		items = append(items, MenuItemSpec{
			ID:      CmdPickIPBase + uint32(i),
			Label:   label,
			Enabled: true,
			Checked: c.Active,
			Radio:   true,
		})
	}
	if len(items) == 0 {
		return []MenuItemSpec{disabledItem(i18n.T("tray.no_working_ips"))}
	}
	return items
}

func formatChoiceLabel(c IPChoice, isBest bool) string {
	var b strings.Builder
	if isBest {
		b.WriteString("🏆 ")
	}
	ip := cleanOneLine(c.IP)
	if c.PingMs <= 0 {
		b.WriteString(i18n.Tf("tray.choice_label_no_ping", ip, c.Passed, c.Total))
	} else {
		b.WriteString(i18n.Tf("tray.choice_label", ip, c.Passed, c.Total, c.PingMs))
	}
	if c.HasCovers {
		b.WriteString(" ✅")
	}
	return b.String()
}

func buildToggleItems(s StateSnapshot) []MenuItemSpec {
	return []MenuItemSpec{
		checkItem(CmdToggleWatchdog, i18n.T("tray.toggle_watchdog"), s.WatchdogEnabled),
		checkItem(CmdTogglePause, i18n.T("tray.toggle_pause"), s.ManualPaused),
		checkItem(CmdToggleAutoRestart, i18n.T("tray.toggle_auto_restart"), s.AutoRestartSpotify),
		checkItem(CmdToggleNotifications, i18n.T("tray.toggle_notifications"), s.NotificationsEnabled),
	}
}

func buildHostsItems() []MenuItemSpec {
	return []MenuItemSpec{
		actionItem(CmdRestartSpotify, i18n.T("tray.restart_spotify")),
		actionItem(CmdRemoveHosts, i18n.T("tray.remove_hosts")),
		actionItem(CmdRestoreHosts, i18n.T("tray.restore_hosts")),
	}
}

func isUpdateBusy(state string) bool {
	switch state {
	case "checking", "downloading", "verifying", "installing", "restarting":
		return true
	default:
		return false
	}
}

func buildSystemItems(s StateSnapshot) []MenuItemSpec {
	items := []MenuItemSpec{
		checkItem(CmdToggleAutostart, i18n.T("tray.toggle_autostart"), s.AutostartInstalled),
		checkItem(CmdToggleAutoUpdate, i18n.T("tray.toggle_auto_update"), s.AutoUpdateCheck),
	}
	if !s.IsAdmin {
		items = append(items, actionItem(CmdElevate, i18n.T("tray.elevate")))
	}
	if tag := cleanOneLine(s.LatestReleaseTag); tag != "" {
		if isUpdateBusy(s.UpdateState) {
			items = append(items, MenuItemSpec{
				ID:      CmdInstallUpdate,
				Label:   i18n.Tf("tray.install_update_busy", tag),
				Enabled: false,
			})
		} else {
			items = append(items, actionItem(CmdInstallUpdate, i18n.Tf("tray.install_update", tag)))
		}
	} else if s.UpdateState == "checking" {
		items = append(items, MenuItemSpec{ID: CmdCheckUpdate, Label: i18n.T("tray.check_update"), Enabled: false})
	} else {
		items = append(items, actionItem(CmdCheckUpdate, i18n.T("tray.check_update")))
	}
	items = append(items,
		actionItem(CmdToggleLanguage, i18n.T("tray.toggle_language")),
		actionItem(CmdOpenDataDir, i18n.T("tray.open_data_dir")),
		actionItem(CmdOpenLog, i18n.T("tray.open_log")),
	)
	return items
}

// DispatchCommand routes a popup menu command ID to the Backend.
// Destructive hosts operations ask for confirmation via Backend.Confirm first.
func DispatchCommand(id uint32, snap StateSnapshot, b Backend) bool {
	if b == nil {
		return false
	}
	if id >= CmdPickIPBase {
		return dispatchPickIP(id-CmdPickIPBase, snap.Choices, b)
	}
	return dispatchStaticCommand(id, b)
}

func dispatchPickIP(idx uint32, choices []IPChoice, b Backend) bool {
	if uint64(idx) >= uint64(len(choices)) {
		return false
	}
	choice := choices[idx]
	if !choice.Working || choice.IP == "" {
		return false
	}
	b.PickIP(choice.IP)
	return true
}

func dispatchStaticCommand(id uint32, b Backend) bool {
	switch id {
	case CmdScanNow:
		b.ScanNow()
	case CmdLightCheck:
		b.LightCheck()
	case CmdApplyPending:
		b.ApplyPending()
	case CmdToggleWatchdog:
		b.ToggleWatchdog()
	case CmdTogglePause:
		b.TogglePause()
	case CmdToggleAutoRestart:
		b.ToggleAutoRestart()
	case CmdToggleNotifications:
		b.ToggleNotifications()
	case CmdRestartSpotify:
		b.RestartSpotify()
	case CmdRemoveHosts:
		if b.Confirm(i18n.T("tray.confirm_remove_title"), i18n.T("tray.confirm_remove_msg")) {
			b.RemoveHosts()
		}
	case CmdRestoreHosts:
		if b.Confirm(i18n.T("tray.confirm_restore_title"), i18n.T("tray.confirm_restore_msg")) {
			b.RestoreHosts()
		}
	default:
		return dispatchSystemCommand(id, b)
	}
	return true
}

func dispatchSystemCommand(id uint32, b Backend) bool {
	switch id {
	case CmdToggleAutostart:
		b.ToggleAutostart()
	case CmdToggleAutoUpdate:
		b.ToggleAutoUpdate()
	case CmdToggleLanguage:
		b.ToggleLanguage()
	case CmdElevate:
		b.Elevate()
	case CmdCheckUpdate:
		b.CheckUpdate()
	case CmdInstallUpdate:
		b.InstallUpdate()
	case CmdOpenDataDir:
		b.OpenDataDir()
	case CmdOpenLog:
		b.OpenLog()
	case CmdQuit:
		b.Quit()
	default:
		return false
	}
	return true
}

func disabledItem(label string) MenuItemSpec {
	return MenuItemSpec{Label: label, Enabled: false}
}

func actionItem(id uint32, label string) MenuItemSpec {
	return MenuItemSpec{ID: id, Label: label, Enabled: true}
}

func checkItem(id uint32, label string, checked bool) MenuItemSpec {
	return MenuItemSpec{ID: id, Label: label, Enabled: true, Checked: checked}
}

func separatorItem() MenuItemSpec {
	return MenuItemSpec{Separator: true}
}
