//go:build windows

package flyout

import (
	"math"
	"time"
)

func (w *Window) syncTimer(needsMore bool, intervalMs uint32) {
	hwnd := w.hwnd.Load()
	if hwnd == 0 {
		return
	}
	if !needsMore || intervalMs == 0 {
		if w.timerRunning {
			procKillTimer.Call(hwnd, flyoutAnimTimerID)
			w.timerRunning = false
			w.timerMs = 0
		}
		return
	}
	if !w.timerRunning || w.timerMs != intervalMs {
		wasRunning := w.timerRunning
		if r, _, _ := procSetTimer.Call(hwnd, flyoutAnimTimerID, uintptr(intervalMs), 0); r != 0 {
			w.timerRunning = true
			w.timerMs = intervalMs
			if !wasRunning {
				w.lastTick = time.Now()
			}
		}
	}
}

func (w *Window) syncAuxTimers(now time.Time) {
	w.syncClockTimer(now)
	w.syncServersPingTimer()
}

func (w *Window) stopAllTimers() {
	w.syncTimer(false, 0)
	w.killClockTimer()
	w.killServersPingTimer()
	w.lastNotifiedServersTab = false
}

func (w *Window) syncClockTimer(now time.Time) {
	hwnd := w.hwnd.Load()
	if hwnd == 0 || w.closed.Load() || !w.state.Anim.Visible || w.state.Anim.Hiding {
		w.killClockTimer()
		return
	}
	delay, ok := w.state.NextCountdownDelay(now)
	if !ok {
		w.killClockTimer()
		return
	}
	intervalMs := uint32(delay.Milliseconds())
	if !w.clockTimerRunning || w.clockTimerMs != intervalMs {
		if r, _, _ := procSetTimer.Call(hwnd, flyoutClockTimerID, uintptr(intervalMs), 0); r != 0 {
			w.clockTimerRunning = true
			w.clockTimerMs = intervalMs
		}
	}
}

func (w *Window) killClockTimer() {
	if !w.clockTimerRunning {
		return
	}
	if hwnd := w.hwnd.Load(); hwnd != 0 {
		procKillTimer.Call(hwnd, flyoutClockTimerID)
	}
	w.clockTimerRunning = false
	w.clockTimerMs = 0
}

func (w *Window) syncServersPingTimer() {
	hwnd := w.hwnd.Load()
	active := hwnd != 0 && !w.closed.Load() && w.state.Anim.Visible && !w.state.Anim.Hiding && w.state.ActiveTab == TabServers
	if !active {
		w.killServersPingTimer()
		w.lastNotifiedServersTab = false
		return
	}
	if !w.serversPingTimerRunning {
		if r, _, _ := procSetTimer.Call(hwnd, flyoutServersPingTimerID, uintptr(ServersPingIntervalMs), 0); r != 0 {
			w.serversPingTimerRunning = true
		}
	}
	if !w.lastNotifiedServersTab {
		w.lastNotifiedServersTab = true
		w.notifyServersShown()
	}
}

func (w *Window) killServersPingTimer() {
	if !w.serversPingTimerRunning {
		return
	}
	if hwnd := w.hwnd.Load(); hwnd != 0 {
		procKillTimer.Call(hwnd, flyoutServersPingTimerID)
	}
	w.serversPingTimerRunning = false
}

func (w *Window) notifyServersShown() {
	if fn := w.state.CB.OnServersShown; fn != nil {
		go func() {
			defer func() { _ = recover() }()
			fn()
		}()
	}
}

func (w *Window) stepTimer(dtSec float64) bool {
	return w.stepTimerSplit(dtSec, dtSec)
}

func (w *Window) stepTimerSplit(visualDtSec, holdDtSec float64) bool {
	quickTabActive := w.state.ActiveTab == TabOverview
	busy := w.state.Snap.State == "scanning" || (quickTabActive && isUpdateBusy(w.state.Snap.UpdateState))
	needsMore, intervalMs, needsPaint := w.state.Anim.advanceFrameSplit(visualDtSec, holdDtSec, busy, quickTabActive)
	w.state.ScrollY = float32(w.state.Anim.ScrollY.Current)
	if w.state.Anim.HideDone() {
		w.finishHide()
		return false
	}
	w.applyWindowTransform()
	if !w.state.Anim.Visible {
		w.syncTimer(false, 0)
		return false
	}
	w.syncTimer(needsMore, intervalMs)
	return needsPaint
}

func (w *Window) handleTimerTick(wParam uintptr) {
	switch wParam {
	case flyoutAnimTimerID:
		now := time.Now()
		rawDt := now.Sub(w.lastTick).Seconds()
		w.lastTick = now
		visualDt := rawDt
		if visualDt < 0.001 {
			visualDt = 0.001
		} else if visualDt > 0.050 {
			visualDt = 0.050
		}
		// Allow one-shot CTA/QuickCheck hold timers (1.1-1.8s) to advance by
		// real elapsed time so confirmation badges expire on schedule.
		maxHoldDt := math.Max(0.050, float64(w.timerMs)/1000.0+0.100)
		holdDt := rawDt
		if holdDt < 0.001 {
			holdDt = 0.001
		} else if holdDt > maxHoldDt {
			holdDt = maxHoldDt
		}
		if w.stepTimerSplit(visualDt, holdDt) {
			w.repaintNow()
		}
	case flyoutClockTimerID:
		now := time.Now()
		w.syncClockTimer(now)
		if cur := w.state.FormatNextCheck(now); cur != w.lastClockText {
			w.lastClockText = cur
			w.repaintNow()
		}
	case flyoutServersPingTimerID:
		if w.state.Anim.Visible && !w.state.Anim.Hiding && !w.closed.Load() && w.state.ActiveTab == TabServers {
			w.notifyServersShown()
		} else {
			w.syncServersPingTimer()
		}
	}
}

func (w *Window) kickAnimation() {
	if !w.state.Anim.Visible || w.closed.Load() {
		return
	}
	w.lastTick = time.Now()
	w.stepTimer(0)
	if !w.state.Anim.Visible {
		return
	}
	w.syncAuxTimers(w.lastTick)
	w.repaintNow()
}
