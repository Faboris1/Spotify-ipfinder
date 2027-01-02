//go:build windows

package flyout

import (
	"runtime"
	"time"
	"unsafe"
)

func (w *Window) repaintNow() {
	if hwnd := w.hwnd.Load(); hwnd != 0 {
		procInvalidateRect.Call(hwnd, 0, 0)
		procUpdateWindow.Call(hwnd)
	}
}

func (w *Window) handleRefresh() {
	if w.closed.Load() || w.hwnd.Load() == 0 {
		return
	}
	if w.state.CB.Snapshot != nil {
		w.state.SyncSnapshot(w.state.CB.Snapshot())
	}
	hwnd := w.hwnd.Load()
	if hwnd == 0 || w.closed.Load() {
		return
	}
	if vis, _, _ := procIsWindowVisible.Call(hwnd); vis != 0 {
		w.stepTimer(0)
		if !w.state.Anim.Visible {
			return
		}
		w.syncAuxTimers(time.Now())
		w.repaintNow()
		return
	}
	w.state.Anim.ExpireTransient()
}

func (w *Window) handleMessage(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	if handled, res := w.handleLifecycleMsg(msg, wParam, lParam); handled {
		return res
	}
	switch msg {
	case wmPaint:
		w.handlePaint()
		return 0
	case wmTimer:
		w.handleTimerTick(wParam)
		return 0
	case wmSetCursor:
		if uint16(lParam&0xFFFF) == htClient && w.state.Hovered != ControlNone {
			cur := cursorHand
			if cur == 0 {
				cur, _, _ = procLoadCursorW.Call(0, idcHand)
			}
			procSetCursor.Call(cur)
			return 1
		}
	case wmMouseMove, wmMouseLeave, wmLButtonDown, wmLButtonUp, wmMouseWheel:
		return w.handleMouse(msg, wParam, lParam)
	case wmKeyDown:
		return w.handleKeyDown(hwnd, wParam)
	}
	return defWindowProc(hwnd, msg, wParam, lParam)
}

func (w *Window) handleDestroyMsg() {
	w.closed.Store(true)
	w.stopAllTimers()
	w.freeBackbuf()
	w.destroyWindowIcons()
	if hwnd := w.hwnd.Swap(0); hwnd != 0 {
		activeFlyouts.Delete(hwnd)
	}
}

func (w *Window) handleLifecycleMsg(msg uint32, wParam, _ uintptr) (bool, uintptr) {
	switch msg {
	case wmEraseBkgnd:
		return true, 1
	case wmFlyoutRefresh:
		w.handleRefresh()
		return true, 0
	case wmSettingChange:
		w.handleSettingChange()
		return true, 0
	case wmDpiChanged:
		w.handleDPIChanged(int(uint16(wParam & 0xFFFF)))
		return true, 0
	case wmActivate:
		if uint16(wParam&0xFFFF) == waInactive && w.confirmDepth == 0 && w.state.Anim.Visible && !w.state.Anim.Hiding {
			w.prevFg = 0
			w.lastDeactivateHide = time.Now()
			w.Hide()
		}
		return true, 0
	case wmCaptureChanged:
		if !w.inReleaseCapture && w.state.ClearPressed() {
			w.kickAnimation()
		}
		return true, 0
	case wmClose:
		w.Hide()
		return true, 0
	case wmDestroy:
		w.handleDestroyMsg()
		return true, 0
	}
	return false, 0
}

func (w *Window) handleSettingChange() {
	w.refreshReducedMotion()
	if w.state.Anim.Visible {
		w.stepTimer(0)
		if w.state.Anim.Visible {
			w.repaintNow()
		}
	}
}

func (w *Window) handleDPIChanged(newDPI int) {
	if newDPI != w.dpi {
		w.appliedW, w.appliedH = 0, 0
	}
	w.updateDPI(newDPI)
	w.reanchor()
	if w.state.Anim.Visible {
		w.applyWindowTransform()
		w.repaintNow()
	}
}

