package flyout

import (
	"math"
	"testing"
)

func argbToCOLORREF(argb uint32) uint32 {
	r := (argb >> 16) & 0xFF
	g := (argb >> 8) & 0xFF
	b := argb & 0xFF
	return (b << 16) | (g << 8) | r
}

func relativeLuminance(argb uint32) float64 {
	r := linearizeChannel(float64((argb>>16)&0xFF) / 255.0)
	g := linearizeChannel(float64((argb>>8)&0xFF) / 255.0)
	b := linearizeChannel(float64(argb&0xFF) / 255.0)
	return 0.2126*r + 0.7152*g + 0.0722*b
}

func linearizeChannel(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func ContrastRatio(fg, bg uint32) float64 {
	l1 := relativeLuminance(fg)
	l2 := relativeLuminance(bg)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func TestWCAGContrastPairs(t *testing.T) {
	textPairs := []struct {
		name string
		fg   uint32
		bg   uint32
	}{
		{"primary/canvas", ColorTextPrimary, ColorBgCanvas},
		{"primary/card", ColorTextPrimary, ColorBgCard},
		{"primary/elevated", ColorTextPrimary, ColorBgElevated},
		{"primary/active", ColorTextPrimary, ColorBgActiveTint},
		{"primary/updateTint", ColorTextPrimary, ColorBgUpdateTint},
		{"primary/quickOKTint", ColorTextPrimary, ColorQuickOKTint},
		{"primary/quickFailTint", ColorTextPrimary, ColorQuickFailTint},
		{"secondary/canvas", ColorTextSecondary, ColorBgCanvas},
		{"secondary/card", ColorTextSecondary, ColorBgCard},
		{"secondary/elevated", ColorTextSecondary, ColorBgElevated},
		{"secondary/active", ColorTextSecondary, ColorBgActiveTint},
		{"secondary/elevHover", ColorTextSecondary, ColorBgElevatedHover},
		{"secondary/updateTint", ColorTextSecondary, ColorBgUpdateTint},
		{"secondary/quickOKTint", ColorTextSecondary, ColorQuickOKTint},
		{"secondary/quickFailTint", ColorTextSecondary, ColorQuickFailTint},
		{"muted/canvas", ColorTextMuted, ColorBgCanvas},
		{"muted/card", ColorTextMuted, ColorBgCard},
		{"mutedElev/elevated", ColorTextMutedElev, ColorBgElevated},
		{"mutedElev/active", ColorTextMutedElev, ColorBgActiveTint},
		{"mutedElev/canvas", ColorTextMutedElev, ColorBgCanvas},
		{"mutedElev/updateTint", ColorTextMutedElev, ColorBgUpdateTint},
		{"onAccent/green", ColorTextOnAccent, ColorBrandGreen},
		{"onAccent/greenHover", ColorTextOnAccent, ColorBrandGreenHover},
		{"onAccent/greenPress", ColorTextOnAccent, ColorBrandGreenPress},
		{"onAccent/amber", ColorTextOnAccent, ColorWarnAmber},
		{"onAccent/amberHover", ColorTextOnAccent, ColorWarnAmberHover},
		{"onAccent/red", ColorTextOnAccent, ColorErrorRed},
		{"green/canvas", ColorBrandGreen, ColorBgCanvas},
		{"green/card", ColorBrandGreen, ColorBgCard},
		{"green/active", ColorBrandGreen, ColorBgActiveTint},
		{"green/updateTint", ColorBrandGreen, ColorBgUpdateTint},
		{"greenHover/canvas", ColorBrandGreenHover, ColorBgCanvas},
		{"greenHover/card", ColorBrandGreenHover, ColorBgCard},
		{"greenHover/elevated", ColorBrandGreenHover, ColorBgElevated},
		{"greenHover/active", ColorBrandGreenHover, ColorBgActiveTint},
		{"greenHover/updateTint", ColorBrandGreenHover, ColorBgUpdateTint},
		{"greenHover/quickOKTint", ColorBrandGreenHover, ColorQuickOKTint},
		{"amber/canvas", ColorWarnAmber, ColorBgCanvas},
		{"amber/card", ColorWarnAmber, ColorBgCard},
		{"amber/pending", ColorWarnAmber, ColorBgPendingTint},
		{"red/canvas", ColorErrorRed, ColorBgCanvas},
		{"red/card", ColorErrorRed, ColorBgCard},
		{"red/elevated", ColorErrorRed, ColorBgElevated},
		{"red/errorTint", ColorErrorRed, ColorBgErrorTint},
		{"red/quickFailTint", ColorErrorRed, ColorQuickFailTint},
		{"mutedElev/card", ColorTextMutedElev, ColorBgCard},
		{"systemChipFg/chipBg", ColorSystemChipFg, ColorSystemChipBg},
		{"primary/systemChipHoverBg", ColorTextPrimary, ColorSystemChipHoverBg},
		{"systemRestoreHoverText/restoreHoverBg", ColorSystemRestoreHoverText, ColorSystemRestoreHoverBg},
		{"systemElevFg/elevBg", ColorSystemElevFg, ColorSystemElevBg},
		{"warnAmberHover/elevHoverBg", ColorWarnAmberHover, ColorSystemElevHoverBg},
	}
	for _, tc := range textPairs {
		got := ContrastRatio(tc.fg, tc.bg)
		if got < 4.5 {
			t.Errorf("%s contrast = %.2f, want >= 4.50", tc.name, got)
		}
	}

	uiPairs := []struct {
		name string
		fg   uint32
		bg   uint32
	}{
		{"borderControl/card", ColorBorderControl, ColorBgCard},
		{"borderControl/canvas", ColorBorderControl, ColorBgCanvas},
		{"focusRing/canvas", ColorFocusRing, ColorBgCanvas},
		// #FFFFFF ring sits outside a 2px #121212 gap around #1DB954 CTA (18.73:1).
		{"focusRingOnGreen/canvasGap", ColorFocusRingOnGreen, ColorBgCanvas},
		{"systemRestoreHoverIcon/restoreHoverBg", ColorSystemRestoreHoverIcon, ColorSystemRestoreHoverBg},
		{"brandGreen/cardDot", ColorBrandGreen, ColorBgCard},
	}
	for _, tc := range uiPairs {
		got := ContrastRatio(tc.fg, tc.bg)
		if got < 3.0 {
			t.Errorf("%s UI contrast = %.2f, want >= 3.00", tc.name, got)
		}
	}

	// Explicitly verify #7A8288 is forbidden on elevated/active surfaces.
	if got := ContrastRatio(ColorTextMuted, ColorBgElevated); got >= 4.5 {
		t.Errorf("expected ColorTextMuted on ColorBgElevated to fail 4.5, got %.2f", got)
	}
	if got := ContrastRatio(ColorTextMuted, ColorBgActiveTint); got >= 4.5 {
		t.Errorf("expected ColorTextMuted on ColorBgActiveTint to fail 4.5, got %.2f", got)
	}
}

func TestTokenHelpers(t *testing.T) {
	if PingColor(0) != ColorBrandGreenHover || PingColor(99) != ColorBrandGreenHover {
		t.Fatalf("expected fast ping color for <100ms")
	}
	if PingColor(100) != ColorTextSecondary || PingColor(200) != ColorTextSecondary {
		t.Fatalf("expected normal ping color for 100..200ms")
	}
	if PingColor(201) != ColorWarnAmber {
		t.Fatalf("expected slow ping color for >200ms")
	}
	if got := argbToCOLORREF(0xFF112233); got != 0x00332211 {
		t.Fatalf("argbToCOLORREF = 0x%08X, want 0x00332211", got)
	}
	if got := argbToCOLORREF(ColorBorderSubtle); got != ColorDWMBorderRef {
		t.Fatalf("border COLORREF mismatch: 0x%08X != 0x%08X", got, ColorDWMBorderRef)
	}
}

func TestEasingAndLerp(t *testing.T) {
	if Clamp01(-0.5) != 0 || Clamp01(0.4) != 0.4 || Clamp01(1.5) != 1 {
		t.Fatalf("Clamp01 bounds failed")
	}
	if Lerp(10, 20, 0.25) != 12.5 {
		t.Fatalf("Lerp mismatch")
	}
	if got := LerpARGB(0xFF000000, 0xFFFFFFFF, 0.5); got != 0xFF808080 {
		t.Fatalf("LerpARGB(0.5) = 0x%08X, want 0xFF808080", got)
	}
	for _, fn := range []func(float64) float64{EaseOutCubic, EaseOutQuart, EaseInCubic, EaseOutBack} {
		if math.Abs(fn(0)) > 1e-6 || math.Abs(fn(1)-1) > 1e-6 {
			t.Fatalf("easing endpoint mismatch: start=%v end=%v", fn(0), fn(1))
		}
	}
	if EaseOutBack(0.75) <= 1.0 {
		t.Fatalf("expected EaseOutBack overshoot > 1.0, got %v", EaseOutBack(0.75))
	}
	if DampedShake(0) != 0 || DampedShake(1) != 0 || DampedShake(-0.1) != 0 {
		t.Fatalf("DampedShake endpoints must be 0")
	}
	if math.Abs(DampedShake(0.1)) <= 0.1 {
		t.Fatalf("expected non-zero shake mid-cycle")
	}
	if math.Abs(DampedShakeAmp(0.1, QuickShakeAmp)) > QuickShakeAmp {
		t.Fatalf("DampedShakeAmp exceeded amplitude bound")
	}
	if ApplyEase(EaseLinear, 0.3) != 0.3 ||
		ApplyEase(EaseOutCubicKind, 0.5) != EaseOutCubic(0.5) ||
		ApplyEase(EaseOutQuartKind, 0.5) != EaseOutQuart(0.5) ||
		ApplyEase(EaseInCubicKind, 0.5) != EaseInCubic(0.5) ||
		ApplyEase(EaseOutBackKind, 0.5) != EaseOutBack(0.5) {
		t.Fatalf("ApplyEase dispatch mismatch")
	}
}

func TestTweenInterruptibleRetarget(t *testing.T) {
	tw := NewTween(0)
	tw.Retarget(100, 0.2, EaseOutCubicKind)
	if !tw.Advance(0.1, false) {
		t.Fatalf("expected tween still active halfway")
	}
	mid := tw.Current
	if mid <= 0 || mid >= 100 {
		t.Fatalf("unexpected midpoint %v", mid)
	}
	if tw.Progress() < 0.49 || tw.Progress() > 0.51 {
		t.Fatalf("unexpected progress %v", tw.Progress())
	}
	// Retargeting mid-flight starts from current value without jumping.
	tw.Retarget(0, 0.2, EaseOutCubicKind)
	if tw.Start != mid || tw.Current != mid {
		t.Fatalf("retarget jumped: start=%v current=%v mid=%v", tw.Start, tw.Current, mid)
	}
	// Same target while active is a no-op.
	tw.Elapsed = 0.05
	tw.Retarget(0, 0.2, EaseOutCubicKind)
	if tw.Elapsed != 0.05 {
		t.Fatalf("retarget to same target should not reset elapsed")
	}
	// Completing settles cleanly.
	if tw.Advance(0.3, false) || tw.Current != 0 || tw.Active {
		t.Fatalf("expected settled tween at 0")
	}
	// Zero duration snaps immediately.
	tw.Retarget(42, 0, EaseLinear)
	if tw.Active || tw.Current != 42 {
		t.Fatalf("expected immediate snap to 42")
	}
	// Same target while inactive is a no-op.
	tw.Retarget(42, 0.2, EaseLinear)
	if tw.Active {
		t.Fatalf("expected no-op retarget to settled value")
	}
}

func TestAnimShowHideAndZeroIdleInvariant(t *testing.T) {
	a := NewAnimState()
	a.StartShow(10)
	if !a.Visible || a.HideDone() {
		t.Fatalf("expected visible after StartShow")
	}
	more, iv := a.Advance(0.05, false)
	if !more || iv != FrameIntervalActiveMs {
		t.Fatalf("expected active 16ms timer during show, got (%v, %d)", more, iv)
	}
	// Advance past 180ms enter -> zero idle CPU!
	more, iv = a.Advance(0.2, false)
	if more || iv != 0 || a.WinAlpha.Current != 255 || a.WinDY.Current != 0 {
		t.Fatalf("expected idle after show settled, got (%v, %d, alpha=%v, dy=%v)", more, iv, a.WinAlpha.Current, a.WinDY.Current)
	}

	// Hide transition for bottom edge (+6px exit).
	a.StartHide()
	more, iv = a.Advance(0.06, false)
	if !more || iv != FrameIntervalActiveMs || a.HideDone() {
		t.Fatalf("expected hiding mid-flight")
	}
	more, iv = a.Advance(0.1, false)
	if more || iv != 0 || !a.HideDone() || a.Visible {
		t.Fatalf("expected hide complete and idle, got (%v, %d, done=%v, vis=%v)", more, iv, a.HideDone(), a.Visible)
	}

	// Top edge uses negative enterDY / negative exitDY.
	a.StartShow(-10)
	a.Advance(0.2, false)
	a.StartHide()
	if a.WinDY.Target >= 0 {
		t.Fatalf("expected negative exitDY for top taskbar, got %v", a.WinDY.Target)
	}
}

func TestAnimEQAndReducedMotion(t *testing.T) {
	a := NewAnimState()
	// Idle with scanning=true runs EQ at 33ms.
	more, iv := a.Advance(0.033, true)
	if !more || iv != FrameIntervalEQMs {
		t.Fatalf("expected EQ-only 33ms interval, got (%v, %d)", more, iv)
	}
	bars := a.EQBars()
	for i, h := range bars {
		if h < 0.28 || h > 1.0 {
			t.Fatalf("bar %d out of range [0.28, 1.0]: %v", i, h)
		}
	}
	// Stopping scan drops immediately to idle (0ms).
	more, iv = a.Advance(0.033, false)
	if more || iv != 0 {
		t.Fatalf("expected immediate idle when scan stops, got (%v, %d)", more, iv)
	}

	// ReducedMotion snaps everything and kills ambient EQ timer.
	a.ReducedMotion = true
	a.StartShow(10)
	if a.WinAlpha.Current != 255 || a.WinDY.Current != 0 {
		t.Fatalf("expected instant show under ReducedMotion")
	}
	more, iv = a.Advance(0.033, true)
	if more || iv != 0 {
		t.Fatalf("expected zero timer under ReducedMotion scanning, got (%v, %d)", more, iv)
	}
	a.StartHide()
	if a.Visible || !a.HideDone() {
		t.Fatalf("expected instant hide under ReducedMotion")
	}
	a.SetTabTarget(150, 70, 1, false)
	if a.TabSlideX.Current != 0 || a.TabIndX.Current != 150 {
		t.Fatalf("expected instant tab slide/indicator under ReducedMotion")
	}
	more, iv = a.Advance(0.04, false)
	if !more || iv != FrameIntervalActiveMs {
		t.Fatalf("expected short alpha crossfade active under ReducedMotion")
	}
	more, iv = a.Advance(0.06, false)
	if more || iv != 0 {
		t.Fatalf("expected reduced crossfade settled")
	}
}

func TestAnimCTAPhasesAndSubTracks(t *testing.T) {
	a := NewAnimState()
	a.SetCTAPhase(CTALoading)
	a.SetCTAPhase(CTALoading) // duplicate no-op
	if a.CheckmarkProgress() != 0 || a.ShakeOffsetX() != 0 {
		t.Fatalf("loading should have no checkmark or shake")
	}

	// Success pop + 60ms delayed checkmark + 1400ms hold -> Idle.
	a.SetCTAPhase(CTASuccess)
	if a.CheckmarkProgress() != 0 {
		t.Fatalf("checkmark must delay 60ms")
	}
	a.Advance(0.14, false)
	if p := a.CheckmarkProgress(); p <= 0 || p >= 1 {
		t.Fatalf("expected partial checkmark draw at 140ms, got %v", p)
	}
	a.Advance(0.2, false)
	if a.CheckmarkProgress() != 1 {
		t.Fatalf("expected complete checkmark at 340ms")
	}
	a.Advance(1.2, false)
	if a.CTAPhase != CTAIdle {
		t.Fatalf("expected return to CTAIdle after hold, got %v", a.CTAPhase)
	}

	// Error flash + damped shake + 1600ms hold -> Idle.
	a.SetCTAPhase(CTAError)
	a.Advance(0.05, false)
	if math.Abs(a.ShakeOffsetX()) < 0.5 {
		t.Fatalf("expected non-zero shake offset at 50ms")
	}
	a.Advance(0.35, false)
	if a.ShakeOffsetX() != 0 {
		t.Fatalf("expected shake stopped after 320ms")
	}
	a.Advance(1.4, false)
	if a.CTAPhase != CTAIdle {
		t.Fatalf("expected return to CTAIdle after error hold, got %v", a.CTAPhase)
	}

	// Sub-tracks: switch squash, hover/press map cleanup, pending, scroll, stagger, focus.
	a.SetSwitchTarget(0, true, false)
	a.SetSwitchTarget(5, true, false) // 6th toggle (AutoUpdateCheck)
	a.SetSwitchTarget(99, true, false)
	a.Advance(0.075, false)
	if w := a.SwitchSquashWidth(0); w <= 14.5 {
		t.Fatalf("expected thumb squash > 14.5 mid-flight, got %v", w)
	}
	a.SetHovered(ControlNone, ControlPrimaryCTA)
	a.SetHovered(ControlPrimaryCTA, ControlNone)
	a.SetPressed(ControlNone, ControlPrimaryCTA)
	a.Advance(0.03, false)
	if a.PressScale(ControlPrimaryCTA) >= 1.0 {
		t.Fatalf("expected press scale < 1.0")
	}
	a.SetPressed(ControlPrimaryCTA, ControlNone)
	a.SetPending(true, false)
	a.SetPending(false, false)
	a.SetScrollTarget(120, false)
	a.SetFocusVisible(true, false)
	a.TriggerRowStagger(10)
	if a.StaggerCount != RowStaggerCap {
		t.Fatalf("expected stagger cap %d, got %d", RowStaggerCap, a.StaggerCount)
	}
	if a.RowStaggerAlpha(0) != 0 || a.RowStaggerDY(0) != 6 || a.RowStaggerAlpha(5) != 1 {
		t.Fatalf("unexpected initial stagger values")
	}
	a.Advance(1.0, false)
	if len(a.hoverTweens) != 0 || len(a.pressTweens) != 0 || a.StaggerActive {
		t.Fatalf("expected settled control tweens and stagger cleaned up")
	}
	if a.HoverAlpha(ControlPrimaryCTA) != 0 || a.PressScale(ControlPrimaryCTA) != 1.0 {
		t.Fatalf("expected resting hover/press values")
	}
}

func TestAnimQuickCheckAndUpdateProgress(t *testing.T) {
	a := NewAnimState()

	// Checking pulses at 33ms.
	a.SetQuickPhase(QuickChecking)
	a.SetQuickPhase(QuickChecking) // duplicate no-op
	more, iv := a.Advance(0.033, false)
	if !more || iv != FrameIntervalEQMs || a.QuickPulseTime <= 0 {
		t.Fatalf("expected QuickChecking pulse at 33ms, got (%v, %d, t=%v)", more, iv, a.QuickPulseTime)
	}

	// OK holds for 1.8s then settles to 0% idle CPU.
	a.SetQuickPhase(QuickOK)
	a.Advance(0.2, false)
	if a.QuickMix.Current != 1 || a.QuickPhase != QuickOK {
		t.Fatalf("expected QuickOK mix=1, got phase=%v mix=%v", a.QuickPhase, a.QuickMix.Current)
	}
	a.Advance(1.7, false)
	if a.QuickPhase != QuickIdle {
		t.Fatalf("expected QuickOK to return to QuickIdle after 1.8s, got %v", a.QuickPhase)
	}
	more, iv = a.Advance(0.3, false)
	if more || iv != 0 || a.QuickMix.Current != 0 {
		t.Fatalf("expected zero idle CPU after QuickOK settle, got (%v, %d, mix=%v)", more, iv, a.QuickMix.Current)
	}

	// Fail shakes (±5px over 280ms), holds 1.8s, then settles to 0% idle CPU.
	a.SetQuickPhase(QuickFail)
	a.Advance(0.04, false)
	if dx := a.QuickShakeOffsetX(); math.Abs(dx) < 0.5 || math.Abs(dx) > QuickShakeAmp {
		t.Fatalf("expected damped fail shake within ±5px at 40ms, got %v", dx)
	}
	a.Advance(0.30, false)
	if a.QuickShakeOffsetX() != 0 {
		t.Fatalf("expected QuickShake stopped after 280ms, got %v", a.QuickShakeOffsetX())
	}
	a.Advance(1.6, false)
	if a.QuickPhase != QuickIdle {
		t.Fatalf("expected QuickFail to return to QuickIdle after 1.8s, got %v", a.QuickPhase)
	}
	more, iv = a.Advance(0.3, false)
	if more || iv != 0 {
		t.Fatalf("expected zero idle CPU after QuickFail settle, got (%v, %d)", more, iv)
	}

	// ReducedMotion kills pulse & shake and snaps mix.
	a.ReducedMotion = true
	a.SetQuickPhase(QuickChecking)
	more, iv = a.Advance(0.033, false)
	if more || iv != 0 {
		t.Fatalf("expected zero timer under ReducedMotion QuickChecking, got (%v, %d)", more, iv)
	}
	a.SetQuickPhase(QuickFail)
	if a.QuickMix.Current != 1 || a.QuickShakeOffsetX() != 0 {
		t.Fatalf("expected instant mix and no shake under ReducedMotion")
	}

	// Update progress smooth tween & clamping.
	a.ReducedMotion = false
	a.SetUpdateProgress(0, true)
	a.SetUpdateProgress(150, false)
	a.Advance(0.08, false)
	if a.UpdateProgressTween.Current <= 0 || a.UpdateProgressTween.Current >= 1 {
		t.Fatalf("expected eased progress mid-flight, got %v", a.UpdateProgressTween.Current)
	}
	a.Advance(0.16, false)
	if a.UpdateProgressTween.Current != 1 {
		t.Fatalf("expected progress clamped to 1.0, got %v", a.UpdateProgressTween.Current)
	}
	a.SetUpdateProgress(-10, true)
	if a.UpdateProgressTween.Current != 0 {
		t.Fatalf("expected negative progress clamped to 0.0, got %v", a.UpdateProgressTween.Current)
	}
}
