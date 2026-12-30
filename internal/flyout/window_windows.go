//go:build windows

package flyout

import (
	"fmt"
	"math"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	modUser32   = syscall.NewLazyDLL("user32.dll")
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modGdi32    = syscall.NewLazyDLL("gdi32.dll")
	modDwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	modShcore   = syscall.NewLazyDLL("shcore.dll")

	procRegisterClassExW              = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW               = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow                 = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW                = modUser32.NewProc("DefWindowProcW")
	procShowWindow                    = modUser32.NewProc("ShowWindow")
	procSetWindowPos                  = modUser32.NewProc("SetWindowPos")
	procSetLayeredWindowAttrs         = modUser32.NewProc("SetLayeredWindowAttributes")
	procSetForegroundWindow           = modUser32.NewProc("SetForegroundWindow")
	procGetForegroundWindow           = modUser32.NewProc("GetForegroundWindow")
	procIsWindow                      = modUser32.NewProc("IsWindow")
	procIsWindowVisible               = modUser32.NewProc("IsWindowVisible")
	procBeginPaint                    = modUser32.NewProc("BeginPaint")
	procEndPaint                      = modUser32.NewProc("EndPaint")
	procInvalidateRect                = modUser32.NewProc("InvalidateRect")
	procUpdateWindow                  = modUser32.NewProc("UpdateWindow")
	procPostMessageW                  = modUser32.NewProc("PostMessageW")
	procSetTimer                      = modUser32.NewProc("SetTimer")
	procKillTimer                     = modUser32.NewProc("KillTimer")
	procGetKeyState                   = modUser32.NewProc("GetKeyState")
	procTrackMouseEvent               = modUser32.NewProc("TrackMouseEvent")
	procSetCapture                    = modUser32.NewProc("SetCapture")
	procReleaseCapture                = modUser32.NewProc("ReleaseCapture")
	procLoadCursorW                   = modUser32.NewProc("LoadCursorW")
	procSetCursor                     = modUser32.NewProc("SetCursor")
	procMonitorFromPoint              = modUser32.NewProc("MonitorFromPoint")
	procGetMonitorInfoW               = modUser32.NewProc("GetMonitorInfoW")
	procGetDpiForWindow               = modUser32.NewProc("GetDpiForWindow")
	procSetProcessDpiAwarenessContext = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware            = modUser32.NewProc("SetProcessDPIAware")
	procSetProcessDpiAwareness        = modShcore.NewProc("SetProcessDpiAwareness")
	procGetDpiForMonitor              = modShcore.NewProc("GetDpiForMonitor")
	procSystemParametersInfoW         = modUser32.NewProc("SystemParametersInfoW")
	procGetModuleHandleW              = modKernel32.NewProc("GetModuleHandleW")
	procCreateCompatibleDC            = modGdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection              = modGdi32.NewProc("CreateDIBSection")
	procSelectObject                  = modGdi32.NewProc("SelectObject")
	procDeleteObject                  = modGdi32.NewProc("DeleteObject")
	procDeleteDC                      = modGdi32.NewProc("DeleteDC")
	procBitBlt                        = modGdi32.NewProc("BitBlt")
	procDwmSetWindowAttribute         = modDwmapi.NewProc("DwmSetWindowAttribute")

	flyoutClassOnce sync.Once
	flyoutClassErr  error
	dpiAwareOnce    sync.Once
	flyoutWndProc   = syscall.NewCallback(wndProc)
	activeFlyouts   sync.Map // map[uintptr]*Window
	flyoutClassName = "SpotifyIPFinderFlyoutWindow"
)

