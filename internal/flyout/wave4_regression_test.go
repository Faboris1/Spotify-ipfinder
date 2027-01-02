package flyout

import (
	"math"
	"strings"
	"testing"
)

func TestWave4FinalSettledFrameRepaints(t *testing.T) {
	// [H1] ReducedMotion TabFade must return needsPaint=true on the final completion tick.
	a := NewAnimState()
	a.ReducedMotion = true
	a.SetTabTarget(100, 68, 1, false)
	more, iv, paint := a.advanceFrame(ReducedCrossfadeDur, false, true)
	if more || iv != 0 || !paint || a.TabFade.Current != 1 {
		t.Fatalf("TabFade settle: got (more=%v iv=%d paint=%v cur=%v), want (false, 0, true, 1)", more, iv, paint, a.TabFade.Current)
	}
	// Subsequent idle tick must not repaint.
	more, iv, paint = a.advanceFrame(0.016, false, true)
	if more || iv != 0 || paint {
		t.Fatalf("post-settle idle: got (more=%v iv=%d paint=%v), want (false, 0, false)", more, iv, paint)
	}

	// [H1] Hover exit completion tick must also paint once so ghost hover clears.
	b := NewAnimState()
	b.snapHover(ControlPrimaryCTA, 1.0)
	b.SetHovered(ControlPrimaryCTA, ControlNone)
	more, iv, paint = b.advanceFrame(HoverExitDur, false, true)
	if more || iv != 0 || !paint || b.HoverAlpha(ControlPrimaryCTA) != 0 {
		t.Fatalf("hover exit settle: got (more=%v iv=%d paint=%v alpha=%v), want (false, 0, true, 0)", more, iv, paint, b.HoverAlpha(ControlPrimaryCTA))
	}
}

func TestWave4ZeroValueAnimAndNaNGuards(t *testing.T) {
	// [M7] Zero-value AnimState must not panic on SetHovered/SetPressed.
	var zero AnimState
	zero.SetHovered(ControlNone, ControlPrimaryCTA)
	zero.SetPressed(ControlNone, ControlPrimaryCTA)
	if zero.HoverAlpha(ControlPrimaryCTA) != 0 {
		t.Fatalf("expected initial hover alpha 0")
	}
	// [M7] TabFade with zero duration must settle safely without NaN.
	zero.TabFade = Tween{Active: true, Start: 0, Current: 0, Target: 1, Duration: 0}
	zero.advanceFrame(0.016, false, true)
	if math.IsNaN(zero.TabFade.Current) || zero.TabFade.Current != 1 {
		t.Fatalf("TabFade zero duration: got %v, want 1", zero.TabFade.Current)
	}

	// [L2] NaN guards on Clamp01, DampedShakeAmp, Tween.Retarget.
	if got := Clamp01(math.NaN()); got != 0 {
		t.Fatalf("Clamp01(NaN) = %v, want 0", got)
	}
	if got := DampedShakeAmp(math.NaN(), 5); got != 0 {
		t.Fatalf("DampedShakeAmp(NaN) = %v, want 0", got)
	}
	tw := NewTween(0)
	tw.Retarget(1, math.NaN(), EaseLinear)
	if tw.Active || tw.Current != 1 {
		t.Fatalf("Retarget(NaN dur): got (active=%v cur=%v), want (false, 1)", tw.Active, tw.Current)
	}
}

func TestWave4AnchorTieBreakAndQuickCheckGuard(t *testing.T) {
	// [M6] Bottom-right corner where dBottom == dRight must pick bottom edge.
	work := Rect{0, 0, 1920, 1040}
	_, y, dy := ComputeAnchorRect(work, 1918, 1038, 400, 548, 12)
	if y != 1040-548-12 || dy != 10 {
		t.Fatalf("bottom-right tie-break: got y=%d dy=%v, want y=%d dy=10", y, dy, 1040-548-12)
	}

	// [L4] QuickCheck ignores activation while already checking.
	calls := 0
	s := NewState(Callbacks{LightCheck: func() { calls++ }})
	s.SyncSnapshot(Snapshot{QuickCheckState: "checking"})
	s.activateControl(ControlQuickCheck)
	if calls != 0 {
		t.Fatalf("expected QuickCheck blocked while checking, got %d calls", calls)
	}
	s.SyncSnapshot(Snapshot{QuickCheckState: "idle"})
	s.activateControl(ControlQuickCheck)
	if calls != 1 {
		t.Fatalf("expected QuickCheck allowed when idle, got %d calls", calls)
	}
}

func TestWave4SVGParserBoundsAndFiniteGuards(t *testing.T) {
	// [M10] Length cap.
	if _, err := parseSVGPath("M0 0" + strings.Repeat(" ", maxSVGPathLen)); err == nil {
		t.Fatal("expected error for oversized SVG path length")
	}
	// [M10] Command count cap.
	if _, err := parseSVGPath("M0 0" + strings.Repeat("l1 1", maxSVGCommands)); err == nil {
		t.Fatal("expected error for SVG command count exceeding limit")
	}
	// [M10] Extreme arc overflow (1e300) must not emit NaN coordinates.
	cmds, err := parseSVGPath("M0 0 A1e300 1e300 0 0 1 10 10")
	if err != nil {
		t.Fatalf("unexpected error on extreme finite arc: %v", err)
	}
	for _, cm := range cmds {
		for _, pt := range cm.pts {
			if math.IsNaN(pt[0]) || math.IsNaN(pt[1]) || math.IsInf(pt[0], 0) || math.IsInf(pt[1], 0) {
				t.Fatalf("non-finite coordinate emitted: %v", pt)
			}
		}
	}
}

func TestWave4SVGParserFullCoverage(t *testing.T) {
	validPaths := []string{
		"M0 0 1 1 m2 2 3 3 L4 4 l1 -1 H10 h-2 V10 v-2 Z",
		"M0,0 C1,2 3,4 5,6 S7,8 9,10 c1 1 2 2 3 3 s1 -1 2 -2 z",
		"M0 0 Q5 10 10 0 T20 0 q2 4 4 0 t4 0",
		"M10 10 A5 5 0 0 1 20 10 a5 3 45 1 0 10 0 A0 5 0 0 1 35 10 A5 5 0 0 1 35 10",
		"M1e-2 +1E+1 L-2.5 3.5",
		"M0 0 A2 2 0 1 1 4 0 A2 2 0 0 0 0 0",
	}
	for _, d := range validPaths {
		cmds, err := parseSVGPath(d)
		if err != nil {
			t.Fatalf("parseSVGPath(%q) unexpected error: %v", d, err)
		}
		if len(cmds) == 0 {
			t.Fatalf("parseSVGPath(%q) returned 0 commands", d)
		}
	}

	invalidPaths := []string{
		"10 10",              // missing command at start
		"M10",                // unexpected EOF reading number
		"Mabc 10",            // expected number
		"M1e 2",              // malformed exponent
		"M0 0 A5 5 0 2 1 10", // invalid arc flag
		"M0 0 A5 5 0",        // unexpected EOF reading arc flag
		"M0 0 C1 2 3",        // truncated cubic
		"M0 0 Q1 2",          // truncated quad
		"M0 0 H",             // missing axis number
	}
	for _, d := range invalidPaths {
		if _, err := parseSVGPath(d); err == nil {
			t.Errorf("parseSVGPath(%q) = nil error; want error", d)
		}
	}
}
