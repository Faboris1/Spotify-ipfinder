// Package tray provides a pure-Go Windows system tray icon, menu builder,
// single-instance mutex, and console helpers without CGO or external deps.
package tray

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

// DefaultMutexName is the default named mutex used to keep one tray instance.
const DefaultMutexName = "Local\\Spotify-ipfinderTrayMutex"

// IconKind selects which status badge icon is displayed in the system tray.
type IconKind int

const (
	// IconGreen indicates healthy operation ("ok").
	IconGreen IconKind = iota
	// IconBrightGreen indicates an active scan ("scanning").
	IconBrightGreen
	// IconAmber indicates degraded, pending, or offline states.
	IconAmber
	// IconRed indicates an error state ("error").
	IconRed
	// IconGray indicates paused or starting states.
	IconGray
)

// IPChoice describes one candidate IP from the latest scan for the tray menu.
type IPChoice struct {
	IP        string
	Passed    int
	Total     int
	PingMs    int
	Working   bool
	HasCovers bool
	Active    bool
}

// Event describes a single recent watchdog event displayed in the flyout.
type Event struct {
	At      time.Time
	Level   string
	Message string
}

// Flyout is implemented by the native tray flyout panel without creating an
// import cycle between internal/tray and internal/flyout.
type Flyout interface {
	Toggle(anchorX, anchorY int32)
	Show(anchorX, anchorY int32)
	Hide()
	Refresh()
	Close()
}

// RunOptions configures optional native flyout and power-resume hooks for RunWithOptions.
type RunOptions struct {
	FlyoutFactory func(ownerHwnd uintptr) Flyout
	OnPowerResume func()
	OpenOnStart   bool
}

// StateSnapshot is the decoupled UI view passed into the tray package.
type StateSnapshot struct {
	State                string
	StatusText           string
	ActiveIP             string
	DomainCount          int
	HasCovers            bool
	WatchdogEnabled      bool
	ManualPaused         bool
	AutoRestartSpotify   bool
	NotificationsEnabled bool
	IsAdmin              bool
	HasPending           bool
	PendingIP            string
	PendingPassed        int
	PendingTotal         int
	PendingPingMs        int
	LastPingMs           int
	PingHistory          []int
	NextCheckAt          time.Time
	Failures             int
	FailThreshold        int
	Events               []Event
	Version              string
	Lang                 string
	AutostartInstalled   bool
	AutoUpdateCheck      bool
	LatestReleaseTag     string
	LatestReleaseURL     string
	QuickCheckState      string
	QuickCheckPingMs     int
	QuickCheckSeq        uint64
	UpdateState          string
	UpdateProgress       int
	UpdateError          string
	CoverFallbackIP      string
	Choices              []IPChoice
}

// MenuItemSpec describes a single platform-independent popup menu entry.
type MenuItemSpec struct {
	ID        uint32
	Label     string
	Enabled   bool
	Checked   bool
	Radio     bool
	Default   bool
	Separator bool
	Submenu   []MenuItemSpec
}

// Command IDs used by popup menu items and DispatchCommand.
const (
	CmdScanNow uint32 = 1001 + iota
	CmdLightCheck
	CmdApplyPending
	CmdToggleWatchdog
	CmdTogglePause
	CmdToggleAutoRestart
	CmdToggleNotifications
	CmdRestartSpotify
	CmdRemoveHosts
	CmdRestoreHosts
	CmdToggleAutostart
	CmdElevate
	CmdCheckUpdate
	CmdOpenDataDir
	CmdOpenLog
	CmdQuit
	CmdToggleLanguage
	CmdToggleAutoUpdate
	CmdInstallUpdate

	// CmdPickIPBase is the base ID for IP submenu entries (CmdPickIPBase + index).
	CmdPickIPBase uint32 = 2000
)

const (
	maxTooltipRunes     = 125
	maxNotifyTitleRunes = 60
	maxNotifyMsgRunes   = 250
	maxMenuChoices      = 15
)

// Backend handles user actions triggered from the system tray menu.
type Backend interface {
	Snapshot() StateSnapshot
	ScanNow()
	LightCheck()
	ApplyPending()
	PickIP(ip string)
	ToggleWatchdog()
	TogglePause()
	ToggleAutoRestart()
	ToggleNotifications()
	RestartSpotify()
	RemoveHosts()
	RestoreHosts()
	ToggleAutostart()
	ToggleAutoUpdate()
	ToggleLanguage()
	Elevate()
	CheckUpdate()
	InstallUpdate()
	OpenDataDir()
	OpenLog()
	Confirm(title, message string) bool
	Quit()
}

// IconKindForState maps an engine state string to a tray icon color kind.
func IconKindForState(state string) IconKind {
	switch state {
	case "ok":
		return IconGreen
	case "scanning":
		return IconBrightGreen
	case "suspect", "cooldown", "needs_apply", "offline":
		return IconAmber
	case "error":
		return IconRed
	case "paused", "starting":
		return IconGray
	default:
		return IconGray
	}
}

// FormatTooltip builds a concise tray tooltip clipped to 125 runes for Win32 szTip[128].
func FormatTooltip(s StateSnapshot) string {
	status := cleanOneLine(s.StatusText)
	if status == "" {
		status = cleanOneLine(s.State)
	}
	if status == "" {
		status = i18n.T("tray.tooltip_starting")
	}

	var b strings.Builder
	b.WriteString(i18n.Tf("tray.tooltip", status))
	if ip := cleanOneLine(s.ActiveIP); ip != "" {
		b.WriteString(" · ")
		b.WriteString(ip)
		if s.HasCovers {
			b.WriteString(" ✅")
		}
	}
	return clipRunes(b.String(), maxTooltipRunes)
}

// ClipNotify sanitizes newlines and clips title (60 runes) and message (250 runes)
// for Win32 NOTIFYICONDATAW szInfoTitle[64] and szInfo[256].
func ClipNotify(title, msg string) (string, string) {
	return clipRunes(cleanOneLine(title), maxNotifyTitleRunes),
		clipRunes(cleanOneLine(msg), maxNotifyMsgRunes)
}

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
		if len(items) >= maxMenuChoices {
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
	if c.PingMs <= 0 {
		b.WriteString(i18n.Tf("tray.choice_label_no_ping", c.IP, c.Passed, c.Total))
	} else {
		b.WriteString(i18n.Tf("tray.choice_label", c.IP, c.Passed, c.Total, c.PingMs))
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

func cleanOneLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.Join(strings.Fields(s), " ")
}

func clipRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	if max == 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}