const (
	wsPopup        = 0x80000000
	wsExToolWindow = 0x00000080
	wsExTopmost    = 0x00000008
	wsExLayered    = 0x00080000
	csDropShadow   = 0x00020000
	swHide         = 0
	swShow         = 5
	swpNoZOrder    = 0x0004
	swpNoActivate  = 0x0010
	swpShowWindow  = 0x0040
	hwndTopmost    = ^uintptr(0)
	lwaAlpha       = 0x02

	wmDestroy        = 0x0002
	wmActivate       = 0x0006
	wmPaint          = 0x000F
	wmEraseBkgnd     = 0x0014
	wmSettingChange  = 0x001A
	wmSetCursor      = 0x0020
	wmKeyDown        = 0x0100
	wmTimer          = 0x0113
	wmMouseMove      = 0x0200
	wmLButtonDown    = 0x0201
	wmLButtonUp      = 0x0202
	wmMouseWheel     = 0x020A
	wmCaptureChanged = 0x0215
	wmMouseLeave     = 0x02A3
	wmDpiChanged     = 0x02E0
	wmApp            = 0x8000
	wmFlyoutRefresh  = wmApp + 11

	waInactive                      = 0
	htClient                        = 1
	tmeLeave                        = 0x00000002
	idcArrow                        = 32512
	idcHand                         = 32649
	monitorDefaultToNearest         = 2
	mdtEffectiveDPI                 = 0
	dpiAwarenessContextPerMonitorV2 = ^uintptr(3) // -4
	processPerMonitorDPIAware       = 2
	spiGetClientAreaAnim            = 0x1042
	flyoutAnimTimerID               = 1

	dwmwaUseImmersiveDarkMode   = 20
	dwmwaWindowCornerPreference = 33
	dwmwaBorderColor            = 34
	dwmwcpRound                 = 2

	vkTab    = 0x09
	vkReturn = 0x0D
	vkShift  = 0x10
	vkEscape = 0x1B
	vkSpace  = 0x20
	vkPrior  = 0x21
	vkNext   = 0x22
	vkEnd    = 0x23
	vkHome   = 0x24
	vkLeft   = 0x25
	vkUp     = 0x26
	vkRight  = 0x27
	vkDown   = 0x28
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type winRect struct {
	left, top, right, bottom int32
}

type monitorInfo struct {
	cbSize    uint32
	rcMonitor winRect
	rcWork    winRect
	dwFlags   uint32
}

type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     winRect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type trackMouseEventData struct {
	cbSize      uint32
	dwFlags     uint32
	hwndTrack   uintptr
	dwHoverTime uint32
}

// Window hosts the native Win32 Spotify Encore Dark tray flyout.
type Window struct {
	hwnd               uintptr
	ownerHwnd          uintptr
	prevFg             uintptr
	state              *State
	dpi                int
	scale              float64
	anchorX            int32
	anchorY            int32
	baseX              int32
	baseY              int32
	winW               int
	winH               int
	timerRunning       bool
	timerMs            uint32
	tracking           bool
	inConfirm          bool
	inReleaseCapture   bool
	appliedAlpha       int
	appliedX           int32
	appliedY           int32
	appliedW           int
	appliedH           int
	backbuf            *dibBuffer
	lastTick           time.Time
	lastDeactivateHide time.Time
	closed             bool
}

func registerFlyoutClass() error {
	flyoutClassOnce.Do(func() {
		hInst, _, _ := procGetModuleHandleW.Call(0)
		cls, err := syscall.UTF16PtrFromString(flyoutClassName)
		if err != nil {
			flyoutClassErr = err
			return
		}
		cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
		wc := wndClassExW{
			cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			style:         csDropShadow,
			lpfnWndProc:   flyoutWndProc,
			hInstance:     hInst,
			hCursor:       cursor,
			lpszClassName: cls,
		}
		atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if atom == 0 && callErr != syscall.Errno(1410) {
			flyoutClassErr = fmt.Errorf("RegisterClassExW failed: %v", callErr)
		}
	})
	return flyoutClassErr
}

// EnableDPIAwareness opts the process into Per-Monitor V2 DPI awareness,
// falling back to Per-Monitor v1 and system DPI awareness on older Windows.
func EnableDPIAwareness() {
	dpiAwareOnce.Do(func() {
		if procSetProcessDpiAwarenessContext.Find() == nil {
			if r, _, _ := procSetProcessDpiAwarenessContext.Call(dpiAwarenessContextPerMonitorV2); r != 0 {
				return
			}
		}
		if procSetProcessDpiAwareness.Find() == nil {
			if r, _, _ := procSetProcessDpiAwareness.Call(processPerMonitorDPIAware); r == 0 {
				return
			}
		}
		if procSetProcessDPIAware.Find() == nil {
			procSetProcessDPIAware.Call()
		}
	})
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
		ownerHwnd:    ownerHwnd,
		dpi:          96,
		scale:        1.0,
		winW:         int(LogicalWidth),
		winH:         int(LogicalHeight),
		appliedAlpha: -1,
	}
	wrapped := w.wrapCallbacks(cb)
	w.state = NewState(wrapped)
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
	if hwnd == 0 {
		return nil, fmt.Errorf("CreateWindowExW failed: %v", callErr)
	}
	w.hwnd = hwnd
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
			w.inConfirm = true
			defer func() { w.inConfirm = false }()
			return origConfirm(title, msg)
		}
	}
	return cb
}

