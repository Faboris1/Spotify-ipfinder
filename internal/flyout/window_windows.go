//go:build windows

package flyout

import (
	"fmt"
	"math"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Window hosts the native Win32 Spotify Encore Dark tray flyout.
type Window struct {
	hwnd                    atomic.Uintptr
	prevFg                  uintptr
	state                   *State
	dpi                     int
	scale                   float64
	anchorX                 int32
	anchorY                 int32
	baseX                   int32
	baseY                   int32
	winW                    int
	winH                    int
	timerRunning            bool
	timerMs                 uint32
	clockTimerRunning       bool
	clockTimerMs            uint32
	lastClockText           string
	serversPingTimerRunning bool
	lastNotifiedServersTab  bool
	tracking                bool
	confirmDepth            int
	inReleaseCapture        bool
	wheelAccum              int
	lastMouseX              float32
	lastMouseY              float32
	appliedAlpha            int
	appliedX                int32
	appliedY                int32
	appliedW                int
	appliedH                int
	backbuf                 *dibBuffer
	hIconSm                 uintptr
	hIconBig                uintptr
	iconDPI                 int
	lastTick                time.Time
	lastDeactivateHide      time.Time
	closed                  atomic.Bool
}

// New creates a hidden native Win32 flyout window wired to cb.
func New(ownerHwnd uintptr, cb Callbacks) (*Window, error) {
	EnableDPIAwareness()
	if err := ensureGDIPlus(); err != nil {
		return nil, err
	}
	if err := registerFlyoutClass(); err != nil {
		return nil, err
	}
	w := &Window{
		dpi:          96,
		scale:        1.0,
		winW:         int(LogicalWidth),
		winH:         int(LogicalHeight),
		appliedAlpha: -1,
	}
	w.state = NewState(w.wrapCallbacks(cb))
	w.state.isClosed = w.closed.Load
	w.refreshReducedMotion()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	cls, _ := syscall.UTF16PtrFromString(flyoutClassName)
	title, _ := syscall.UTF16PtrFromString("Spotify-ipfinder")
	hwnd, _, callErr := procCreateWindowExW.Call(
		wsExToolWindow|wsExTopmost|wsExLayered,
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(title)),
		wsPopup,
		0, 0, uintptr(w.winW), uintptr(w.winH),
		ownerHwnd, 0, hInst, 0,
	)
	runtime.KeepAlive(cls)
	runtime.KeepAlive(title)
	if hwnd == 0 {
		return nil, fmt.Errorf("CreateWindowExW failed: %v", callErr)
	}
	w.hwnd.Store(hwnd)
	activeFlyouts.Store(hwnd, w)
	applyDWMChrome(hwnd)
	w.updateDPI(queryWindowDPI(hwnd))
	if cb.Snapshot != nil {
		w.state.SyncSnapshot(cb.Snapshot())
	}
	return w, nil
}

func (w *Window) wrapCallbacks(cb Callbacks) Callbacks {
	origHide := cb.Hide
	cb.Hide = func() {
		w.Hide()
		if origHide != nil {
			origHide()
		}
	}
	origConfirm := cb.Confirm
	if origConfirm != nil {
		cb.Confirm = func(title, msg string) bool {
			if w.closed.Load() {
				return false
			}
			if w.state.ClearPressed() {
				w.kickAnimation()
			}
			w.confirmDepth++
			defer func() {
				w.confirmDepth--
				if !w.closed.Load() && w.state.Anim.Visible {
					if hwnd := w.hwnd.Load(); hwnd != 0 {
						procSetForegroundWindow.Call(hwnd)
					}
				}
			}()
			return origConfirm(title, msg)
		}
	}
	return cb
}

// Toggle shows the flyout near (anchorX, anchorY) if hidden, or hides it if visible.
func (w *Window) Toggle(anchorX, anchorY int32) {
	if w == nil || w.closed.Load() || w.hwnd.Load() == 0 {
		return
	}
	if w.state.Anim.Hiding || (!w.lastDeactivateHide.IsZero() && time.Since(w.lastDeactivateHide) < 250*time.Millisecond) {
		return
	}
	if w.state.Anim.Visible {
		w.Hide()
		return
	}
	w.Show(anchorX, anchorY)
}

func (w *Window) reanchor() float32 {
	work := queryWorkArea(w.anchorX, w.anchorY)
	bx, by, enterDY := ComputeAnchorRect(work, float32(w.anchorX), float32(w.anchorY), float32(w.winW), float32(w.winH), float32(float64(WorkAreaMargin)*w.scale))
	w.baseX, w.baseY = bx, by
	return enterDY
}

