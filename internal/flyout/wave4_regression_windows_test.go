//go:build windows

package flyout

import (
	"runtime"
	"testing"
	"time"
)

func TestWave4HoldTimerExpiresOnFirstWakeup(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	w, err := New(0, Callbacks{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()

	w.state.Anim.Visible = true
	w.state.Anim.SetCTAPhase(CTASuccess)
	w.state.Anim.SetQuickPhase(QuickOK)
	// Fast-forward past initial pop/fade into static hold.
	w.stepTimer(0.250)
	if !w.timerRunning || w.timerMs < 1000 {
		t.Fatalf("expected one-shot hold timer >=1000ms, got running=%v ms=%d", w.timerRunning, w.timerMs)
	}
	// Simulate Win32 firing WM_TIMER after the full hold interval.
	w.lastTick = time.Now().Add(-time.Duration(w.timerMs) * time.Millisecond)
	w.handleTimerTick(flyoutAnimTimerID)
	if w.state.Anim.CTAPhase != CTAIdle {
		t.Fatalf("[C-2] expected CTASuccess to expire in 1 wakeup, still %v (elapsed=%.3f)", w.state.Anim.CTAPhase, w.state.Anim.CTAElapsed)
	}

	// Settle CTASuccess->CTAIdle fade, then fire the remaining QuickOK hold wakeup.
	w.stepTimer(0.200)
	if w.timerRunning && w.timerMs > 0 {
		w.lastTick = time.Now().Add(-time.Duration(w.timerMs) * time.Millisecond)
		w.handleTimerTick(flyoutAnimTimerID)
	}
	if w.state.Anim.QuickPhase != QuickIdle {
		t.Fatalf("[C-2] expected QuickOK to expire cleanly, still %v (elapsed=%.3f)", w.state.Anim.QuickPhase, w.state.Anim.QuickElapsed)
	}
}

func TestWave4InputBlockedWhileHidingAndIdempotentClose(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	scans := 0
	w, err := New(0, Callbacks{ScanNow: func() { scans++ }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()

	w.state.Anim.Visible = true
	w.state.Anim.Hiding = true
	w.handleMessage(w.hwnd.Load(), wmKeyDown, '2', 0)
	if w.state.ActiveTab != TabOverview {
		t.Fatalf("[M1] expected keyboard input blocked while hiding, switched to tab %d", w.state.ActiveTab)
	}
	w.handleMessage(w.hwnd.Load(), wmLButtonDown, 0, rectCenterLParam(w.state.Layout().PrimaryCTA, 1.0))
	w.handleMessage(w.hwnd.Load(), wmLButtonUp, 0, rectCenterLParam(w.state.Layout().PrimaryCTA, 1.0))
	if scans != 0 {
		t.Fatalf("[M1] expected mouse input blocked while hiding, got %d scans", scans)
	}

	// [H-01] gpGraphics.close() must be safe when called twice or on nil.
	buf, err := newDIBBuffer(64, 64)
	if err != nil {
		t.Fatalf("newDIBBuffer: %v", err)
	}
	gp, err := newGPGraphics(buf.hdcMem, 1.0)
	if err != nil {
		buf.close()
		t.Fatalf("newGPGraphics: %v", err)
	}
	f400 := gp.getFont(FontSizeBody, 400)
	f500 := gp.getFont(FontSizeBody, 500)
	if f400 == 0 || f400 != f500 {
		t.Fatalf("[M-03] expected weight 500 to normalize to 400 cache entry, got %v vs %v", f400, f500)
	}
	gp.close()
	gp.close()
	var nilGP *gpGraphics
	nilGP.close()
	buf.close()
}

func TestWave4WndProcPanicRecovery(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	shouldPanic := false
	w, err := New(0, Callbacks{
		Snapshot: func() Snapshot {
			if shouldPanic {
				panic("boom in snapshot callback")
			}
			return Snapshot{}
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()

	// [H2] Direct wndProc call must recover panic instead of crashing process.
	shouldPanic = true
	_ = wndProc(w.hwnd.Load(), wmFlyoutRefresh, 0, 0)
}