// Toggle shows the flyout near (anchorX, anchorY) if hidden, or hides it if visible.
func (w *Window) Toggle(anchorX, anchorY int32) {
	if w == nil || w.closed || w.hwnd == 0 {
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
	if w == nil || w.closed || w.hwnd == 0 {
		return
	}
	w.prevFg, _, _ = procGetForegroundWindow.Call()
	w.anchorX = anchorX
	w.anchorY = anchorY
	w.refreshReducedMotion()
	if w.state.CB.Snapshot != nil {
		w.state.SyncSnapshot(w.state.CB.Snapshot())
	}
	w.updateDPI(queryMonitorDPI(anchorX, anchorY, w.hwnd))
	enterDY := w.reanchor()
	w.state.Anim.StartShow(enterDY)
	w.lastTick = time.Now()
	w.applyWindowTransform()
	procShowWindow.Call(w.hwnd, swShow)
	procSetForegroundWindow.Call(w.hwnd)
	w.repaintNow()
	w.stepTimer(0)
}

// Hide smoothly dismisses the flyout (or hides immediately under ReducedMotion).
func (w *Window) Hide() {
	if w == nil || w.closed || w.hwnd == 0 {
		return
	}
	if !w.state.Anim.Visible {
		return
	}
	w.state.Anim.StartHide()
	if w.state.Anim.HideDone() {
		w.finishHide()
		return
	}
	w.lastTick = time.Now()
	w.syncTimer(true, FrameIntervalActiveMs)
}

func (w *Window) finishHide() {
	w.syncTimer(false, 0)
	w.appliedAlpha = -1
	w.appliedW, w.appliedH = 0, 0
	w.freeBackbuf()
	procShowWindow.Call(w.hwnd, swHide)
	if w.prevFg != 0 && w.prevFg != w.hwnd {
		if ok, _, _ := procIsWindow.Call(w.prevFg); ok != 0 {
			procSetForegroundWindow.Call(w.prevFg)
		}
		w.prevFg = 0
	}
}

// Refresh schedules a thread-safe snapshot reload and repaint from any goroutine.
func (w *Window) Refresh() {
	if w == nil || w.closed || w.hwnd == 0 {
		return
	}
	procPostMessageW.Call(w.hwnd, wmFlyoutRefresh, 0, 0)
}

// Close stops timers and destroys the native flyout window.
func (w *Window) Close() {
	if w == nil || w.closed {
		return
	}
	w.closed = true
	w.syncTimer(false, 0)
	w.freeBackbuf()
	if w.hwnd != 0 {
		activeFlyouts.Delete(w.hwnd)
		procDestroyWindow.Call(w.hwnd)
		w.hwnd = 0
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
}

func (w *Window) refreshReducedMotion() {
	var animEnabled uint32 = 1
	r, _, _ := procSystemParametersInfoW.Call(spiGetClientAreaAnim, 0, uintptr(unsafe.Pointer(&animEnabled)), 0)
	if r != 0 {
		w.state.SetReducedMotion(animEnabled == 0)
	}
}

func (w *Window) applyWindowTransform() {
	alpha := int(math.Round(Clamp01(w.state.Anim.WinAlpha.Current/255.0) * 255))
	if alpha != w.appliedAlpha {
		procSetLayeredWindowAttrs.Call(w.hwnd, 0, uintptr(byte(alpha)), lwaAlpha)
		w.appliedAlpha = alpha
	}
	dy := int32(math.Round(w.state.Anim.WinDY.Current * w.scale))
	posX, posY, ww, wh := w.baseX, w.baseY+dy, w.winW, w.winH
	if posX != w.appliedX || posY != w.appliedY || ww != w.appliedW || wh != w.appliedH {
		w.appliedX, w.appliedY, w.appliedW, w.appliedH = posX, posY, ww, wh
		procSetWindowPos.Call(w.hwnd, hwndTopmost, uintptr(int64(posX)), uintptr(int64(posY)), uintptr(ww), uintptr(wh), swpNoActivate)
	}
}

func (w *Window) syncTimer(needsMore bool, intervalMs uint32) {
	if w.hwnd == 0 {
		return
	}
	if !needsMore || intervalMs == 0 {
		if w.timerRunning {
			procKillTimer.Call(w.hwnd, flyoutAnimTimerID)
			w.timerRunning = false
			w.timerMs = 0
		}
		return
	}
	if !w.timerRunning || w.timerMs != intervalMs {
		if r, _, _ := procSetTimer.Call(w.hwnd, flyoutAnimTimerID, uintptr(intervalMs), 0); r != 0 {
			w.timerRunning = true
			w.timerMs = intervalMs
		}
	}
}

func (w *Window) stepTimer(dtSec float64) {
	scanning := w.state.Snap.State == "scanning"
	needsMore, intervalMs := w.state.Anim.Advance(dtSec, scanning)
	w.state.ScrollY = float32(w.state.Anim.ScrollY.Current)
	if w.state.Anim.HideDone() {
		w.finishHide()
		return
	}
	w.applyWindowTransform()
	if !w.state.Anim.Visible {
		w.syncTimer(false, 0)
		return
	}
	w.syncTimer(needsMore, intervalMs)
}

func (w *Window) repaintNow() {
	procInvalidateRect.Call(w.hwnd, 0, 0)
	procUpdateWindow.Call(w.hwnd)
}

func (w *Window) handleRefresh() {
	if w.state.CB.Snapshot != nil {
		w.state.SyncSnapshot(w.state.CB.Snapshot())
	}
	if vis, _, _ := procIsWindowVisible.Call(w.hwnd); vis != 0 {
		w.stepTimer(0)
		w.repaintNow()
	}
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
	r, _, _ := procDefWindowProcW.Call(w.hwnd, uintptr(msg), wParam, lParam)
	return r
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
		w.stepTimer(0)
		w.repaintNow()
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
		if uint16(wParam&0xFFFF) == waInactive && !w.inConfirm && w.state.Anim.Visible && !w.state.Anim.Hiding {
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
	case wmDestroy:
		w.syncTimer(false, 0)
		w.freeBackbuf()
		activeFlyouts.Delete(w.hwnd)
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
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(w.hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc != 0 {
		if buf, err := w.ensureBackbuf(); err == nil {
			if paintStateToDC(buf.hdcMem, w.scale, w.state, time.Now()) == nil {
				procBitBlt.Call(hdc, 0, 0, uintptr(w.winW), uintptr(w.winH), buf.hdcMem, 0, 0, srcCopy)
			}
		}
	}
	procEndPaint.Call(w.hwnd, uintptr(unsafe.Pointer(&ps)))
}

func (w *Window) handleTimerTick(wParam uintptr) {
	if wParam != flyoutAnimTimerID {
		return
	}
	now := time.Now()
	dt := now.Sub(w.lastTick).Seconds()
	w.lastTick = now
	if dt < 0.001 {
		dt = 0.001
	} else if dt > 0.050 {
		dt = 0.050
	}
	w.stepTimer(dt)
	w.repaintNow()
}

func (w *Window) handleMouse(msg uint32, wParam, lParam uintptr) uintptr {
	x := float32(int16(lParam & 0xFFFF))
	y := float32(int16((lParam >> 16) & 0xFFFF))
	switch msg {
	case wmMouseMove:
		if !w.tracking {
			tme := trackMouseEventData{cbSize: uint32(unsafe.Sizeof(trackMouseEventData{})), dwFlags: tmeLeave, hwndTrack: w.hwnd}
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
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
		procSetCapture.Call(w.hwnd)
		if w.state.HandleMouseDown(x, y, w.scale) {
			w.kickAnimation()
		}
	case wmLButtonUp:
		w.releaseCapture()
		if w.state.HandleMouseUp(x, y, w.scale) {
			w.kickAnimation()
		}
	case wmMouseWheel:
		delta := int16((wParam >> 16) & 0xFFFF)
		notches := int(delta) / 120
		if delta != 0 && notches == 0 {
			if delta > 0 {
				notches = 1
			} else {
				notches = -1
			}
		}
		w.state.HandleWheel(notches)
		w.kickAnimation()
	}
	return 0
}

func (w *Window) releaseCapture() {
	w.inReleaseCapture = true
	defer func() { w.inReleaseCapture = false }()
	procReleaseCapture.Call()
}

func (w *Window) handleKeyDown(wParam uintptr) uintptr {
	shift, _, _ := procGetKeyState.Call(vkShift)
	key := mapVK(wParam, int16(shift) < 0)
	if w.state.HandleKey(key) {
		w.kickAnimation()
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(w.hwnd, wmKeyDown, wParam, 0)
	return r
}

func (w *Window) kickAnimation() {
	if !w.state.Anim.Visible || w.closed {
		return
	}
	w.lastTick = time.Now()
	w.stepTimer(0)
	w.repaintNow()
}

func mapVK(vk uintptr, shift bool) KeyCode {
	switch vk {
	case vkEscape:
		return KeyEscape
	case vkTab:
		if shift {
			return KeyShiftTab
		}
		return KeyTab
	case vkLeft:
		return KeyLeft
	case vkRight:
		return KeyRight
	case vkUp:
		return KeyUp
	case vkDown:
		return KeyDown
	case vkHome:
		return KeyHome
	case vkEnd:
		return KeyEnd
	case vkPrior:
		return KeyPageUp
	case vkNext:
		return KeyPageDown
	case vkReturn:
		return KeyEnter
	case vkSpace:
		return KeySpace
	case '1':
		return Key1
	case '2':
		return Key2
	case '3':
		return Key3
	default:
		return KeyNone
	}
}

func applyDWMChrome(hwnd uintptr) {
	if procDwmSetWindowAttribute.Find() != nil {
		return
	}
	dark := int32(1)
	procDwmSetWindowAttribute.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), unsafe.Sizeof(dark))
	round := int32(dwmwcpRound)
	procDwmSetWindowAttribute.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&round)), unsafe.Sizeof(round))
	border := ColorDWMBorderRef
	procDwmSetWindowAttribute.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&border)), unsafe.Sizeof(border))
}

