package flyout

import "math"

// Motion timing constants (seconds) matching the Spotify Precision contract.
const (
	ShowDur             = 0.180
	HideDur             = 0.120
	TabIndDur           = 0.160
	TabContentDur       = 0.160
	TabOutDur           = 0.090
	HoverEnterDur       = 0.080
	HoverExitDur        = 0.140
	PressDownDur        = 0.060
	PressUpDur          = 0.140
	SwitchDur           = 0.150
	CTALoadingDur       = 0.120
	CTASuccessPopDur    = 0.220
	CTACheckDelay       = 0.060
	CTACheckDur         = 0.160
	CTASuccessHold      = 1.400
	CTASettleDur        = 0.150
	CTAErrorFlashDur    = 0.120
	CTAShakeDur         = 0.320
	CTAErrorHold        = 1.600
	QuickHoldDur        = 1.800
	QuickSettleDur      = 0.160
	QuickShakeDur       = 0.280
	QuickShakeAmp       = 5.0
	UpdateProgressDur   = 0.160
	PendingShowDur      = 0.200
	PendingHideDur      = 0.140
	ScrollDur           = 0.120
	RowStaggerStep      = 0.025
	RowStaggerDur       = 0.160
	RowStaggerCap       = 5
	FocusRingDur        = 0.100
	ReducedCrossfadeDur = 0.080

	FrameIntervalActiveMs uint32 = 16
	FrameIntervalEQMs     uint32 = 33
)

// EaseKind identifies a pure easing function for Tween.
type EaseKind uint8

const (
	EaseLinear EaseKind = iota
	EaseOutCubicKind
	EaseOutQuartKind
	EaseInCubicKind
	EaseOutBackKind
)

// CTAPhase represents the primary CTA button state machine phase.
type CTAPhase uint8

const (
	CTAIdle CTAPhase = iota
	CTALoading
	CTASuccess
	CTAError
)

// QuickPhase represents the Quick Check button feedback state machine phase.
type QuickPhase uint8

const (
	QuickIdle QuickPhase = iota
	QuickChecking
	QuickOK
	QuickFail
)

// Clamp01 clamps t to [0, 1].
func Clamp01(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	return t
}

// Lerp linearly interpolates between a and b using t.
func Lerp(a, b, t float64) float64 {
	return a + (b-a)*t
}

// LerpARGB linearly interpolates each ARGB channel from a to b using clamped t.
func LerpARGB(a, b uint32, t float64) uint32 {
	t = Clamp01(t)
	aa := Lerp(float64((a>>24)&0xFF), float64((b>>24)&0xFF), t)
	ar := Lerp(float64((a>>16)&0xFF), float64((b>>16)&0xFF), t)
	ag := Lerp(float64((a>>8)&0xFF), float64((b>>8)&0xFF), t)
	ab := Lerp(float64(a&0xFF), float64(b&0xFF), t)
	return (uint32(math.Round(aa)) << 24) |
		(uint32(math.Round(ar)) << 16) |
		(uint32(math.Round(ag)) << 8) |
		uint32(math.Round(ab))
}

// EaseOutCubic returns 1 - (1 - t)^3 for clamped t.
func EaseOutCubic(t float64) float64 {
	t = Clamp01(t)
	inv := 1 - t
	return 1 - inv*inv*inv
}

// EaseOutQuart returns 1 - (1 - t)^4 for clamped t.
func EaseOutQuart(t float64) float64 {
	t = Clamp01(t)
	inv := 1 - t
	inv2 := inv * inv
	return 1 - inv2*inv2
}

// EaseInCubic returns t^3 for clamped t.
func EaseInCubic(t float64) float64 {
	t = Clamp01(t)
	return t * t * t
}

// EaseOutBack returns a subtle ~5% overshoot curve for success pops.
func EaseOutBack(t float64) float64 {
	t = Clamp01(t)
	u := t - 1
	return 1 + 2.25*u*u*u + 1.25*u*u
}

// DampedShakeAmp returns a 2.5-cycle damped horizontal offset (±amp -> 0px).
func DampedShakeAmp(t, amp float64) float64 {
	if t <= 0 || t >= 1 {
		return 0
	}
	return math.Sin(5*math.Pi*t) * (1 - t) * amp
}

// DampedShake returns a 2.5-cycle damped horizontal offset (±8px -> 0px).
func DampedShake(t float64) float64 {
	return DampedShakeAmp(t, 8.0)
}

// ApplyEase evaluates the selected easing curve at t.
func ApplyEase(kind EaseKind, t float64) float64 {
	switch kind {
	case EaseOutCubicKind:
		return EaseOutCubic(t)
	case EaseOutQuartKind:
		return EaseOutQuart(t)
	case EaseInCubicKind:
		return EaseInCubic(t)
	case EaseOutBackKind:
		return EaseOutBack(t)
	default:
		return Clamp01(t)
	}
}

// Tween tracks an interruptible scalar animation.
type Tween struct {
	Start    float64
	Current  float64
	Target   float64
	Elapsed  float64
	Duration float64
	Ease     EaseKind
	Active   bool
}

// NewTween creates a settled tween at val.
func NewTween(val float64) Tween {
	return Tween{Start: val, Current: val, Target: val}
}

// Snap immediately sets the tween to val and stops it.
func (tw *Tween) Snap(val float64) {
	tw.Start = val
	tw.Current = val
	tw.Target = val
	tw.Elapsed = 0
	tw.Duration = 0
	tw.Active = false
}

