package flyout

import "math"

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

	HoverTweens map[ControlID]*Tween
	PressTweens map[ControlID]*Tween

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
		HoverTweens:         make(map[ControlID]*Tween),
		PressTweens:         make(map[ControlID]*Tween),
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
		a.retargetMapTween(a.HoverTweens, prev, 0, HoverExitDur)
	}
	if next != ControlNone {
		a.retargetMapTween(a.HoverTweens, next, 1, HoverEnterDur)
	}
}

// SetPressed transitions press scale from prev to next.
func (a *AnimState) SetPressed(prev, next ControlID) {
	if prev == next {
		return
	}
	if prev != ControlNone {
		a.retargetMapTween(a.PressTweens, prev, 0, PressUpDur)
	}
	if next != ControlNone {
		a.retargetMapTween(a.PressTweens, next, 1, PressDownDur)
	}
}

func (a *AnimState) retargetMapTween(m map[ControlID]*Tween, id ControlID, target, dur float64) {
	tw, ok := m[id]
	if !ok {
		tw = &Tween{}
		m[id] = tw
	}
	if a.ReducedMotion {
		tw.Snap(target)
		if target == 0 {
			delete(m, id)
		}
		return
	}
	tw.Retarget(target, dur, EaseOutCubicKind)
}

// HoverAlpha returns the blended hover opacity in [0, 1] for id.
func (a *AnimState) HoverAlpha(id ControlID) float64 {
	if tw, ok := a.HoverTweens[id]; ok {
		return tw.Current
	}
	return 0
}

// PressScale returns the press scale factor (1.0 -> 0.97) for id.
func (a *AnimState) PressScale(id ControlID) float64 {
	if a.ReducedMotion {
		return 1.0
	}
	if tw, ok := a.PressTweens[id]; ok {
		return 1.0 - 0.03*tw.Current
	}
	return 1.0
}

