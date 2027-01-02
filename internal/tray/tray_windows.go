//go:build windows

package tray

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

var activeControllers sync.Map // map[uintptr]*Controller

// Controller manages a running Windows system tray icon and message loop.
type Controller struct {
	backend           Backend
	flyout            Flyout
	onPowerResume     func()
	hwnd              atomic.Uintptr
	taskbarCreatedMsg uint32
	showFlyoutMsg     uint32
	icons             map[IconKind]uintptr
	scanIcons         [scanFrameCount]uintptr
	scanIconsLoaded   bool
	iconSize          int
	scanFrame         int
	scanTimerActive   bool
	retryTimerActive  bool
	iconRetryAttempts int
	reducedMotion     bool
	hasIcon           bool
	lastIconHandle    uintptr
	lastTooltip       string
	closed            atomic.Bool
	refreshPending    atomic.Bool
	pendingStop       bool
	wg                sync.WaitGroup
	mu                sync.Mutex
	nextNotifySeq     uint64
	notifyPosted      bool
	notifyQueue       []notifyPayload
	menuOpen          bool
}

// Refresh schedules a coalesced, non-blocking update of the tray icon and tooltip.
func (c *Controller) Refresh() {
	if c == nil || c.closed.Load() {
		return
	}
	hwnd := c.hwnd.Load()
	if hwnd == 0 || !c.refreshPending.CompareAndSwap(false, true) {
		return
	}
	if ret, _, _ := procPostMessageW.Call(hwnd, wmAppRefresh, 0, 0); ret == 0 {
		c.refreshPending.Store(false)
	}
}

// Stop requests removal of the tray icon and termination of the message loop.
func (c *Controller) Stop() {
	if c == nil || c.closed.Swap(true) {
		return
	}
	if hwnd := c.hwnd.Load(); hwnd != 0 {
		procPostMessageW.Call(hwnd, wmAppStop, 0, 0)
	}
}

// SignalExistingFlyout asks an already-running tray instance to show its flyout.
func SignalExistingFlyout() bool {
	return signalFlyoutForClass(classNameDefault)
}

func signalFlyoutForClass(className string) bool {
	clsPtr, err := syscall.UTF16PtrFromString(className)
	if err != nil {
		return false
	}
	hwnd, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(clsPtr)), 0)
	runtime.KeepAlive(clsPtr)
	if hwnd == 0 {
		return false
	}
	msg := registerWindowMsg(showFlyoutMsgName)
	if msg == 0 {
		return false
	}
	ret, _, _ := procPostMessageW.Call(hwnd, uintptr(msg), 0, 0)
	return ret != 0
}

// RunWithOptions creates the hidden tray window with optional flyout hooks on
// a single locked Win32 UI thread and runs the message loop until stopped.
func RunWithOptions(ctx context.Context, b Backend, opts RunOptions, onReady func(*Controller)) error {
	if b == nil {
		return fmt.Errorf("tray: nil backend")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	enableDarkMenus()

	c, err := newController(b, opts)
	if err != nil {
		return err
	}
	hwnd := c.hwnd.Load()
	defer c.cleanup()

	activeControllers.Store(hwnd, c)
	defer activeControllers.Delete(hwnd)

	c.installIcon()
	if opts.OpenOnStart && c.flyout != nil && c.showFlyoutMsg != 0 {
		procPostMessageW.Call(hwnd, uintptr(c.showFlyoutMsg), 0, 0)
	}
	stopCtx := watchContext(ctx, c)
	if onReady != nil {
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			onReady(c)
		}()
	}
	err = runMessageLoop()
	c.closed.Store(true)
	stopCtx()
	c.wg.Wait()
	return err
}

func newController(b Backend, opts RunOptions) (*Controller, error) {
	hwnd, err := createTrayWindow(classNameDefault)
	if err != nil {
		return nil, err
	}
	size := nativeTrayIconSize(hwnd)
	icons, err := createStatusIconsAtSize(size)
	if err != nil {
		procDestroyWindow.Call(hwnd)
		return nil, err
	}
	c := &Controller{
		backend:           b,
		onPowerResume:     opts.OnPowerResume,
		taskbarCreatedMsg: registerWindowMsg("TaskbarCreated"),
		showFlyoutMsg:     registerWindowMsg(showFlyoutMsgName),
		icons:             icons,
		iconSize:          size,
		reducedMotion:     isReducedMotion(),
	}
	c.hwnd.Store(hwnd)
	// Allow non-elevated CLI launches and Medium-integrity Explorer restarts
	// (TaskbarCreated) to reach an elevated autostart tray window across UIPI.
	allowWindowMessages(hwnd, c.showFlyoutMsg, c.taskbarCreatedMsg)
	if opts.FlyoutFactory != nil {
		c.flyout = opts.FlyoutFactory(hwnd)
	}
	return c, nil
}