// Retarget smoothly redirects the tween from its current value to target.
func (tw *Tween) Retarget(target, durSec float64, ease EaseKind) {
	if durSec <= 0 {
		tw.Snap(target)
		return
	}
	if tw.Active && math.Abs(tw.Target-target) < 1e-6 {
		return
	}
	if !tw.Active && math.Abs(tw.Current-target) < 1e-6 {
		return
	}
	tw.Start = tw.Current
	tw.Target = target
	tw.Elapsed = 0
	tw.Duration = durSec
	tw.Ease = ease
	tw.Active = true
}

// Advance steps the tween forward by dtSec and reports whether it remains active.
func (tw *Tween) Advance(dtSec float64, reducedMotion bool) bool {
	if !tw.Active {
		return false
	}
	if reducedMotion || tw.Duration <= 0 {
		tw.Snap(tw.Target)
		return false
	}
	if dtSec > 0 {
		tw.Elapsed += dtSec
	}
	if tw.Elapsed >= tw.Duration {
		tw.Snap(tw.Target)
		return false
	}
	p := ApplyEase(tw.Ease, tw.Elapsed/tw.Duration)
	tw.Current = Lerp(tw.Start, tw.Target, p)
	return true
}

// Progress returns the linear completion ratio in [0, 1].
func (tw *Tween) Progress() float64 {
	if !tw.Active || tw.Duration <= 0 {
		return 1
	}
	return Clamp01(tw.Elapsed / tw.Duration)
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

	HoverTweens map[ControlID]*Tween
	PressTweens map[ControlID]*Tween

	PendingAlpha  Tween
	PendingReveal Tween
	ScrollY       Tween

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
	if immediate || a.ReducedMotion {
		a.PendingAlpha.Snap(target)
		a.PendingReveal.Snap(target)
		return
	}
	a.PendingAlpha.Retarget(target, dur, ease)
	a.PendingReveal.Retarget(target, dur, ease)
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
		a.CTAErrorMix.Retarget(0, CTALoadingDur, EaseOutCubicKind)
		a.CTAScale.Retarget(1, CTALoadingDur, EaseOutCubicKind)
	case CTASuccess:
		a.CTAErrorMix.Retarget(0, CTALoadingDur, EaseOutCubicKind)
		if a.ReducedMotion {
			a.CTAScale.Snap(1)
		} else {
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
		a.CTAErrorMix.Retarget(0, CTASettleDur, EaseOutCubicKind)
		a.CTAScale.Retarget(1, CTASettleDur, EaseOutCubicKind)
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
		a.QuickMix.Retarget(0, CTALoadingDur, EaseOutCubicKind)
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
// and the recommended Win32 timer interval (16ms active, 33ms ambient, 0 idle).
func (a *AnimState) Advance(dtSec float64, scanning bool) (bool, uint32) {
	if dtSec < 0 {
		dtSec = 0
	}
	active := a.advanceCoreTweens(dtSec)
	if a.advanceMapTweens(a.HoverTweens, dtSec) {
		active = true
	}
	if a.advanceMapTweens(a.PressTweens, dtSec) {
		active = true
	}
	if a.advanceStagger(dtSec) {
		active = true
	}
	if a.advanceCTA(dtSec) {
		active = true
	}
	if a.advanceQuick(dtSec) {
		active = true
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
	quickPulse := a.QuickPhase == QuickChecking && !a.ReducedMotion
	if quickPulse {
		a.QuickPulseTime += dtSec
	}
	if active {
		return true, FrameIntervalActiveMs
	}
	if eqActive || quickPulse {
		return true, FrameIntervalEQMs
	}
	return false, 0
}

func (a *AnimState) advanceCoreTweens(dtSec float64) bool {
	rm := a.ReducedMotion
	active := false
	// TabFade runs a short 80ms alpha crossfade even under ReducedMotion.
	if a.TabFade.Active {
		a.TabFade.Elapsed += dtSec
		if a.TabFade.Elapsed >= a.TabFade.Duration {
			a.TabFade.Snap(a.TabFade.Target)
		} else {
			p := ApplyEase(a.TabFade.Ease, a.TabFade.Elapsed/a.TabFade.Duration)
			a.TabFade.Current = Lerp(a.TabFade.Start, a.TabFade.Target, p)
			active = true
		}
	}
	tws := []*Tween{
		&a.WinAlpha, &a.WinDY, &a.TabIndX, &a.TabIndW, &a.TabSlideX,
		&a.PendingAlpha, &a.PendingReveal, &a.ScrollY, &a.FocusAlpha,
		&a.CTAScale, &a.CTAErrorMix, &a.QuickMix, &a.UpdateProgressTween,
	}
	for _, tw := range tws {
		if tw.Advance(dtSec, rm) {
			active = true
		}
	}
	for i := range a.SwitchPos {
		if a.SwitchPos[i].Advance(dtSec, rm) {
			active = true
		}
	}
	return active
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

func (a *AnimState) advanceCTA(dtSec float64) bool {
	if a.CTAPhase != CTASuccess && a.CTAPhase != CTAError {
		return false
	}
	a.CTAElapsed += dtSec
	if a.CTAPhase == CTASuccess && a.CTAElapsed >= CTASuccessHold {
		a.SetCTAPhase(CTAIdle)
		return a.CTAScale.Active || a.CTAErrorMix.Active
	}
	if a.CTAPhase == CTAError && a.CTAElapsed >= CTAErrorHold {
		a.SetCTAPhase(CTAIdle)
		return a.CTAScale.Active || a.CTAErrorMix.Active
	}
	return true
}

func (a *AnimState) advanceQuick(dtSec float64) bool {
	if a.QuickPhase != QuickOK && a.QuickPhase != QuickFail {
		return false
	}
	a.QuickElapsed += dtSec
	if a.QuickElapsed >= QuickHoldDur {
		a.SetQuickPhase(QuickIdle)
		return a.QuickMix.Active
	}
	return true
}
