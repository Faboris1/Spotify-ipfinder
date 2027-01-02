package flyout

import "math"

// controlTween pairs a ControlID with an inline value Tween (zero heap allocs).
type controlTween struct {
	id ControlID
	tw Tween
}

// AnimState holds all flyout animation tracks and enforces zero-idle timers.
type AnimState struct {
	ReducedMotion bool

	Visible  bool
	Hiding   bool
	hideDone bool
	EnterDY  float64
	WinAlpha Tween
	WinDY    Tween

	TabIndX   Tween
	TabIndW   Tween
	TabFade   Tween
	TabSlideX Tween

	SwitchPos [SettingsToggleCount]Tween

	hoverTweens []controlTween
	pressTweens []controlTween

	PendingAlpha Tween
	ScrollY      Tween

	StaggerActive  bool
	StaggerElapsed float64
	StaggerCount   int

	FocusAlpha Tween

	CTAPhase    CTAPhase
	CTAElapsed  float64
	CTAScale    Tween
	CTAErrorMix Tween

	QuickPhase     QuickPhase
	QuickElapsed   float64
	QuickPulseTime float64
	QuickMix       Tween

	UpdateProgressTween Tween

	EQTime float64
}

// NewAnimState constructs an initialized AnimState in its resting state.
func NewAnimState() *AnimState {
	a := &AnimState{
		WinAlpha:            NewTween(0),
		WinDY:               NewTween(0),
		TabIndX:             NewTween(float64(OuterMargin)),
		TabIndW:             NewTween(float64(TabIndicatorMinW)),
		TabFade:             NewTween(1),
		TabSlideX:           NewTween(0),
		hoverTweens:         make([]controlTween, 0, 4),
		pressTweens:         make([]controlTween, 0, 4),
		CTAScale:            NewTween(1),
		CTAErrorMix:         NewTween(0),
		QuickMix:            NewTween(0),
		UpdateProgressTween: NewTween(0),
		FocusAlpha:          NewTween(0),
	}
	for i := range a.SwitchPos {
		a.SwitchPos[i] = NewTween(0)
	}
	return a
}

func (a *AnimState) clearControlTweens() {
	a.hoverTweens = a.hoverTweens[:0]
	a.pressTweens = a.pressTweens[:0]
}

// StartShow begins the flyout enter transition toward the taskbar edge.
func (a *AnimState) StartShow(enterDY float32) {
	wasVisible := a.Visible
	a.Visible = true
	a.Hiding = false
	a.hideDone = false
	a.EnterDY = float64(enterDY)
	if a.ReducedMotion {
		a.WinAlpha.Snap(255)
		a.WinDY.Snap(0)
		return
	}
	if !wasVisible {
		a.WinAlpha.Snap(0)
		a.WinDY.Snap(float64(enterDY))
	}
	a.WinAlpha.Retarget(255, ShowDur, EaseOutCubicKind)
	a.WinDY.Retarget(0, ShowDur, EaseOutCubicKind)
}

// StartHide begins the flyout exit transition (120ms EaseInCubic).
func (a *AnimState) StartHide() {
	if a.ReducedMotion {
		a.Visible = false
		a.Hiding = false
		a.hideDone = true
		a.WinAlpha.Snap(0)
		a.WinDY.Snap(0)
		return
	}
	a.Hiding = true
	a.hideDone = false
	exitDY := 6.0
	if a.EnterDY < 0 {
		exitDY = -6.0
	}
	a.WinAlpha.Retarget(0, HideDur, EaseInCubicKind)
	a.WinDY.Retarget(exitDY, HideDur, EaseInCubicKind)
}

// HideDone reports whether the most recent hide transition has completed.
func (a *AnimState) HideDone() bool {
	return a.hideDone
}

// ClearHideDone resets the one-shot hide completion flag after hiding finishes.
func (a *AnimState) ClearHideDone() {
	a.hideDone = false
}

// ExpireTransient snaps away transient feedback states while the window is hidden
// so stale confirmations or staggers do not replay on the next Show.
func (a *AnimState) ExpireTransient() {
	if a.CTAPhase == CTASuccess || a.CTAPhase == CTAError {
		a.CTAPhase = CTAIdle
		a.CTAElapsed = 0
		a.CTAScale.Snap(1)
		a.CTAErrorMix.Snap(0)
	}
	if a.QuickPhase == QuickOK || a.QuickPhase == QuickFail {
		a.QuickPhase = QuickIdle
		a.QuickElapsed = 0
		a.QuickMix.Snap(0)
	}
	a.StaggerActive = false
	a.StaggerElapsed = 0
}

