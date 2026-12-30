package flyout

import (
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
	ScanNow             func()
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

	synced           bool
	prevState        string
	prevWorkingCount int
	prevQuickSeq     uint64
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

// Layout computes the current frame's logical geometry for the active state.
func (s *State) Layout() Layout {
	return ComputeLayout(s.Snap, s.ActiveTab, float32(s.Anim.ScrollY.Current))
}

// SetReducedMotion updates live reduced-motion preference.
func (s *State) SetReducedMotion(reduced bool) {
	s.Anim.ReducedMotion = reduced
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

	working := WorkingServers(snap)
	if !immediate && s.prevWorkingCount == 0 && len(working) > 0 {
		s.Anim.TriggerRowStagger(len(working))
	}
	s.prevWorkingCount = len(working)
	s.prevState = snap.State
	s.synced = true

	maxScroll := ComputeLayout(snap, s.ActiveTab, s.TargetScrollY).MaxScrollY
	if s.TargetScrollY > maxScroll {
		s.TargetScrollY = maxScroll
		s.Anim.SetScrollTarget(s.TargetScrollY, immediate)
	}
	s.ScrollY = float32(s.Anim.ScrollY.Current)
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
	s.ActiveTab = tab
	lay := ComputeLayout(s.Snap, s.ActiveTab, s.TargetScrollY)
	s.Anim.SetTabTarget(lay.TabIndicatorX, lay.TabIndicatorW, dir, false)
	if s.FocusVisible {
		s.Focused = tabControlID(tab)
	}
	if s.TargetScrollY > lay.MaxScrollY {
		s.TargetScrollY = lay.MaxScrollY
		s.Anim.SetScrollTarget(s.TargetScrollY, true)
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

// HandleKey processes keyboard navigation and activation per WCAG 2.2 AA.
func (s *State) HandleKey(key KeyCode) bool {
	if key == KeyNone {
		return false
	}
	switch key {
	case KeyEscape:
		if s.CB.Hide != nil {
			s.CB.Hide()
		}
		return true
	case Key1:
		s.SetTab(TabOverview)
		return true
	case Key2:
		s.SetTab(TabServers)
		return true
	case Key3:
		s.SetTab(TabSettings)
		return true
	}
	s.enableFocusVisible()
	switch key {
	case KeyTab:
		s.moveFocusCyclic(1)
	case KeyShiftTab:
		s.moveFocusCyclic(-1)
	case KeyLeft:
		s.moveHorizontal(-1)
	case KeyRight:
		s.moveHorizontal(1)
	case KeyUp:
		s.moveVertical(-1)
	case KeyDown:
		s.moveVertical(1)
	case KeyHome:
		s.moveBoundary(false)
	case KeyEnd:
		s.moveBoundary(true)
	case KeyPageUp:
		s.movePage(-1)
	case KeyPageDown:
		s.movePage(1)
	case KeyEnter, KeySpace:
		s.activateControl(s.Focused)
	default:
		return false
	}
	s.ensureFocusedServerVisible()
	return true
}

func (s *State) enableFocusVisible() {
	if !s.FocusVisible {
		s.FocusVisible = true
		s.Anim.SetFocusVisible(true, false)
	}
}

// FocusableControls returns the ordered cyclic Tab focus list for the active tab.
func (s *State) FocusableControls() []ControlID {
	ids := []ControlID{
		ControlVersionPill, ControlLangPill, ControlClose,
		ControlTabOverview, ControlTabServers, ControlTabSettings,
	}
	switch s.ActiveTab {
	case TabOverview:
		if HasUpdateBanner(s.Snap) {
			ids = append(ids, ControlUpdateApply)
		}
		if s.Snap.HasPending {
			ids = append(ids, ControlPendingApply)
		}
		ids = append(ids, ControlPrimaryCTA, ControlQuickCheck, ControlRestartSpotify, ControlOpenLog)
	case TabServers:
		working := WorkingServers(s.Snap)
		if len(working) == 0 {
			ids = append(ids, ControlServersEmptyCTA)
		} else {
			for i := range working {
				ids = append(ids, ControlServerRowBase+ControlID(i))
			}
		}
	case TabSettings:
		ids = append(ids,
			ControlToggleWatchdog, ControlTogglePause, ControlToggleAutoRestart,
			ControlToggleNotifications, ControlToggleAutostart, ControlToggleAutoUpdate,
			ControlRemoveHosts, ControlRestoreHosts,
		)
		if !s.Snap.IsAdmin {
			ids = append(ids, ControlElevate)
		}
		ids = append(ids, ControlUtilFolder, ControlUtilLog, ControlUtilUpdate, ControlUtilQuit)
	}
	return ids
}

func indexOfControl(list []ControlID, target ControlID) int {
	for i, id := range list {
		if id == target {
			return i
		}
	}
	return -1
}

func (s *State) moveFocusCyclic(delta int) {
	list := s.FocusableControls()
	if len(list) == 0 {
		return
	}
	idx := indexOfControl(list, s.Focused)
	if idx < 0 {
		if delta >= 0 {
			s.Focused = list[0]
		} else {
			s.Focused = list[len(list)-1]
		}
		return
	}
	next := (idx + delta) % len(list)
	if next < 0 {
		next += len(list)
	}
	s.Focused = list[next]
}

func (s *State) moveHorizontal(delta int) {
	switch s.Focused {
	case ControlTabOverview, ControlTabServers, ControlTabSettings:
		next := (int(s.ActiveTab) + delta + 3) % 3
		s.SetTab(Tab(next))
		return
	}
	groups := [][]ControlID{
		{ControlVersionPill, ControlLangPill, ControlClose},
		{ControlQuickCheck, ControlRestartSpotify},
		{ControlRemoveHosts, ControlRestoreHosts},
		{ControlUtilFolder, ControlUtilLog, ControlUtilUpdate, ControlUtilQuit},
	}
	for _, g := range groups {
		if idx := indexOfControl(g, s.Focused); idx >= 0 {
			next := (idx + delta + len(g)) % len(g)
			s.Focused = g[next]
			return
		}
	}
	s.moveFocusCyclic(delta)
}

func (s *State) moveVertical(delta int) {
	if s.ActiveTab == TabServers && s.Focused >= ControlServerRowBase {
		n := len(WorkingServers(s.Snap))
		if n == 0 {
			return
		}
		idx := int(s.Focused-ControlServerRowBase) + delta
		if idx < 0 {
			idx = 0
		} else if idx >= n {
			idx = n - 1
		}
		s.Focused = ControlServerRowBase + ControlID(idx)
		return
	}
	s.moveFocusCyclic(delta)
}

func (s *State) moveBoundary(end bool) {
	if s.ActiveTab == TabServers {
		n := len(WorkingServers(s.Snap))
		if n > 0 {
			if end {
				s.Focused = ControlServerRowBase + ControlID(n-1)
			} else {
				s.Focused = ControlServerRowBase
			}
			return
		}
	}
	list := s.FocusableControls()
	if len(list) == 0 {
		return
	}
	if end {
		s.Focused = list[len(list)-1]
	} else {
		s.Focused = list[0]
	}
}

func (s *State) movePage(dir int) {
	if s.ActiveTab == TabServers && s.Focused >= ControlServerRowBase {
		s.moveVertical(dir * ServerMaxNoScroll)
		return
	}
	s.moveBoundary(dir > 0)
}

func (s *State) ensureFocusedServerVisible() {
	if s.ActiveTab != TabServers || s.Focused < ControlServerRowBase {
		return
	}
	idx := int(s.Focused - ControlServerRowBase)
	rowTop := float32(idx) * ServerRowHeight
	rowBottom := rowTop + ServerRowPillHeight
	maxScroll := ComputeLayout(s.Snap, s.ActiveTab, s.TargetScrollY).MaxScrollY
	target := s.TargetScrollY
	if rowTop < target {
		target = rowTop
	} else if rowBottom > target+ServerListHeight {
		target = rowBottom - ServerListHeight
	}
	s.setScrollTargetClamped(target, maxScroll)
}

// HandleWheel scrolls the Servers tracklist smoothly.
// Positive deltaNotches scrolls up; negative scrolls down.
func (s *State) HandleWheel(deltaNotches int) {
	if s.ActiveTab != TabServers || deltaNotches == 0 {
		return
	}
	maxScroll := ComputeLayout(s.Snap, s.ActiveTab, s.TargetScrollY).MaxScrollY
	target := s.TargetScrollY - float32(deltaNotches)*WheelScrollStep
	s.setScrollTargetClamped(target, maxScroll)
}

func (s *State) setScrollTargetClamped(target, maxScroll float32) {
	if target < 0 {
		target = 0
	}
	if target > maxScroll {
		target = maxScroll
	}
	s.TargetScrollY = target
	s.Anim.SetScrollTarget(target, false)
	s.ScrollY = float32(s.Anim.ScrollY.Current)
}

// HandleMouseMove updates hovered state in logical coordinates derived from scale.
func (s *State) HandleMouseMove(x, y float32, scale float64) bool {
	lx, ly := unscalePoint(x, y, scale)
	prev := s.Hovered
	if ht, ok := s.Layout().HitTest(lx, ly); ok {
		s.Hovered = ht.ID
	} else {
		s.Hovered = ControlNone
	}
	if s.Hovered != prev {
		s.Anim.SetHovered(prev, s.Hovered)
		return true
	}
	return false
}

// HandleMouseDown clears focus-visible ring and captures the pressed control.
func (s *State) HandleMouseDown(x, y float32, scale float64) bool {
	lx, ly := unscalePoint(x, y, scale)
	if s.FocusVisible {
		s.FocusVisible = false
		s.Anim.SetFocusVisible(false, true)
	}
	prev := s.Pressed
	if ht, ok := s.Layout().HitTest(lx, ly); ok {
		s.Pressed = ht.ID
	} else {
		s.Pressed = ControlNone
	}
	if s.Pressed != prev {
		s.Anim.SetPressed(prev, s.Pressed)
		return true
	}
	return false
}

// HandleMouseUp releases pressed state and activates the control when released over it.
func (s *State) HandleMouseUp(x, y float32, scale float64) bool {
	lx, ly := unscalePoint(x, y, scale)
	pressed := s.Pressed
	s.Pressed = ControlNone
	if pressed != ControlNone {
		s.Anim.SetPressed(pressed, ControlNone)
	}
	if pressed == ControlNone {
		return false
	}
	if ht, ok := s.Layout().HitTest(lx, ly); ok && ht.ID == pressed {
		s.activateControl(ht.ID)
		return true
	}
	return false
}

// ClearPressed releases any active pressed control state (e.g. on WM_CAPTURECHANGED).
func (s *State) ClearPressed() bool {
	if s.Pressed == ControlNone {
		return false
	}
	prev := s.Pressed
	s.Pressed = ControlNone
	s.Anim.SetPressed(prev, ControlNone)
	return true
}

func unscalePoint(x, y float32, scale float64) (float32, float32) {
	if scale <= 0 {
		scale = 1
	}
	return float32(float64(x) / scale), float32(float64(y) / scale)
}

func (s *State) activateControl(id ControlID) {
	if id >= ControlServerRowBase {
		s.activateServerRow(int(id - ControlServerRowBase))
		return
	}
	if s.activateHeaderOrTab(id) {
		return
	}
	if s.activateOverview(id) {
		return
	}
	s.activateSettingsOrUtil(id)
}

func (s *State) activateServerRow(idx int) {
	working := WorkingServers(s.Snap)
	if idx >= 0 && idx < len(working) && s.CB.PickIP != nil {
		s.CB.PickIP(working[idx].IP)
	}
}

func (s *State) activateHeaderOrTab(id ControlID) bool {
	switch id {
	case ControlVersionPill, ControlUtilUpdate:
		s.activateUpdateAction()
	case ControlLangPill:
		callIf(s.CB.ToggleLanguage)
		if s.CB.Snapshot != nil {
			s.SyncSnapshot(s.CB.Snapshot())
		}
	case ControlClose:
		callIf(s.CB.Hide)
	case ControlTabOverview:
		s.SetTab(TabOverview)
	case ControlTabServers:
		s.SetTab(TabServers)
	case ControlTabSettings:
		s.SetTab(TabSettings)
	default:
		return false
	}
	return true
}

func (s *State) activateUpdateAction() {
	if s.Snap.LatestReleaseTag != "" && s.CB.InstallUpdate != nil {
		s.CB.InstallUpdate()
		return
	}
	callIf(s.CB.CheckUpdate)
}

func (s *State) activateOverview(id ControlID) bool {
	switch id {
	case ControlUpdateApply:
		s.activateUpdateAction()
	case ControlPendingApply:
		callIf(s.CB.ApplyPending)
	case ControlPrimaryCTA, ControlServersEmptyCTA:
		if s.Snap.State != "scanning" {
			callIf(s.CB.ScanNow)
		}
	case ControlQuickCheck:
		callIf(s.CB.LightCheck)
	case ControlRestartSpotify:
		callIf(s.CB.RestartSpotify)
	case ControlOpenLog, ControlUtilLog:
		callIf(s.CB.OpenLog)
	default:
		return false
	}
	return true
}

func (s *State) activateSettingsOrUtil(id ControlID) {
	switch id {
	case ControlToggleWatchdog:
		callIf(s.CB.ToggleWatchdog)
	case ControlTogglePause:
		callIf(s.CB.TogglePause)
	case ControlToggleAutoRestart:
		callIf(s.CB.ToggleAutoRestart)
	case ControlToggleNotifications:
		callIf(s.CB.ToggleNotifications)
	case ControlToggleAutostart:
		callIf(s.CB.ToggleAutostart)
	case ControlToggleAutoUpdate:
		callIf(s.CB.ToggleAutoUpdate)
	case ControlRemoveHosts:
		s.confirmAndRun(i18n.T("tray.confirm_remove_title"), i18n.T("tray.confirm_remove_msg"), s.CB.RemoveHosts)
	case ControlRestoreHosts:
		s.confirmAndRun(i18n.T("tray.confirm_restore_title"), i18n.T("tray.confirm_restore_msg"), s.CB.RestoreHosts)
	case ControlElevate:
		if !s.Snap.IsAdmin {
			callIf(s.CB.Elevate)
		}
	case ControlUtilFolder:
		callIf(s.CB.OpenDataDir)
	case ControlUtilQuit:
		callIf(s.CB.Quit)
	}
}

func (s *State) confirmAndRun(title, msg string, fn func()) {
	if fn == nil {
		return
	}
	if s.CB.Confirm != nil && !s.CB.Confirm(title, msg) {
		return
	}
	fn()
}

func callIf(fn func()) {
	if fn != nil {
		fn()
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
	secs := int(rem.Round(time.Second).Seconds())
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