// SetPending animates the Overview pending banner reveal or hide.
func (a *AnimState) SetPending(visible bool, immediate bool) {
	target := 0.0
	dur := PendingHideDur
	ease := EaseInCubicKind
	if visible {
		target = 1.0
		dur = PendingShowDur
		ease = EaseOutCubicKind
	}
	if !visible || immediate || a.ReducedMotion {
		a.PendingAlpha.Snap(target)
		return
	}
	a.PendingAlpha.Retarget(target, dur, ease)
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

// SetCTAPhase transitions the primary CTA state machine.
func (a *AnimState) SetCTAPhase(phase CTAPhase) {
	if a.CTAPhase == phase {
		return
	}
	a.CTAPhase = phase
	a.CTAElapsed = 0
	switch phase {
	case CTALoading:
		if a.ReducedMotion {
			a.CTAErrorMix.Snap(0)
			a.CTAScale.Snap(1)
		} else {
			a.CTAErrorMix.Retarget(0, CTALoadingDur, EaseOutCubicKind)
			a.CTAScale.Retarget(1, CTALoadingDur, EaseOutCubicKind)
		}
	case CTASuccess:
		if a.ReducedMotion {
			a.CTAErrorMix.Snap(0)
			a.CTAScale.Snap(1)
		} else {
			a.CTAErrorMix.Retarget(0, CTALoadingDur, EaseOutCubicKind)
			a.CTAScale.Snap(0.96)
			a.CTAScale.Retarget(1, CTASuccessPopDur, EaseOutBackKind)
		}
	case CTAError:
		a.CTAScale.Snap(1)
		if a.ReducedMotion {
			a.CTAErrorMix.Snap(1)
		} else {
			a.CTAErrorMix.Retarget(1, CTAErrorFlashDur, EaseOutCubicKind)
		}
	default:
		if a.ReducedMotion {
			a.CTAErrorMix.Snap(0)
			a.CTAScale.Snap(1)
		} else {
			a.CTAErrorMix.Retarget(0, CTASettleDur, EaseOutCubicKind)
			a.CTAScale.Retarget(1, CTASettleDur, EaseOutCubicKind)
		}
	}
}

// SetQuickPhase transitions the Quick Check feedback state machine.
func (a *AnimState) SetQuickPhase(phase QuickPhase) {
	if a.QuickPhase == phase {
		return
	}
	a.QuickPhase = phase
	a.QuickElapsed = 0
	switch phase {
	case QuickChecking:
		a.QuickPulseTime = 0
		if a.ReducedMotion {
			a.QuickMix.Snap(0)
		} else {
			a.QuickMix.Retarget(0, CTALoadingDur, EaseOutCubicKind)
		}
	case QuickOK:
		if a.ReducedMotion {
			a.QuickMix.Snap(1)
		} else {
			a.QuickMix.Retarget(1, CTALoadingDur, EaseOutCubicKind)
		}
	case QuickFail:
		if a.ReducedMotion {
			a.QuickMix.Snap(1)
		} else {
			a.QuickMix.Retarget(1, CTAErrorFlashDur, EaseOutCubicKind)
		}
	default:
		if a.ReducedMotion {
			a.QuickMix.Snap(0)
		} else {
			a.QuickMix.Retarget(0, QuickSettleDur, EaseOutCubicKind)
		}
	}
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

// CheckmarkProgress returns the stroke-draw completion [0, 1] with 60ms delay.
func (a *AnimState) CheckmarkProgress() float64 {
	if a.CTAPhase != CTASuccess {
		return 0
	}
	if a.ReducedMotion {
		return 1
	}
	return EaseOutCubic(Clamp01((a.CTAElapsed - CTACheckDelay) / CTACheckDur))
}

// ShakeOffsetX returns the error shake horizontal offset in logical pixels.
func (a *AnimState) ShakeOffsetX() float64 {
	if a.CTAPhase != CTAError || a.ReducedMotion {
		return 0
	}
	return DampedShake(a.CTAElapsed / CTAShakeDur)
}

// QuickShakeOffsetX returns the Quick Check fail shake offset (±5px -> 0px).
func (a *AnimState) QuickShakeOffsetX() float64 {
	if a.QuickPhase != QuickFail || a.ReducedMotion {
		return 0
	}
	return DampedShakeAmp(a.QuickElapsed/QuickShakeDur, QuickShakeAmp)
}

// EQBars returns 3 normalized equalizer bar heights in [0.28, 1.0].
func (a *AnimState) EQBars() [3]float64 {
	if a.ReducedMotion {
		return [3]float64{0.55, 0.90, 0.65}
	}
	freqs := [3]float64{1.35, 1.85, 1.50}
	phases := [3]float64{0, 2.1, 4.2}
	var out [3]float64
	for i := 0; i < 3; i++ {
		s := 0.5 + 0.5*math.Sin(2*math.Pi*freqs[i]*a.EQTime+phases[i])
		out[i] = 0.28 + 0.72*s
	}
	return out
}

// Advance steps all active tweens and returns whether another frame is needed
// and the recommended Win32 timer interval (16ms active, 33ms ambient, hold-expiry one-shot, or 0 idle).
func (a *AnimState) Advance(dtSec float64, scanning bool) (bool, uint32) {
	needsMore, intervalMs, _ := a.advanceFrame(dtSec, scanning, true)
	return needsMore, intervalMs
}

func (a *AnimState) advanceFrame(dtSec float64, scanning, quickVisible bool) (needsMore bool, intervalMs uint32, needsPaint bool) {
	if dtSec < 0 {
		dtSec = 0
	}
	winActive, paintActive := a.advanceCoreTweens(dtSec)
	if a.advanceMapTweens(a.HoverTweens, dtSec) {
		paintActive = true
	}
	if a.advanceMapTweens(a.PressTweens, dtSec) {
		paintActive = true
	}
	if a.advanceStagger(dtSec) {
		paintActive = true
	}
	ctaDirty, ctaWait := a.advanceCTA(dtSec)
	if ctaDirty {
		paintActive = true
	}
	quickDirty, quickWait := a.advanceQuick(dtSec)
	if quickDirty {
		paintActive = true
	}
	if a.Hiding && !a.WinAlpha.Active && !a.WinDY.Active {
		a.Visible = false
		a.Hiding = false
		a.hideDone = true
	}
	eqActive := scanning && !a.ReducedMotion
	if eqActive {
		a.EQTime += dtSec
	}
	quickPulse := quickVisible && a.QuickPhase == QuickChecking && !a.ReducedMotion
	if quickPulse {
		a.QuickPulseTime += dtSec
	}
	if winActive || paintActive {
		return true, FrameIntervalActiveMs, paintActive
	}
	if eqActive || quickPulse {
		return true, FrameIntervalEQMs, true
	}
	if waitMs := minPositiveU32(ctaWait, quickWait); waitMs > 0 {
		return true, waitMs, false
	}
	return false, 0, false
}

func minPositiveU32(a, b uint32) uint32 {
	switch {
	case a == 0:
		return b
	case b == 0:
		return a
	case a < b:
		return a
	default:
		return b
	}
}

func (a *AnimState) advanceCoreTweens(dtSec float64) (winActive, paintActive bool) {
	rm := a.ReducedMotion
	if a.WinAlpha.Advance(dtSec, rm) {
		winActive = true
	}
	if a.WinDY.Advance(dtSec, rm) {
		winActive = true
	}
	// TabFade runs a short 80ms alpha crossfade even under ReducedMotion.
	if a.TabFade.Active {
		a.TabFade.Elapsed += dtSec
		if a.TabFade.Elapsed >= a.TabFade.Duration {
			a.TabFade.Snap(a.TabFade.Target)
		} else {
			p := ApplyEase(a.TabFade.Ease, a.TabFade.Elapsed/a.TabFade.Duration)
			a.TabFade.Current = Lerp(a.TabFade.Start, a.TabFade.Target, p)
			paintActive = true
		}
	}
	tws := []*Tween{
		&a.TabIndX, &a.TabIndW, &a.TabSlideX,
		&a.PendingAlpha, &a.ScrollY, &a.FocusAlpha,
		&a.CTAScale, &a.CTAErrorMix, &a.QuickMix, &a.UpdateProgressTween,
	}
	for _, tw := range tws {
		if tw.Advance(dtSec, rm) {
			paintActive = true
		}
	}
	for i := range a.SwitchPos {
		if a.SwitchPos[i].Advance(dtSec, rm) {
			paintActive = true
		}
	}
	return winActive, paintActive
}

func (a *AnimState) advanceMapTweens(m map[ControlID]*Tween, dtSec float64) bool {
	active := false
	for id, tw := range m {
		if tw.Advance(dtSec, a.ReducedMotion) {
			active = true
		} else if tw.Current == 0 {
			delete(m, id)
		}
	}
	return active
}

func (a *AnimState) advanceStagger(dtSec float64) bool {
	if !a.StaggerActive {
		return false
	}
	if a.ReducedMotion {
		a.StaggerActive = false
		return false
	}
	a.StaggerElapsed += dtSec
	totalDur := float64(a.StaggerCount-1)*RowStaggerStep + RowStaggerDur
	if a.StaggerElapsed >= totalDur {
		a.StaggerActive = false
		return false
	}
	return true
}

func holdWaitMs(remainingSec float64) uint32 {
	if remainingSec <= 0 {
		return 0
	}
	ms := uint32(math.Ceil(remainingSec * 1000))
	if ms < FrameIntervalActiveMs {
		return FrameIntervalActiveMs
	}
	return ms
}

func (a *AnimState) advanceCTA(dtSec float64) (dirty bool, waitMs uint32) {
	if a.CTAPhase != CTASuccess && a.CTAPhase != CTAError {
		return false, 0
	}
	a.CTAElapsed += dtSec
	hold := CTASuccessHold
	if a.CTAPhase == CTAError {
		hold = CTAErrorHold
	}
	if a.CTAElapsed >= hold {
		a.SetCTAPhase(CTAIdle)
		return true, 0
	}
	stillAnimating := a.CTAScale.Active || a.CTAErrorMix.Active
	if !a.ReducedMotion {
		if a.CTAPhase == CTASuccess && a.CheckmarkProgress() < 1 {
			stillAnimating = true
		}
		if a.CTAPhase == CTAError && a.CTAElapsed < CTAShakeDur {
			stillAnimating = true
		}
	}
	if stillAnimating {
		return true, 0
	}
	return false, holdWaitMs(hold - a.CTAElapsed)
}

func (a *AnimState) advanceQuick(dtSec float64) (dirty bool, waitMs uint32) {
	if a.QuickPhase != QuickOK && a.QuickPhase != QuickFail {
		return false, 0
	}
	a.QuickElapsed += dtSec
	if a.QuickElapsed >= QuickHoldDur {
		a.SetQuickPhase(QuickIdle)
		return true, 0
	}
	stillAnimating := a.QuickMix.Active
	if !a.ReducedMotion && a.QuickPhase == QuickFail && a.QuickElapsed < QuickShakeDur {
		stillAnimating = true
	}
	if stillAnimating {
		return true, 0
	}
	return false, holdWaitMs(QuickHoldDur - a.QuickElapsed)
}
