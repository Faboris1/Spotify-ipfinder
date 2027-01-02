package flyout

import (
	"math"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

// Tab identifies one of the three flyout views.
type Tab uint8

const (
	TabOverview Tab = iota
	TabServers
	TabSettings
)

// ControlID uniquely identifies every interactive element inside the flyout.
type ControlID int

const (
	ControlNone ControlID = iota

	ControlVersionPill
	ControlLangPill
	ControlClose

	ControlTabOverview
	ControlTabServers
	ControlTabSettings

	ControlUpdateApply
	ControlPendingApply
	ControlPrimaryCTA
	ControlQuickCheck
	ControlRestartSpotify
	ControlOpenLog

	ControlServersEmptyCTA
	ControlServersRescan

	ControlToggleWatchdog
	ControlTogglePause
	ControlToggleAutoRestart
	ControlToggleNotifications
	ControlToggleAutostart
	ControlToggleAutoUpdate
	ControlRemoveHosts
	ControlRestoreHosts
	ControlElevate

	ControlUtilFolder
	ControlUtilLog
	ControlUtilUpdate
	ControlUtilQuit

	ControlServerRowBase ControlID = 1000
)

// KeyCode represents a platform-independent keyboard input event.
type KeyCode uint8

const (
	KeyNone KeyCode = iota
	KeyEscape
	KeyTab
	KeyShiftTab
	KeyLeft
	KeyRight
	KeyUp
	KeyDown
	KeyHome
	KeyEnd
	KeyPageUp
	KeyPageDown
	KeyEnter
	KeySpace
	Key1
	Key2
	Key3
)

// EventItem represents a single recent activity log entry.
type EventItem struct {
	At      time.Time
	Level   string
	Message string
}

// ServerItem represents a single candidate or active Spotify IP row.
type ServerItem struct {
	IP        string
	Passed    int
	Total     int
	PingMs    int
	Working   bool
	HasCovers bool
	Active    bool
}

// Snapshot holds the complete read-only view model rendered by the flyout.
type Snapshot struct {
	State                string
	StatusText           string
	ActiveIP             string
	DomainCount          int
	HasCovers            bool
	CoverFallbackIP      string
	LastPingMs           int
	PingHistory          []int
	NextCheckAt          time.Time
	Failures             int
	FailThreshold        int
	WatchdogEnabled      bool
	ManualPaused         bool
	AutoRestartSpotify   bool
	NotificationsEnabled bool
	AutoUpdateCheck      bool
	IsAdmin              bool
	HasPending           bool
	PendingIP            string
	PendingPassed        int
	PendingTotal         int
	PendingPingMs        int
	QuickCheckState      string
	QuickCheckPingMs     int
	QuickCheckSeq        uint64
	AutostartInstalled   bool
	LatestReleaseTag     string
	LatestReleaseURL     string
	UpdateState          string
	UpdateProgress       int
	UpdateError          string
	Version              string
	Lang                 string
	Events               []EventItem
	Servers              []ServerItem
}

// Callbacks wires flyout user actions back to the host tray/watchdog layer.
type Callbacks struct {
	Snapshot            func() Snapshot
	OnShown             func()
	OnServersShown      func()
	ScanNow             func()
	ScanOnly            func()
	LightCheck          func()
	ApplyPending        func()
	PickIP              func(ip string)
	ToggleWatchdog      func()
	TogglePause         func()
	ToggleAutoRestart   func()
	ToggleNotifications func()
	ToggleAutoUpdate    func()
	RestartSpotify      func()
	RemoveHosts         func()
	RestoreHosts        func()
	ToggleAutostart     func()
	ToggleLanguage      func()
	Elevate             func()
	CheckUpdate         func()
	InstallUpdate       func()
	OpenDataDir         func()
	OpenLog             func()
	Confirm             func(title, msg string) bool
	Quit                func()
	Hide                func()
}

// State owns mutable flyout interaction, navigation, scroll, and animation state.
type State struct {
	ActiveTab     Tab
	Hovered       ControlID
	Pressed       ControlID
	Focused       ControlID
	FocusVisible  bool
	ScrollY       float32
	TargetScrollY float32
	Anim          *AnimState
	Snap          Snapshot
	CB            Callbacks

	isClosed         func() bool
	synced           bool
	prevState        string
	prevWorkingCount int
	workingCount     int
	prevQuickSeq     uint64

	cachedLayout  Layout
	layoutValid   bool
	layoutTab     Tab
	layoutScrollY float32
}

// isUpdateBusy reports whether an update lifecycle state is actively running.
func isUpdateBusy(state string) bool {
	return state == "checking" || state == "downloading" || state == "verifying" || state == "installing" || state == "restarting"
}

// HasUpdateBanner reports whether Overview should show the update card.
func HasUpdateBanner(snap Snapshot) bool {
	return snap.LatestReleaseTag != "" || snap.UpdateState != ""
}

// NewState creates a flyout State initialized to TabOverview.
func NewState(cb Callbacks) *State {
	s := &State{
		ActiveTab: TabOverview,
		Anim:      NewAnimState(),
		CB:        cb,
	}
	lay := s.Layout()
	s.Anim.SetTabTarget(lay.TabIndicatorX, lay.TabIndicatorW, 0, true)
	return s
}

// Layout returns the cached logical geometry for the active state, recomputing
// into the internal buffer only when snapshot, tab, or scroll position changed.
func (s *State) Layout() Layout {
	scrollY := float32(s.Anim.ScrollY.Current)
	if !s.layoutValid || s.layoutTab != s.ActiveTab || s.layoutScrollY != scrollY {
		computeLayoutInto(&s.cachedLayout, s.Snap, s.ActiveTab, scrollY)
		s.layoutValid = true
		s.layoutTab = s.ActiveTab
		s.layoutScrollY = scrollY
	}
	return s.cachedLayout
}

func (s *State) invalidateLayout() {
	s.layoutValid = false
}

// SetReducedMotion updates live reduced-motion preference.
func (s *State) SetReducedMotion(reduced bool) {
	s.Anim.ReducedMotion = reduced
}

// ResetInteraction clears transient hover, press, and focus-visible state (e.g. on hide).
func (s *State) ResetInteraction() {
	s.Hovered = ControlNone
	s.Pressed = ControlNone
	s.Focused = ControlNone
	s.FocusVisible = false
	s.Anim.clearControlTweens()
	s.Anim.SetFocusVisible(false, true)
}

func countWorkingServers(snap Snapshot) int {
	n := 0
	for _, srv := range snap.Servers {
		if srv.Working {
			n++
		}
	}
	return n
}

func workingServerAt(snap Snapshot, idx int) (ServerItem, bool) {
	if idx < 0 {
		return ServerItem{}, false
	}
	n := 0
	for _, srv := range snap.Servers {
		if !srv.Working {
			continue
		}
		if n == idx {
			return srv, true
		}
		n++
	}
	return ServerItem{}, false
}

func maxScrollY(snap Snapshot, tab Tab) float32 {
	if tab != TabServers {
		return 0
	}
	totalH := float32(countWorkingServers(snap)) * ServerRowHeight
	if totalH > ServerListHeight {
		return totalH - ServerListHeight
	}
	return 0
}

// WorkingServers returns only servers marked Working in snap.
func WorkingServers(snap Snapshot) []ServerItem {
	out := make([]ServerItem, 0, len(snap.Servers))
	for _, srv := range snap.Servers {
		if srv.Working {
			out = append(out, srv)
		}
	}
	return out
}

// SyncSnapshot applies a new snapshot and drives motion/state transitions.
func (s *State) SyncSnapshot(snap Snapshot) {
	immediate := !s.synced
	s.Snap = snap
	s.syncCTAPhase(snap.State)
	s.syncQuickPhase(snap, immediate)
	s.syncSwitches(snap, immediate)
	s.Anim.SetPending(snap.HasPending, immediate)
	s.Anim.SetUpdateProgress(snap.UpdateProgress, immediate)

	wc := countWorkingServers(snap)
	if !immediate && s.prevWorkingCount == 0 && wc > 0 {
		s.Anim.TriggerRowStagger(wc)
	}
	s.prevWorkingCount = wc
	s.workingCount = wc
	s.prevState = snap.State
	s.synced = true
	s.invalidateLayout()

	maxScroll := maxScrollY(snap, s.ActiveTab)
	if s.TargetScrollY > maxScroll {
		s.TargetScrollY = maxScroll
		s.Anim.SetScrollTarget(s.TargetScrollY, immediate)
	}
	s.ScrollY = float32(s.Anim.ScrollY.Current)
	s.clampFocusedControl()
}

func (s *State) clampFocusedControl() {
	if s.Focused == ControlNone {
		return
	}
	list := s.FocusableControls()
	if indexOfControl(list, s.Focused) >= 0 {
		return
	}
	if s.ActiveTab == TabServers && s.Focused >= ControlServerRowBase {
		n := s.workingCount
		if n > 0 {
			s.Focused = ControlServerRowBase + ControlID(n-1)
			return
		}
	}
	s.Focused = ControlNone
	s.FocusVisible = false
	s.Anim.SetFocusVisible(false, true)
}

func (s *State) syncCTAPhase(state string) {
	if state == "scanning" {
		s.Anim.SetCTAPhase(CTALoading)
		return
	}
	if s.prevState == "scanning" {
		if state == "error" || state == "offline" {
			s.Anim.SetCTAPhase(CTAError)
		} else {
			s.Anim.SetCTAPhase(CTASuccess)
		}
	}
}

func (s *State) syncQuickPhase(snap Snapshot, immediate bool) {
	switch snap.QuickCheckState {
	case "checking":
		s.Anim.SetQuickPhase(QuickChecking)
	case "ok":
		if !immediate && (snap.QuickCheckSeq != s.prevQuickSeq || s.Anim.QuickPhase == QuickChecking) {
			s.restartQuickPhase(QuickOK)
		}
	case "fail":
		if !immediate && (snap.QuickCheckSeq != s.prevQuickSeq || s.Anim.QuickPhase == QuickChecking) {
			s.restartQuickPhase(QuickFail)
		}
	default:
		if s.Anim.QuickPhase == QuickChecking {
			s.Anim.SetQuickPhase(QuickIdle)
		}
	}
	s.prevQuickSeq = snap.QuickCheckSeq
}

func (s *State) restartQuickPhase(phase QuickPhase) {
	if s.Anim.QuickPhase == phase {
		s.Anim.QuickElapsed = 0
		return
	}
	s.Anim.SetQuickPhase(phase)
}

func (s *State) syncSwitches(snap Snapshot, immediate bool) {
	s.Anim.SetSwitchTarget(0, snap.WatchdogEnabled, immediate)
	s.Anim.SetSwitchTarget(1, snap.ManualPaused, immediate)
	s.Anim.SetSwitchTarget(2, snap.AutoRestartSpotify, immediate)
	s.Anim.SetSwitchTarget(3, snap.NotificationsEnabled, immediate)
	s.Anim.SetSwitchTarget(4, snap.AutostartInstalled, immediate)
	s.Anim.SetSwitchTarget(5, snap.AutoUpdateCheck, immediate)
}

// SetTab switches the active tab with interruptible indicator and slide motion.
func (s *State) SetTab(tab Tab) {
	if tab > TabSettings {
		tab = TabOverview
	}
	if tab == s.ActiveTab {
		return
	}
	dir := 1
	if tab < s.ActiveTab {
		dir = -1
	}
	if s.Hovered != ControlNone {
		s.Anim.SetHovered(s.Hovered, ControlNone)
		s.Hovered = ControlNone
	}
	if s.Pressed != ControlNone {
		s.Anim.SetPressed(s.Pressed, ControlNone)
		s.Pressed = ControlNone
	}
	s.ActiveTab = tab
	s.invalidateLayout()
	lay := s.Layout()
	s.Anim.SetTabTarget(lay.TabIndicatorX, lay.TabIndicatorW, dir, false)
	if s.FocusVisible {
		s.Focused = tabControlID(tab)
	} else {
		s.Focused = ControlNone
	}
	if s.TargetScrollY > lay.MaxScrollY {
		s.TargetScrollY = lay.MaxScrollY
		s.Anim.SetScrollTarget(s.TargetScrollY, true)
		s.invalidateLayout()
	}
	s.ScrollY = float32(s.Anim.ScrollY.Current)
}

func tabControlID(tab Tab) ControlID {
	switch tab {
	case TabServers:
		return ControlTabServers
	case TabSettings:
		return ControlTabSettings
	default:
		return ControlTabOverview
	}
}

// FormatNextCheck returns the localized countdown string for NextCheckAt.
func (s *State) FormatNextCheck(now time.Time) string {
	if s.Snap.ManualPaused {
		return i18n.T("flyout.hero.next_paused")
	}
	if s.Snap.NextCheckAt.IsZero() {
		return ""
	}
	rem := s.Snap.NextCheckAt.Sub(now)
	if rem <= 0 {
		return i18n.T("flyout.hero.next_now")
	}
	secs := int(math.Ceil(rem.Seconds()))
	if secs < 60 {
		return i18n.Tf("flyout.hero.next_sec", secs)
	}
	mins := secs / 60
	rest := secs % 60
	if rest == 0 {
		return i18n.Tf("flyout.hero.next_min", mins)
	}
	return i18n.Tf("flyout.hero.next_min_sec", mins, rest)
}

// NextCountdownDelay returns the delay until the next 1-second boundary for the
// Overview countdown clock, or (0, false) when the countdown timer should stop.
func (s *State) NextCountdownDelay(now time.Time) (time.Duration, bool) {
	if s.ActiveTab != TabOverview || s.Snap.ManualPaused || s.Snap.NextCheckAt.IsZero() {
		return 0, false
	}
	if s.Snap.Failures > 0 && s.Snap.FailThreshold > 0 {
		return 0, false
	}
	rem := s.Snap.NextCheckAt.Sub(now)
	if rem <= 0 {
		return 0, false
	}
	d := rem % time.Second
	if d == 0 {
		d = time.Second
	}
	d += 20 * time.Millisecond
	if d < 50*time.Millisecond {
		d = 50 * time.Millisecond
	} else if d > 1050*time.Millisecond {
		d = 1050 * time.Millisecond
	}
	return d, true
}