func watchContext(ctx context.Context, c *Controller) func() {
	if ctx == nil {
		return func() {}
	}
	done := make(chan struct{})
	var once sync.Once
	go func() {
		select {
		case <-ctx.Done():
			c.Stop()
		case <-done:
		}
	}()
	return func() { once.Do(func() { close(done) }) }
}

func wndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	val, ok := activeControllers.Load(hwnd)
	if !ok {
		r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return r
	}
	c := val.(*Controller)
	if c.handleMessage(msg, wParam, lParam) {
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func (c *Controller) handleMessage(msg uint32, wParam, lParam uintptr) bool {
	switch msg {
	case wmTrayCallback:
		c.handleTrayClick(uint32(lParam))
		return true
	case wmAppRefresh:
		c.refreshPending.Store(false)
		c.updateIcon()
		if c.flyout != nil {
			c.flyout.Refresh()
		}
		return true
	case wmTimer:
		return c.handleTimer(wParam)
	case wmAppNotify:
		c.flushNotifications()
		return true
	case wmAppStop:
		c.handleStop()
		return true
	case wmDestroy:
		c.handleDestroy()
		return true
	default:
		if handled, ok := c.handleSystemMessage(msg, wParam, lParam); ok {
			return handled
		}
		return c.handleRegisteredMessage(msg)
	}
}

func (c *Controller) handleSystemMessage(msg uint32, wParam, lParam uintptr) (handled, ok bool) {
	switch msg {
	case wmSettingChange:
		maybeFlushTheme(lParam)
		c.handleSettingChange()
		return false, true
	case wmDpiChanged:
		c.handleDPIChanged(uint32(wParam & 0xFFFF))
		return true, true
	case wmPowerBroadcast:
		if wParam == pbtApmResumeAutomatic || wParam == pbtApmResumeSuspend {
			c.triggerPowerResume()
		}
		return false, true
	case wmEndSession:
		if wParam != 0 {
			c.handleStop()
			return true, true
		}
		return false, true
	default:
		return false, false
	}
}

func (c *Controller) handleTimer(timerID uintptr) bool {
	switch timerID {
	case scanTimerID:
		c.handleScanTimer()
		return true
	case retryTimerID:
		c.handleRetryTimer()
		return true
	default:
		return false
	}
}

func (c *Controller) handleDPIChanged(newDPI uint32) {
	if newDPI == 0 {
		newDPI = queryTrayDPI(c.hwnd.Load())
	}
	changed := c.rebuildIconsForDPI(newDPI)
	if changed && c.hasIcon && c.backend != nil {
		c.updateIcon()
	}
}

func (c *Controller) handleDestroy() {
	c.closed.Store(true)
	c.stopScanTimer()
	c.stopRetryTimer()
	c.closeFlyout()
	c.deleteIcon()
	if hwnd := c.hwnd.Swap(0); hwnd != 0 {
		activeControllers.Delete(hwnd)
	}
	procPostQuitMessage.Call(0)
}

func (c *Controller) triggerPowerResume() {
	if c.onPowerResume == nil || c.closed.Load() {
		return
	}
	fn := c.onPowerResume
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() { _ = recover() }()
		fn()
	}()
}

func (c *Controller) handleRegisteredMessage(msg uint32) bool {
	if c.showFlyoutMsg != 0 && msg == c.showFlyoutMsg {
		if c.flyout != nil {
			ax, ay := c.trayAnchorOrWorkArea()
			c.flyout.Show(ax, ay)
		}
		return true
	}
	if c.taskbarCreatedMsg != 0 && msg == c.taskbarCreatedMsg {
		c.rebuildIconsIfDPIChanged()
		c.installIcon()
		return true
	}
	return false
}

