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
// Toggle, Show, Hide, and Close must be called on the UI thread that created
// the window. Refresh is safe to call from any goroutine.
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

	hwnd, err := createFlyoutHWND(ownerHwnd, w.winW, w.winH)
	if err != nil {
		return nil, err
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

func createFlyoutHWND(ownerHwnd uintptr, width, height int) (uintptr, error) {
	hInst, _, _ := procGetModuleHandleW.Call(0)
	cls, _ := syscall.UTF16PtrFromString(flyoutClassName)
	title, _ := syscall.UTF16PtrFromString("Spotify-ipfinder")
	hwnd, _, callErr := procCreateWindowExW.Call(
		wsExToolWindow|wsExTopmost|wsExLayered,
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(title)),
		wsPopup,
		0, 0, uintptr(width), uintptr(height),
		ownerHwnd, 0, hInst, 0,
	)
	runtime.KeepAlive(cls)
	runtime.KeepAlive(title)
	if hwnd == 0 {
		return 0, fmt.Errorf("CreateWindowExW failed: %v", callErr)
	}
	return hwnd, nil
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
			w.state.ClearPressed()
			// Always kick animation so release spring-back & focus ring render
			// before the modal MessageBoxW blocks the UI message pump.
			if w.state.Anim.Visible {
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
// Must be called on the UI thread.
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
// Must be called on the UI thread.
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
	w.revealHWND(hwnd)
	w.stepTimer(0)
	if w.state.Anim.Visible {
		w.syncAuxTimers(w.lastTick)
	}
	if fn := w.state.CB.OnShown; fn != nil {
		go func() {
			defer func() { _ = recover() }()
			fn()
		}()
	}
}

func (w *Window) revealHWND(hwnd uintptr) {
	if w.state.Anim.ReducedMotion {
		// Paint backbuffer at alpha 0 first to avoid a 1-frame stale flash.
		procSetLayeredWindowAttrs.Call(hwnd, 0, 0, lwaAlpha)
		w.appliedAlpha = 0
		w.applyWindowPosOnly(hwnd)
		procShowWindow.Call(hwnd, swShow)
		w.repaintNow()
		w.applyWindowTransform()
		procSetForegroundWindow.Call(hwnd)
		return
	}
	w.applyWindowTransform()
	procShowWindow.Call(hwnd, swShow)
	procSetForegroundWindow.Call(hwnd)
	w.repaintNow()
}

// Hide smoothly dismisses the flyout (or hides immediately under ReducedMotion).
// Must be called on the UI thread.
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
// Must be called on the UI thread.
func (w *Window) Close() {
	if w == nil || w.closed.Swap(true) {
		return
	}
	w.stopAllTimers()
	w.freeBackbuf()
	if hwnd := w.hwnd.Load(); hwnd != 0 {
		// Clear HICON pointers before zeroing w.hwnd and deleting activeFlyouts
		// so the synchronous WM_SETICON reaches DefWindowProcW with a valid hwnd.
		procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, 0)
		procSendMessageW.Call(hwnd, wmSetIcon, iconBig, 0)
		w.hwnd.Swap(0)
		activeFlyouts.Delete(hwnd)
		w.destroyWindowIcons()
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

func (w *Window) applyWindowPosOnly(hwnd uintptr) {
	dy := int32(math.Round(w.state.Anim.WinDY.Current * w.scale))
	posX, posY, ww, wh := w.baseX, w.baseY+dy, w.winW, w.winH
	if posX != w.appliedX || posY != w.appliedY || ww != w.appliedW || wh != w.appliedH {
		w.appliedX, w.appliedY, w.appliedW, w.appliedH = posX, posY, ww, wh
		procSetWindowPos.Call(hwnd, hwndTopmost, uintptr(int64(posX)), uintptr(int64(posY)), uintptr(ww), uintptr(wh), swpNoActivate)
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
	w.applyWindowPosOnly(hwnd)
}