// SetTabTarget retargets the tab underline indicator and content slide/fade.
func (a *AnimState) SetTabTarget(x, w float32, dir int, immediate bool) {
	if immediate || a.ReducedMotion {
		a.TabIndX.Snap(float64(x))
		a.TabIndW.Snap(float64(w))
		a.TabSlideX.Snap(0)
		if !immediate && a.ReducedMotion {
			a.TabFade.Snap(0)
			a.TabFade.Retarget(1, ReducedCrossfadeDur, EaseLinear)
		} else {
			a.TabFade.Snap(1)
		}
		return
	}
	a.TabIndX.Retarget(float64(x), TabIndDur, EaseOutQuartKind)
	a.TabIndW.Retarget(float64(w), TabIndDur, EaseOutQuartKind)
	a.TabFade.Snap(0)
	a.TabFade.Retarget(1, TabContentDur, EaseOutCubicKind)
	if dir != 0 {
		a.TabSlideX.Snap(float64(dir) * 12.0)
		a.TabSlideX.Retarget(0, TabContentDur, EaseOutCubicKind)
	} else {
		a.TabSlideX.Snap(0)
	}
}

// SetSwitchTarget retargets a settings toggle thumb between 0 (off) and 1 (on).
func (a *AnimState) SetSwitchTarget(idx int, on bool, immediate bool) {
	if idx < 0 || idx >= SettingsToggleCount {
		return
	}
	target := 0.0
	if on {
		target = 1.0
	}
	if immediate || a.ReducedMotion {
		a.SwitchPos[idx].Snap(target)
		return
	}
	a.SwitchPos[idx].Retarget(target, SwitchDur, EaseOutCubicKind)
}

// SwitchSquashWidth returns the thumb width (14 -> 16 -> 14px) during motion.
func (a *AnimState) SwitchSquashWidth(idx int) float64 {
	if idx < 0 || idx >= SettingsToggleCount || a.ReducedMotion {
		return float64(SwitchThumbSize)
	}
	if !a.SwitchPos[idx].Active {
		return float64(SwitchThumbSize)
	}
	return float64(SwitchThumbSize) + 2.0*math.Sin(math.Pi*a.SwitchPos[idx].Progress())
}

// SetHovered transitions hover blend from prev to next.
func (a *AnimState) SetHovered(prev, next ControlID) {
	if prev == next {
		return
	}
	if prev != ControlNone {
		a.hoverTweens = a.retargetControlTween(a.hoverTweens, prev, 0, HoverExitDur)
	}
	if next != ControlNone {
		a.hoverTweens = a.retargetControlTween(a.hoverTweens, next, 1, HoverEnterDur)
	}
}

// SetPressed transitions press scale from prev to next.
func (a *AnimState) SetPressed(prev, next ControlID) {
	if prev == next {
		return
	}
	if prev != ControlNone {
		a.pressTweens = a.retargetControlTween(a.pressTweens, prev, 0, PressUpDur)
	}
	if next != ControlNone {
		a.pressTweens = a.retargetControlTween(a.pressTweens, next, 1, PressDownDur)
	}
}

func findControlTween(list []controlTween, id ControlID) int {
	for i := range list {
		if list[i].id == id {
			return i
		}
	}
	return -1
}

func removeControlTween(list []controlTween, idx int) []controlTween {
	last := len(list) - 1
	list[idx] = list[last]
	return list[:last]
}

func (a *AnimState) retargetControlTween(list []controlTween, id ControlID, target, dur float64) []controlTween {
	idx := findControlTween(list, id)
	if a.ReducedMotion {
		if target == 0 {
			if idx >= 0 {
				return removeControlTween(list, idx)
			}
			return list
		}
		if idx < 0 {
			return append(list, controlTween{id: id, tw: NewTween(target)})
		}
		list[idx].tw.Snap(target)
		return list
	}
	if idx < 0 {
		if target == 0 {
			return list
		}
		list = append(list, controlTween{id: id})
		idx = len(list) - 1
	}
	list[idx].tw.Retarget(target, dur, EaseOutCubicKind)
	return list
}

func (a *AnimState) snapHover(id ControlID, val float64) {
	a.hoverTweens = setSnappedControlTween(a.hoverTweens, id, val)
}

func (a *AnimState) snapPress(id ControlID, val float64) {
	a.pressTweens = setSnappedControlTween(a.pressTweens, id, val)
}

