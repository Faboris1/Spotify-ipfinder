// Package tray provides a pure-Go Windows system tray icon, menu builder,
// single-instance mutex, and console helpers without CGO or external deps.
package tray

import (
	"errors"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

// DefaultMutexName is the default named mutex used to keep one tray instance.
const DefaultMutexName = "Local\\Spotify-ipfinderTrayMutex"

// ErrUnsupported is returned by tray operations on non-Windows platforms.
var ErrUnsupported = errors.New("tray: supported on Windows only")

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
	case "suspect", "cooldown", "needs_apply", "offline", "pending":
		return IconAmber
	case "error":
		return IconRed
	case "paused", "starting":
		return IconGray
	default:
		return IconGray
	}
}

// FormatTooltip builds a concise tray tooltip clipped to 125 UTF-16 units for Win32 szTip[128].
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
	return clipUTF16Units(b.String(), maxTooltipRunes)
}

// ClipNotify sanitizes newlines and clips title (60 UTF-16 units) and message (250 UTF-16 units)
// for Win32 NOTIFYICONDATAW szInfoTitle[64] and szInfo[256].
func ClipNotify(title, msg string) (string, string) {
	return clipUTF16Units(cleanOneLine(title), maxNotifyTitleRunes),
		clipUTF16Units(cleanOneLine(msg), maxNotifyMsgRunes)
}

func cleanOneLine(s string) string {
	if winutil.HasControlChars(s) {
		s = strings.Map(func(r rune) rune {
			if r <= 0x1f || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
				return ' '
			}
			return r
		}, s)
	}
	return strings.Join(strings.Fields(s), " ")
}

func clipUTF16Units(s string, max int) string {
	if max <= 0 {
		return ""
	}
	units := 0
	for _, r := range s {
		units += utf16.RuneLen(r)
		if units > max {
			return truncateUTF16(s, max)
		}
	}
	return s
}

func truncateUTF16(s string, max int) string {
	if max == 1 {
		return "…"
	}
	var b strings.Builder
	units := 0
	for _, r := range s {
		n := utf16.RuneLen(r)
		if units+n > max-1 {
			break
		}
		b.WriteRune(r)
		units += n
	}
	b.WriteRune('…')
	return b.String()
}

func clipRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	r := []rune(s)
	return string(r[:max-1]) + "…"
}
