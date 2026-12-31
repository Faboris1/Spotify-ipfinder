package flyout

import "math"

// Motion timing constants (seconds) matching the Spotify Precision contract.
const (
	ShowDur             = 0.180
	HideDur             = 0.120
	TabIndDur           = 0.160
	TabContentDur       = 0.160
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