func (c *Controller) handleTrayClick(button uint32) {
	switch button {
	case wmLButtonUp:
		if c.flyout != nil {
			ax, ay := c.trayAnchorOrCursor()
			c.flyout.Toggle(ax, ay)
			return
		}
		c.showPopupMenu()
	case wmRButtonUp:
		if c.flyout != nil {
			c.flyout.Hide()
		}
		c.showPopupMenu()
	}
}

func (c *Controller) handleSettingChange() {
	newReduced := isReducedMotion()
	if newReduced == c.reducedMotion {
		return
	}
	c.reducedMotion = newReduced
	if c.reducedMotion {
		c.stopScanTimer()
		if c.backend != nil && c.hwnd.Load() != 0 {
			c.updateIcon()
		}
		return
	}
	if c.backend != nil && c.hwnd.Load() != 0 {
		c.syncScanTimer(c.backend.Snapshot().State)
	}
}

func (c *Controller) handleScanTimer() {
	if c.backend == nil {
		c.stopScanTimer()
		return
	}
	snap := c.backend.Snapshot()
	if snap.State != "scanning" || c.reducedMotion || c.closed.Load() {
		c.stopScanTimer()
		c.applyIcon(snap, nimModify, nifIcon|nifTip)
		return
	}
	c.scanFrame = (c.scanFrame + 1) % scanFrameCount
	c.applyIcon(snap, nimModify, nifIcon)
}

func (c *Controller) handleRetryTimer() {
	c.stopRetryTimer()
	if c.closed.Load() || c.hasIcon {
		return
	}
	c.installIcon()
}

func (c *Controller) scheduleIconRetry() {
	if c.closed.Load() || c.hasIcon || c.retryTimerActive {
		return
	}
	hwnd := c.hwnd.Load()
	if hwnd == 0 || c.iconRetryAttempts >= maxIconRetryAttempts {
		return
	}
	delay := iconRetryDelaysMs[c.iconRetryAttempts]
	c.iconRetryAttempts++
	if ret, _, _ := procSetTimer.Call(hwnd, retryTimerID, uintptr(delay), 0); ret != 0 {
		c.retryTimerActive = true
	}
}

func (c *Controller) stopRetryTimer() {
	if !c.retryTimerActive {
		return
	}
	if hwnd := c.hwnd.Load(); hwnd != 0 {
		procKillTimer.Call(hwnd, retryTimerID)
	}
	c.retryTimerActive = false
}

func (c *Controller) handleStop() {
	c.closed.Store(true)
	c.stopScanTimer()
	c.stopRetryTimer()
	c.closeFlyout()
	if c.menuOpen {
		c.pendingStop = true
		procEndMenu.Call()
		return
	}
	c.deleteIcon()
	if hwnd := c.hwnd.Load(); hwnd != 0 {
		procDestroyWindow.Call(hwnd)
	}
}

func (c *Controller) syncScanTimer(state string) {
	hwnd := c.hwnd.Load()
	want := state == "scanning" && !c.reducedMotion && !c.closed.Load() && hwnd != 0
	if want && !c.scanTimerActive {
		c.ensureScanIcons()
		ret, _, _ := procSetTimer.Call(hwnd, scanTimerID, scanTimerIntervalMs, 0)
		c.scanTimerActive = ret != 0
		return
	}
	if !want && c.scanTimerActive {
		c.stopScanTimer()
	}
}

func (c *Controller) stopScanTimer() {
	if !c.scanTimerActive {
		return
	}
	if hwnd := c.hwnd.Load(); hwnd != 0 {
		procKillTimer.Call(hwnd, scanTimerID)
	}
	c.scanTimerActive = false
	c.scanFrame = 0
}

func (c *Controller) closeFlyout() {
	if c.flyout == nil {
		return
	}
	f := c.flyout
	c.flyout = nil
	f.Close()
}

func (c *Controller) cleanup() {
	c.closed.Store(true)
	c.stopScanTimer()
	c.stopRetryTimer()
	c.closeFlyout()
	c.deleteIcon()
	if hwnd := c.hwnd.Swap(0); hwnd != 0 {
		activeControllers.Delete(hwnd)
		procDestroyWindow.Call(hwnd)
	}
	destroyAllIcons(c.icons)
	c.icons = nil
	destroyScanIconArray(&c.scanIcons)
	c.scanIconsLoaded = false
}