func setSnappedControlTween(list []controlTween, id ControlID, val float64) []controlTween {
	idx := findControlTween(list, id)
	if val == 0 {
		if idx >= 0 {
			return removeControlTween(list, idx)
		}
		return list
	}
	if idx < 0 {
		return append(list, controlTween{id: id, tw: NewTween(val)})
	}
	list[idx].tw.Snap(val)
	return list
}

// HoverAlpha returns the blended hover opacity in [0, 1] for id.
func (a *AnimState) HoverAlpha(id ControlID) float64 {
	if idx := findControlTween(a.hoverTweens, id); idx >= 0 {
		return a.hoverTweens[idx].tw.Current
	}
	return 0
}

// PressScale returns the press scale factor (1.0 -> 0.97) for id.
func (a *AnimState) PressScale(id ControlID) float64 {
	if a.ReducedMotion {
		return 1.0
	}
	if idx := findControlTween(a.pressTweens, id); idx >= 0 {
		return 1.0 - 0.03*a.pressTweens[idx].tw.Current
	}
	return 1.0
}

// SetPending animates the Overview pending banner reveal or snaps it hidden.
func (a *AnimState) SetPending(visible bool, immediate bool) {
	if !visible {
		a.PendingAlpha.Snap(0)
		return
	}
	if immediate || a.ReducedMotion {
		a.PendingAlpha.Snap(1)
		return
	}
	a.PendingAlpha.Retarget(1, PendingShowDur, EaseOutCubicKind)
}

// SetScrollTarget retargets the Servers tracklist vertical scroll offset.
func (a *AnimState) SetScrollTarget(y float32, immediate bool) {
	if immediate || a.ReducedMotion {
		a.ScrollY.Snap(float64(y))
		return
	}
	a.ScrollY.Retarget(float64(y), ScrollDur, EaseOutCubicKind)
}

// TriggerRowStagger starts the first-scan stagger for up to 5 visible rows.
func (a *AnimState) TriggerRowStagger(count int) {
	if a.ReducedMotion || count <= 0 {
		a.StaggerActive = false
		return
	}
	if count > RowStaggerCap {
		count = RowStaggerCap
	}
	a.StaggerActive = true
	a.StaggerElapsed = 0
	a.StaggerCount = count
}

// RowStaggerAlpha returns the stagger alpha in [0, 1] for server row idx.
func (a *AnimState) RowStaggerAlpha(idx int) float64 {
	if !a.StaggerActive || a.ReducedMotion || idx < 0 || idx >= a.StaggerCount {
		return 1.0
	}
	t := Clamp01((a.StaggerElapsed - float64(idx)*RowStaggerStep) / RowStaggerDur)
	return EaseOutCubic(t)
}

// RowStaggerDY returns the stagger vertical offset (+6 -> 0px) for row idx.
func (a *AnimState) RowStaggerDY(idx int) float64 {
	return (1.0 - a.RowStaggerAlpha(idx)) * 6.0
}

// SetFocusVisible animates the keyboard focus ring opacity.
func (a *AnimState) SetFocusVisible(visible bool, immediate bool) {
	target := 0.0
	if visible {
		target = 1.0
	}
	if immediate || a.ReducedMotion {
		a.FocusAlpha.Snap(target)
		return
	}
	a.FocusAlpha.Retarget(target, FocusRingDur, EaseOutCubicKind)
}

// SetUpdateProgress smoothly eases the update progress bar in [0, 1].
func (a *AnimState) SetUpdateProgress(pct int, immediate bool) {
	target := Clamp01(float64(pct) / 100.0)
	if immediate || a.ReducedMotion {
		a.UpdateProgressTween.Snap(target)
		return
	}
	a.UpdateProgressTween.Retarget(target, UpdateProgressDur, EaseOutCubicKind)
}

var (
	primaryEQFreqs = [3]float64{1.35, 1.85, 1.50}
	quickEQFreqs   = [3]float64{1.6, 2.2, 1.8}
	eqPhases       = [3]float64{0, 2.1, 4.2}
)

func eqBarsWithFreqs(t float64, reduced bool, freqs [3]float64) [3]float64 {
	if reduced {
		return [3]float64{0.55, 0.90, 0.65}
	}
	var out [3]float64
	for i := 0; i < 3; i++ {
		s := 0.5 + 0.5*math.Sin(2*math.Pi*freqs[i]*t+eqPhases[i])
		out[i] = 0.28 + 0.72*s
	}
	return out
}

// EQBars returns 3 normalized equalizer bar heights in [0.28, 1.0].
func (a *AnimState) EQBars() [3]float64 {
	return eqBarsWithFreqs(a.EQTime, a.ReducedMotion, primaryEQFreqs)
}
