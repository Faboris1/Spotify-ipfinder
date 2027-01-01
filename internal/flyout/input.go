package flyout

import (
	"math"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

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
	case KeyEnter, KeySpace:
		if s.Focused == ControlNone {
			return false
		}
	}
	s.enableFocusVisible()
	if !s.dispatchNavKey(key) {
		return false
	}
	s.ensureFocusedServerVisible()
	return true
}

func (s *State) dispatchNavKey(key KeyCode) bool {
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
			ids = append(ids, ControlServersRescan)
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

// HandleWheel scrolls the Servers tracklist smoothly and reports whether
// TargetScrollY changed. Positive deltaNotches scrolls up; negative scrolls down.
func (s *State) HandleWheel(deltaNotches int) bool {
	if s.ActiveTab != TabServers || deltaNotches == 0 {
		return false
	}
	prev := s.TargetScrollY
	maxScroll := ComputeLayout(s.Snap, s.ActiveTab, s.TargetScrollY).MaxScrollY
	target := s.TargetScrollY - float32(deltaNotches)*WheelScrollStep
	s.setScrollTargetClamped(target, maxScroll)
	return math.Abs(float64(s.TargetScrollY-prev)) > 0.01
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
	focusChanged := false
	if s.FocusVisible {
		s.FocusVisible = false
		s.Focused = ControlNone
		s.Anim.SetFocusVisible(false, true)
		focusChanged = true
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
	return focusChanged
}

// HandleMouseUp releases pressed state and activates the control when released over it.
// Returns true whenever a pressed control was released so its spring-back animates.
func (s *State) HandleMouseUp(x, y float32, scale float64) bool {
	lx, ly := unscalePoint(x, y, scale)
	pressed := s.Pressed
	s.Pressed = ControlNone
	if pressed == ControlNone {
		return false
	}
	s.Anim.SetPressed(pressed, ControlNone)
	if ht, ok := s.Layout().HitTest(lx, ly); ok && ht.ID == pressed {
		s.activateControl(ht.ID)
	}
	return true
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
	if isUpdateBusyState(s.Snap.UpdateState) {
		return
	}
	if s.Snap.LatestReleaseTag != "" && s.CB.InstallUpdate != nil {
		s.CB.InstallUpdate()
		return
	}
	callIf(s.CB.CheckUpdate)
}

func isUpdateBusyState(state string) bool {
	return state == "checking" || state == "downloading" || state == "verifying" || state == "installing" || state == "restarting"
}

func (s *State) activateOverview(id ControlID) bool {
	switch id {
	case ControlUpdateApply:
		s.activateUpdateAction()
	case ControlPendingApply:
		callIf(s.CB.ApplyPending)
	case ControlPrimaryCTA:
		if s.Snap.State != "scanning" {
			callIf(s.CB.ScanNow)
		}
	case ControlServersEmptyCTA, ControlServersRescan:
		s.activateServersScan()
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

func (s *State) activateServersScan() {
	if s.Snap.State == "scanning" {
		return
	}
	if s.CB.ScanOnly != nil {
		s.CB.ScanOnly()
		return
	}
	callIf(s.CB.ScanNow)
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
	if s.isClosed != nil && s.isClosed() {
		return
	}
	fn()
}

func callIf(fn func()) {
	if fn != nil {
		fn()
	}
}
