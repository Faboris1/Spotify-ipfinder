//go:build windows

package flyout

import (
	"runtime"
	"testing"
)

func TestAuditFixesFlyout(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// Stale Focused clearing and no FocusVisible on Enter with ControlNone.
	s := NewState(Callbacks{})
	s.Focused = ControlRemoveHosts
	s.FocusVisible = true
	if s.HandleMouseDown(0, 0, 1.0) {
		if s.Focused != ControlNone || s.FocusVisible {
			t.Fatalf("HandleMouseDown should clear Focused & FocusVisible, got %v %v", s.Focused, s.FocusVisible)
		}
	}
	s.Focused = ControlUtilQuit
	s.ResetInteraction()
	if s.Focused != ControlNone {
		t.Fatalf("ResetInteraction must clear Focused, got %v", s.Focused)
	}
	if s.HandleKey(KeyEnter) || s.FocusVisible {
		t.Fatal("KeyEnter with ControlNone must not enable FocusVisible")
	}

	// Update action suppressed while busy.
	var installs int
	s.CB.InstallUpdate = func() { installs++ }
	s.Snap.LatestReleaseTag = "v9.9.9"
	s.Snap.UpdateState = "downloading"
	s.activateUpdateAction()
	if installs != 0 {
		t.Fatalf("expected InstallUpdate suppressed while busy, got %d", installs)
	}

	// Static hold avoids 60 FPS repaint storm; ReducedMotion snaps tweens; Pending hides immediately.
	a := NewAnimState()
	a.SetCTAPhase(CTASuccess)
	// Advance past pop & checkmark draw into static hold.
	_, _, _ = a.advanceFrame(0.5, false, true)
	more, waitMs, dirty := a.advanceFrame(0.016, false, true)
	if !more || dirty || waitMs < 100 {
		t.Fatalf("expected one-shot static CTA hold, got more=%v waitMs=%d dirty=%v", more, waitMs, dirty)
	}

	a.ReducedMotion = true
	a.SetCTAPhase(CTALoading)
	if a.CTAScale.Active || a.CTAErrorMix.Active {
		t.Fatal("ReducedMotion must snap CTA tweens")
	}
	a.SetPending(true, true)
	a.SetPending(false, false)
	if a.PendingAlpha.Active || a.PendingAlpha.Current != 0 {
		t.Fatalf("SetPending(false) must snap PendingAlpha to 0, got %+v", a.PendingAlpha)
	}

	// QuickChecking ambient pulse gated on TabOverview.
	a.ReducedMotion = false
	a.SetQuickPhase(QuickChecking)
	_, _, _ = a.advanceFrame(0.5, false, false)
	more, _, _ = a.advanceFrame(0.016, false, false)
	if more {
		t.Fatal("QuickChecking ambient timer must not run off TabOverview")
	}

	// WM_CLOSE hides instead of destroying; invalid TTF frees PrivateFontCollection cleanly.
	if pfc, fam := loadEmbeddedFontFamily([]byte("not a valid ttf")); pfc != 0 || fam != 0 {
		t.Fatalf("expected invalid TTF to return (0,0), got (%#x,%#x)", pfc, fam)
	}

	w, err := New(0, Callbacks{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()
	w.state.Anim.Visible = true
	if handled, res := w.handleLifecycleMsg(wmClose, 0, 0); !handled || res != 0 {
		t.Fatalf("wmClose must be handled returning 0, got (%v, %d)", handled, res)
	}
	if w.closed.Load() || w.hwnd.Load() == 0 {
		t.Fatal("wmClose must not destroy flyout window")
	}

	// Precision touchpad delta accumulation.
	w.state.SetTab(TabServers)
	neg60 := int16(-60)
	w.handleWheelMsg(uintptr(uint16(neg60)) << 16)
	if w.wheelAccum != -60 {
		t.Fatalf("wheelAccum = %d; want -60", w.wheelAccum)
	}
}