func monitorFromPoint(x, y int32) uintptr {
	packed := uintptr(uint32(x)) | (uintptr(uint32(y)) << 32)
	mon, _, _ := procMonitorFromPoint.Call(packed, monitorDefaultToNearest)
	return mon
}

func queryMonitorDPI(x, y int32, hwnd uintptr) int {
	mon := monitorFromPoint(x, y)
	if mon != 0 && procGetDpiForMonitor.Find() == nil {
		var dpiX, dpiY uint32
		r, _, _ := procGetDpiForMonitor.Call(mon, mdtEffectiveDPI, uintptr(unsafe.Pointer(&dpiX)), uintptr(unsafe.Pointer(&dpiY)))
		if r == 0 && dpiX > 0 {
			return int(dpiX)
		}
	}
	return queryWindowDPI(hwnd)
}

func queryWindowDPI(hwnd uintptr) int {
	if hwnd != 0 && procGetDpiForWindow.Find() == nil {
		if r, _, _ := procGetDpiForWindow.Call(hwnd); r > 0 {
			return int(r)
		}
	}
	return 96
}

func queryWorkArea(x, y int32) Rect {
	mon := monitorFromPoint(x, y)
	if mon != 0 {
		var mi monitorInfo
		mi.cbSize = uint32(unsafe.Sizeof(mi))
		if ok, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
			return Rect{
				X: float32(mi.rcWork.left),
				Y: float32(mi.rcWork.top),
				W: float32(mi.rcWork.right - mi.rcWork.left),
				H: float32(mi.rcWork.bottom - mi.rcWork.top),
			}
		}
	}
	return Rect{0, 0, 1920, 1040}
}

func wndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	if v, ok := activeFlyouts.Load(hwnd); ok {
		return v.(*Window).handleMessage(msg, wParam, lParam)
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}