func (w *Window) ensureBackbuf() (*dibBuffer, error) {
	if w.backbuf != nil && w.backbuf.width == w.winW && w.backbuf.height == w.winH {
		return w.backbuf, nil
	}
	w.freeBackbuf()
	buf, err := newDIBBuffer(w.winW, w.winH)
	if err != nil {
		return nil, err
	}
	w.backbuf = buf
	return buf, nil
}

func (w *Window) freeBackbuf() {
	if w.backbuf != nil {
		w.backbuf.close()
		w.backbuf = nil
	}
}

func (w *Window) handlePaint() {
	hwnd := w.hwnd.Load()
	if hwnd == 0 {
		return
	}
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc != 0 {
		if buf, err := w.ensureBackbuf(); err == nil {
			now := time.Now()
			if w.state.ActiveTab == TabOverview {
				w.lastClockText = w.state.FormatNextCheck(now)
			}
			if buf.paint(w.scale, w.state, now) == nil {
				procBitBlt.Call(hdc, 0, 0, uintptr(w.winW), uintptr(w.winH), buf.hdcMem, 0, 0, srcCopy)
			}
		}
	}
	procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	runtime.KeepAlive(&ps)
}

func (w *Window) handleMouse(msg uint32, wParam, lParam uintptr) uintptr {
	if w.confirmDepth > 0 || w.state.Anim.Hiding {
		if msg == wmMouseLeave {
			w.clearHoverOnLeave()
		}
		return 0
	}
	x := float32(int16(lParam & 0xFFFF))
	y := float32(int16((lParam >> 16) & 0xFFFF))
	switch msg {
	case wmMouseMove:
		w.handleMouseMoveMsg(x, y)
	case wmMouseLeave:
		w.clearHoverOnLeave()
	case wmLButtonDown:
		w.inReleaseCapture = false
		procSetCapture.Call(w.hwnd.Load())
		if w.state.HandleMouseDown(x, y, w.scale) {
			w.kickAnimation()
		}
	case wmLButtonUp:
		w.releaseCapture()
		if w.state.HandleMouseUp(x, y, w.scale) {
			w.kickAnimation()
		}
	case wmMouseWheel:
		w.handleWheelMsg(wParam)
	}
	return 0
}

func (w *Window) handleMouseMoveMsg(x, y float32) {
	w.lastMouseX, w.lastMouseY = x, y
	if !w.tracking {
		tme := trackMouseEventData{cbSize: uint32(unsafe.Sizeof(trackMouseEventData{})), dwFlags: tmeLeave, hwndTrack: w.hwnd.Load()}
		ok, _, _ := procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
		runtime.KeepAlive(&tme)
		w.tracking = ok != 0
	}
	if w.state.HandleMouseMove(x, y, w.scale) {
		w.kickAnimation()
	}
}

func (w *Window) clearHoverOnLeave() {
	w.tracking = false
	if w.state.HandleMouseMove(-1000, -1000, w.scale) {
		w.kickAnimation()
	}
}

func (w *Window) handleWheelMsg(wParam uintptr) {
	if w.state.ActiveTab != TabServers {
		w.wheelAccum = 0
		return
	}
	delta := int(int16((wParam >> 16) & 0xFFFF))
	if delta == 0 {
		return
	}
	if w.wheelAccum != 0 && (delta > 0) != (w.wheelAccum > 0) {
		w.wheelAccum = 0
	}
	w.wheelAccum += delta
	notches := w.wheelAccum / 120
	if notches == 0 {
		return
	}
	w.wheelAccum -= notches * 120
	if w.state.HandleWheel(notches) {
		w.state.HandleMouseMove(w.lastMouseX, w.lastMouseY, w.scale)
		w.kickAnimation()
	}
}

func (w *Window) releaseCapture() {
	w.inReleaseCapture = true
	defer func() { w.inReleaseCapture = false }()
	procReleaseCapture.Call()
}

func (w *Window) handleKeyDown(hwnd, wParam uintptr) uintptr {
	if w.confirmDepth > 0 || w.state.Anim.Hiding {
		return 0
	}
	shift, _, _ := procGetKeyState.Call(vkShift)
	key := mapVK(wParam, int16(shift) < 0)
	if w.state.HandleKey(key) {
		w.kickAnimation()
		return 0
	}
	return defWindowProc(hwnd, wmKeyDown, wParam, 0)
}