// Show positions, updates, and smoothly animates the flyout into view.
func (w *Window) Show(anchorX, anchorY int32) {
	if w == nil || w.closed.Load() {
		return
	}
	hwnd := w.hwnd.Load()
	if hwnd == 0 {
		return
	}
	if !w.state.Anim.Visible {
		w.prevFg, _, _ = procGetForegroundWindow.Call()
	}
	w.anchorX = anchorX
	w.anchorY = anchorY
	w.refreshReducedMotion()
	if w.state.CB.Snapshot != nil {
		w.state.SyncSnapshot(w.state.CB.Snapshot())
	}
	w.updateDPI(queryMonitorDPI(anchorX, anchorY, hwnd))
	enterDY := w.reanchor()
	w.state.Anim.StartShow(enterDY)
	w.lastTick = time.Now()
	w.applyWindowTransform()
	procShowWindow.Call(hwnd, swShow)
	procSetForegroundWindow.Call(hwnd)
	w.repaintNow()
	w.stepTimer(0)
	w.syncAuxTimers(w.lastTick)
	if fn := w.state.CB.OnShown; fn != nil {
		go func() {
			defer func() { _ = recover() }()
			fn()
		}()
	}
}

// Hide smoothly dismisses the flyout (or hides immediately under ReducedMotion).
func (w *Window) Hide() {
	if w == nil || w.closed.Load() || w.hwnd.Load() == 0 {
		return
	}
	if !w.state.Anim.Visible {
		return
	}
	w.state.Anim.StartHide()
	w.killClockTimer()
	w.killServersPingTimer()
	w.lastNotifiedServersTab = false
	if w.state.Anim.HideDone() {
		w.finishHide()
		return
	}
	w.lastTick = time.Now()
	w.syncTimer(true, FrameIntervalActiveMs)
}

func (w *Window) finishHide() {
	w.state.Anim.ClearHideDone()
	w.tracking = false
	w.wheelAccum = 0
	w.state.ResetInteraction()
	w.stopAllTimers()
	w.appliedAlpha = -1
	w.appliedW, w.appliedH = 0, 0
	w.freeBackbuf()
	hwnd := w.hwnd.Load()
	if hwnd != 0 {
		procShowWindow.Call(hwnd, swHide)
	}
	if w.prevFg != 0 && w.prevFg != hwnd {
		if ok, _, _ := procIsWindow.Call(w.prevFg); ok != 0 {
			if vis, _, _ := procIsWindowVisible.Call(w.prevFg); vis != 0 {
				procSetForegroundWindow.Call(w.prevFg)
			}
		}
		w.prevFg = 0
	}
}

// Refresh schedules a thread-safe snapshot reload and repaint from any goroutine.
func (w *Window) Refresh() {
	if w == nil || w.closed.Load() {
		return
	}
	if hwnd := w.hwnd.Load(); hwnd != 0 {
		procPostMessageW.Call(hwnd, wmFlyoutRefresh, 0, 0)
	}
}

// Close stops timers and destroys the native flyout window.
func (w *Window) Close() {
	if w == nil || w.closed.Swap(true) {
		return
	}
	w.stopAllTimers()
	w.freeBackbuf()
	if hwnd := w.hwnd.Swap(0); hwnd != 0 {
		procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, 0)
		procSendMessageW.Call(hwnd, wmSetIcon, iconBig, 0)
		w.destroyWindowIcons()
		activeFlyouts.Delete(hwnd)
		procDestroyWindow.Call(hwnd)
	} else {
		w.destroyWindowIcons()
	}
}

func (w *Window) updateDPI(dpi int) {
	if dpi <= 0 {
		dpi = 96
	}
	w.dpi = dpi
	w.scale = float64(dpi) / 96.0
	w.winW = int(math.Round(float64(LogicalWidth) * w.scale))
	w.winH = int(math.Round(float64(LogicalHeight) * w.scale))
	w.applyWindowIcons(dpi)
}

func (w *Window) refreshReducedMotion() {
	var animEnabled uint32 = 1
	r, _, _ := procSystemParametersInfoW.Call(spiGetClientAreaAnim, 0, uintptr(unsafe.Pointer(&animEnabled)), 0)
	runtime.KeepAlive(&animEnabled)
	if r != 0 {
		w.state.SetReducedMotion(animEnabled == 0)
	}
}

func (w *Window) applyWindowTransform() {
	hwnd := w.hwnd.Load()
	if hwnd == 0 {
		return
	}
	alpha := int(math.Round(Clamp01(w.state.Anim.WinAlpha.Current/255.0) * 255))
	if alpha != w.appliedAlpha {
		procSetLayeredWindowAttrs.Call(hwnd, 0, uintptr(byte(alpha)), lwaAlpha)
		w.appliedAlpha = alpha
	}
	dy := int32(math.Round(w.state.Anim.WinDY.Current * w.scale))
	posX, posY, ww, wh := w.baseX, w.baseY+dy, w.winW, w.winH
	if posX != w.appliedX || posY != w.appliedY || ww != w.appliedW || wh != w.appliedH {
		w.appliedX, w.appliedY, w.appliedW, w.appliedH = posX, posY, ww, wh
		procSetWindowPos.Call(hwnd, hwndTopmost, uintptr(int64(posX)), uintptr(int64(posY)), uintptr(ww), uintptr(wh), swpNoActivate)
	}
}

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
	quickTabActive := w.state.ActiveTab == TabOverview
	busy := w.state.Snap.State == "scanning" || (quickTabActive && isUpdateBusy(w.state.Snap.UpdateState))
	needsMore, intervalMs, needsPaint := w.state.Anim.advanceFrame(dtSec, busy, quickTabActive)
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

func (w *Window) repaintNow() {
	if hwnd := w.hwnd.Load(); hwnd != 0 {
		procInvalidateRect.Call(hwnd, 0, 0)
		procUpdateWindow.Call(hwnd)
	}
}

func (w *Window) handleRefresh() {
	if w.state.CB.Snapshot != nil {
		w.state.SyncSnapshot(w.state.CB.Snapshot())
	}
	hwnd := w.hwnd.Load()
	if hwnd == 0 {
		return
	}
	if vis, _, _ := procIsWindowVisible.Call(hwnd); vis != 0 {
		w.stepTimer(0)
		w.syncAuxTimers(time.Now())
		w.repaintNow()
		return
	}
	w.state.Anim.ExpireTransient()
}

func (w *Window) handleMessage(msg uint32, wParam, lParam uintptr) uintptr {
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
			cur, _, _ := procLoadCursorW.Call(0, idcHand)
			procSetCursor.Call(cur)
			return 1
		}
	case wmMouseMove, wmMouseLeave, wmLButtonDown, wmLButtonUp, wmMouseWheel:
		return w.handleMouse(msg, wParam, lParam)
	case wmKeyDown:
		return w.handleKeyDown(wParam)
	}
	r, _, _ := procDefWindowProcW.Call(w.hwnd.Load(), uintptr(msg), wParam, lParam)
	return r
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
		w.refreshReducedMotion()
		if w.state.Anim.Visible {
			w.stepTimer(0)
			w.repaintNow()
		}
		return true, 0
	case wmDpiChanged:
		newDPI := int(uint16(wParam & 0xFFFF))
		if newDPI != w.dpi {
			w.appliedW, w.appliedH = 0, 0
		}
		w.updateDPI(newDPI)
		w.reanchor()
		if w.state.Anim.Visible {
			w.applyWindowTransform()
			w.repaintNow()
		}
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
			w.lastClockText = w.state.FormatNextCheck(now)
			if buf.paint(w.scale, w.state, now) == nil {
				procBitBlt.Call(hdc, 0, 0, uintptr(w.winW), uintptr(w.winH), buf.hdcMem, 0, 0, srcCopy)
			}
		}
	}
	procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	runtime.KeepAlive(&ps)
}

func (w *Window) handleTimerTick(wParam uintptr) {
	switch wParam {
	case flyoutAnimTimerID:
		now := time.Now()
		dt := now.Sub(w.lastTick).Seconds()
		w.lastTick = now
		if dt < 0.001 {
			dt = 0.001
		} else if dt > 0.050 {
			dt = 0.050
		}
		if w.stepTimer(dt) {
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

func (w *Window) handleMouse(msg uint32, wParam, lParam uintptr) uintptr {
	if w.confirmDepth > 0 {
		if msg == wmMouseLeave {
			w.tracking = false
			if w.state.HandleMouseMove(-1000, -1000, w.scale) {
				w.kickAnimation()
			}
		}
		return 0
	}
	x := float32(int16(lParam & 0xFFFF))
	y := float32(int16((lParam >> 16) & 0xFFFF))
	switch msg {
	case wmMouseMove:
		w.lastMouseX, w.lastMouseY = x, y
		if !w.tracking {
			tme := trackMouseEventData{cbSize: uint32(unsafe.Sizeof(trackMouseEventData{})), dwFlags: tmeLeave, hwndTrack: w.hwnd.Load()}
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			runtime.KeepAlive(&tme)
			w.tracking = true
		}
		if w.state.HandleMouseMove(x, y, w.scale) {
			w.kickAnimation()
		}
	case wmMouseLeave:
		w.tracking = false
		if w.state.HandleMouseMove(-1000, -1000, w.scale) {
			w.kickAnimation()
		}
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

func (w *Window) handleWheelMsg(wParam uintptr) {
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

func (w *Window) handleKeyDown(wParam uintptr) uintptr {
	if w.confirmDepth > 0 {
		return 0
	}
	shift, _, _ := procGetKeyState.Call(vkShift)
	key := mapVK(wParam, int16(shift) < 0)
	if w.state.HandleKey(key) {
		w.kickAnimation()
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(w.hwnd.Load(), wmKeyDown, wParam, 0)
	return r
}

func (w *Window) kickAnimation() {
	if !w.state.Anim.Visible || w.closed.Load() {
		return
	}
	w.lastTick = time.Now()
	w.stepTimer(0)
	w.syncAuxTimers(w.lastTick)
	w.repaintNow()
}
