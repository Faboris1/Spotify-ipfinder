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

	"golang.org/x/sys/windows"
)

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modShell32  = windows.NewLazySystemDLL("shell32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modGdi32    = windows.NewLazySystemDLL("gdi32.dll")
	modAdvapi32 = windows.NewLazySystemDLL("advapi32.dll")

	procRegisterClassExW            = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW             = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow               = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW              = modUser32.NewProc("DefWindowProcW")
	procGetMessageW                 = modUser32.NewProc("GetMessageW")
	procTranslateMessage            = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW            = modUser32.NewProc("DispatchMessageW")
	procPostMessageW                = modUser32.NewProc("PostMessageW")
	procPostQuitMessage             = modUser32.NewProc("PostQuitMessage")
	procRegisterWindowMsgW          = modUser32.NewProc("RegisterWindowMessageW")
	procChangeWindowMessageFilterEx = modUser32.NewProc("ChangeWindowMessageFilterEx")
	procCreatePopupMenu             = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW                 = modUser32.NewProc("AppendMenuW")
	procCheckMenuRadioItem          = modUser32.NewProc("CheckMenuRadioItem")
	procSetMenuDefaultItem          = modUser32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenuEx            = modUser32.NewProc("TrackPopupMenuEx")
	procEndMenu                     = modUser32.NewProc("EndMenu")
	procDestroyMenu                 = modUser32.NewProc("DestroyMenu")
	procGetCursorPos                = modUser32.NewProc("GetCursorPos")
	procSetForegroundWindow         = modUser32.NewProc("SetForegroundWindow")
	procGetShellWindow              = modUser32.NewProc("GetShellWindow")
	procGetWindowThreadProcessId    = modUser32.NewProc("GetWindowThreadProcessId")
	procFindWindowW                 = modUser32.NewProc("FindWindowW")
	procSetTimer                    = modUser32.NewProc("SetTimer")
	procKillTimer                   = modUser32.NewProc("KillTimer")
	procGetDC                       = modUser32.NewProc("GetDC")
	procReleaseDC                   = modUser32.NewProc("ReleaseDC")
	procGetSystemMetrics            = modUser32.NewProc("GetSystemMetrics")
	procGetSystemMetricsForDpi      = modUser32.NewProc("GetSystemMetricsForDpi")
	procGetDpiForWindow             = modUser32.NewProc("GetDpiForWindow")
	procGetDpiForSystem             = modUser32.NewProc("GetDpiForSystem")
	procDestroyIcon                 = modUser32.NewProc("DestroyIcon")
	procCreateIconIndirect          = modUser32.NewProc("CreateIconIndirect")
	procMessageBoxW                 = modUser32.NewProc("MessageBoxW")
	procShowWindow                  = modUser32.NewProc("ShowWindow")
	procShellNotifyIconW            = modShell32.NewProc("Shell_NotifyIconW")
	procShellNotifyIconGetRct       = modShell32.NewProc("Shell_NotifyIconGetRect")
	procShellExecuteW               = modShell32.NewProc("ShellExecuteW")
	procGetModuleHandleW            = modKernel32.NewProc("GetModuleHandleW")
	procCreateMutexW                = modKernel32.NewProc("CreateMutexW")
	procCloseHandle                 = modKernel32.NewProc("CloseHandle")
	procGetConsoleWindow            = modKernel32.NewProc("GetConsoleWindow")
	procCreateDIBSection            = modGdi32.NewProc("CreateDIBSection")
	procCreateBitmap                = modGdi32.NewProc("CreateBitmap")
	procDeleteObject                = modGdi32.NewProc("DeleteObject")
	procCreateProcessWithTokenW     = modAdvapi32.NewProc("CreateProcessWithTokenW")
	wndProcCallback                 = syscall.NewCallback(wndProc)
	activeControllers               sync.Map // map[uintptr]*Controller
	classNameDefault                = "SpotifyIPFinderTrayWindow"
)

const (
	trayIconID              = 1
	scanTimerID             = 2
	scanTimerIntervalMs     = 140
	showFlyoutMsgName       = "SpotifyIPFinderShowFlyout"
	spiGetWorkArea          = 0x0030
	smCxSmIcon              = 49
	wsPopup                 = 0x80000000
	wsExToolWindow          = 0x00000080
	wmNull                  = 0x0000
	wmDestroy               = 0x0002
	wmSettingChange         = 0x001A
	wmTimer                 = 0x0113
	wmLButtonUp             = 0x0202
	wmRButtonUp             = 0x0205
	wmPowerBroadcast        = 0x0218
	wmDpiChanged            = 0x02E0
	pbtApmResumeSuspend     = 0x0007
	pbtApmResumeAutomatic   = 0x0012
	wmApp                   = 0x8000
	wmTrayCallback          = wmApp + 1
	wmAppRefresh            = wmApp + 2
	wmAppNotify             = wmApp + 3
	wmAppStop               = wmApp + 4
	nimAdd                  = 0x00000000
	nimModify               = 0x00000001
	nimDelete               = 0x00000002
	nifMessage              = 0x00000001
	nifIcon                 = 0x00000002
	nifTip                  = 0x00000004
	nifInfo                 = 0x00000010
	niifInfo                = 0x00000001
	errorClassAlreadyExists = 1410
	msgfltAllow             = 1
	maxNotifyQueue          = 32
)

type winGUID struct {
	data1 uint32
	data2 uint16
	data3 uint16
	data4 [8]byte
}

// notifyIconDataW matches Windows amd64 NOTIFYICONDATAW (V4, 976 bytes).
type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uTimeout         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         winGUID
	hBalloonIcon     uintptr
}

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

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	ptX     int32
	ptY     int32
}

type winPoint struct {
	x int32
	y int32
}

type winRect struct {
	left   int32
	top    int32
	right  int32
	bottom int32
}

// notifyIconIdentifier matches Windows amd64 NOTIFYICONIDENTIFIER (40 bytes).
type notifyIconIdentifier struct {
	cbSize   uint32
	hWnd     uintptr
	uID      uint32
	guidItem winGUID
}

type notifyPayload struct {
	seq   uint64
	title string
	msg   string
}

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
	iconSize          int
	scanFrame         int
	scanTimerActive   bool
	reducedMotion     bool
	currentIcon       IconKind
	hasIcon           bool
	closed            atomic.Bool
	pendingStop       bool
	wg                sync.WaitGroup
	mu                sync.Mutex
	nextNotifySeq     uint64
	notifyQueue       []notifyPayload
	menuOpen          bool
}

// Notify queues a Windows balloon notification on the tray icon.
func (c *Controller) Notify(title, msg string) {
	if c == nil || c.closed.Load() {
		return
	}
	hwnd := c.hwnd.Load()
	if hwnd == 0 {
		return
	}
	t, m := ClipNotify(title, msg)
	c.mu.Lock()
	c.nextNotifySeq++
	seq := c.nextNotifySeq
	if len(c.notifyQueue) >= maxNotifyQueue {
		copy(c.notifyQueue, c.notifyQueue[len(c.notifyQueue)-maxNotifyQueue+1:])
		c.notifyQueue = c.notifyQueue[:maxNotifyQueue-1]
	}
	c.notifyQueue = append(c.notifyQueue, notifyPayload{seq: seq, title: t, msg: m})
	c.mu.Unlock()
	if ret, _, _ := procPostMessageW.Call(hwnd, wmAppNotify, 0, 0); ret == 0 {
		c.dropQueuedNotify(seq)
	}
}

func (c *Controller) dropQueuedNotify(seq uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, item := range c.notifyQueue {
		if item.seq == seq {
			c.notifyQueue = append(c.notifyQueue[:i], c.notifyQueue[i+1:]...)
			return
		}
	}
}

// Refresh schedules a non-blocking update of the tray icon and tooltip.
func (c *Controller) Refresh() {
	if c == nil || c.closed.Load() {
		return
	}
	if hwnd := c.hwnd.Load(); hwnd != 0 {
		procPostMessageW.Call(hwnd, wmAppRefresh, 0, 0)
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

func registerWindowMsg(name string) uint32 {
	ptr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	msg, _, _ := procRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(ptr)))
	return uint32(msg)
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
	icons, scanIcons, err := createAllTrayIconsAtSize(size)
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
		scanIcons:         scanIcons,
		iconSize:          size,
		reducedMotion:     isReducedMotion(),
	}
	c.hwnd.Store(hwnd)
	// Allow non-elevated CLI launches to wake an elevated autostart tray flyout across UIPI.
	if c.showFlyoutMsg != 0 && procChangeWindowMessageFilterEx.Find() == nil {
		procChangeWindowMessageFilterEx.Call(hwnd, uintptr(c.showFlyoutMsg), msgfltAllow, 0)
	}
	if opts.FlyoutFactory != nil {
		c.flyout = opts.FlyoutFactory(hwnd)
	}
	return c, nil
}

func createTrayWindow(className string) (uintptr, error) {
	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsPtr, err := syscall.UTF16PtrFromString(className)
	if err != nil {
		return 0, err
	}
	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   wndProcCallback,
		hInstance:     hInst,
		lpszClassName: clsPtr,
	}
	atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 && regErr != syscall.Errno(errorClassAlreadyExists) {
		return 0, fmt.Errorf("tray: RegisterClassExW failed: %w", regErr)
	}

	hwnd, _, callErr := procCreateWindowExW.Call(
		wsExToolWindow,
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(clsPtr)),
		wsPopup,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return 0, fmt.Errorf("tray: CreateWindowExW failed: %w", callErr)
	}
	return hwnd, nil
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

func runMessageLoop() error {
	var msg winMsg
	for {
		ret, _, err := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) == -1 {
			return fmt.Errorf("tray: GetMessageW failed: %w", err)
		}
		if ret == 0 {
			return nil
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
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
		c.updateIcon()
		if c.flyout != nil {
			c.flyout.Refresh()
		}
		return true
	case wmTimer:
		if wParam == scanTimerID {
			c.handleScanTimer()
			return true
		}
		return false
	case wmSettingChange:
		c.handleSettingChange()
		return false
	case wmDpiChanged:
		c.rebuildIconsIfDPIChanged()
		if c.hasIcon && c.backend != nil {
			c.updateIcon()
		}
		return true
	case wmPowerBroadcast:
		if wParam == pbtApmResumeAutomatic || wParam == pbtApmResumeSuspend {
			c.triggerPowerResume()
		}
		return false
	case wmAppNotify:
		c.flushNotifications()
		return true
	case wmAppStop:
		c.handleStop()
		return true
	case wmDestroy:
		c.closed.Store(true)
		c.stopScanTimer()
		c.closeFlyout()
		c.deleteIcon()
		if hwnd := c.hwnd.Swap(0); hwnd != 0 {
			activeControllers.Delete(hwnd)
		}
		procPostQuitMessage.Call(0)
		return true
	}
	return c.handleRegisteredMessage(msg)
}

func (c *Controller) triggerPowerResume() {
	if c.onPowerResume == nil || c.closed.Load() {
		return
	}
	fn := c.onPowerResume
	go func() {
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
	c.reducedMotion = isReducedMotion()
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

func (c *Controller) handleStop() {
	c.closed.Store(true)
	c.stopScanTimer()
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

func (c *Controller) trayAnchorOrCursor() (int32, int32) {
	if x, y, ok := c.trayRectAnchor(); ok {
		return x, y
	}
	var pt winPoint
	if ret, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ret != 0 {
		return pt.x, pt.y
	}
	return workAreaBottomRight()
}

func (c *Controller) trayAnchorOrWorkArea() (int32, int32) {
	if x, y, ok := c.trayRectAnchor(); ok {
		return x, y
	}
	return workAreaBottomRight()
}

func (c *Controller) trayRectAnchor() (int32, int32, bool) {
	hwnd := c.hwnd.Load()
	if hwnd == 0 || !c.hasIcon || procShellNotifyIconGetRct.Find() != nil {
		return 0, 0, false
	}
	id := notifyIconIdentifier{
		cbSize: uint32(unsafe.Sizeof(notifyIconIdentifier{})),
		hWnd:   hwnd,
		uID:    trayIconID,
	}
	var rc winRect
	hr, _, _ := procShellNotifyIconGetRct.Call(uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&rc)))
	if hr != 0 || rc.right <= rc.left || rc.bottom <= rc.top {
		return 0, 0, false
	}
	return rc.left + (rc.right-rc.left)/2, rc.top + (rc.bottom-rc.top)/2, true
}

func workAreaBottomRight() (int32, int32) {
	var rc winRect
	ret, _, _ := procSystemParametersInf.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&rc)), 0)
	if ret == 0 {
		return 0, 0
	}
	return rc.right, rc.bottom
}

func (c *Controller) currentIconHandle(state string) uintptr {
	if state == "scanning" && !c.reducedMotion {
		if h := c.scanIcons[c.scanFrame%scanFrameCount]; h != 0 {
			return h
		}
	}
	return c.icons[IconKindForState(state)]
}

func (c *Controller) buildNID(snap StateSnapshot, flags uint32) notifyIconDataW {
	kind := IconKindForState(snap.State)
	c.currentIcon = kind
	nid := notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             c.hwnd.Load(),
		uID:              trayIconID,
		uFlags:           flags,
		uCallbackMessage: wmTrayCallback,
		hIcon:            c.currentIconHandle(snap.State),
	}
	copyUTF16(nid.szTip[:], FormatTooltip(snap))
	return nid
}

func (c *Controller) applyIcon(snap StateSnapshot, action uintptr, flags uint32) bool {
	if !c.hasIcon && action == nimModify {
		action = nimAdd
		flags |= nifMessage | nifIcon | nifTip
	}
	nid := c.buildNID(snap, flags)
	ret, _, _ := procShellNotifyIconW.Call(action, uintptr(unsafe.Pointer(&nid)))
	if action == nimAdd {
		c.hasIcon = ret != 0
	}
	return ret != 0
}

func (c *Controller) installIcon() {
	snap := c.backend.Snapshot()
	c.syncScanTimer(snap.State)
	c.applyIcon(snap, nimAdd, nifMessage|nifIcon|nifTip)
}

func (c *Controller) updateIcon() {
	snap := c.backend.Snapshot()
	c.syncScanTimer(snap.State)
	c.applyIcon(snap, nimModify, nifMessage|nifIcon|nifTip)
}

func (c *Controller) deleteIcon() {
	if !c.hasIcon {
		return
	}
	nid := notifyIconDataW{
		cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:   c.hwnd.Load(),
		uID:    trayIconID,
	}
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	c.hasIcon = false
}

func (c *Controller) flushNotifications() {
	c.mu.Lock()
	items := c.notifyQueue
	c.notifyQueue = nil
	c.mu.Unlock()
	if len(items) == 0 {
		return
	}
	if !c.hasIcon {
		c.installIcon()
		if !c.hasIcon {
			return
		}
	}
	snap := c.backend.Snapshot()
	for _, n := range items {
		nid := c.buildNID(snap, nifInfo|nifIcon|nifTip|nifMessage)
		copyUTF16(nid.szInfoTitle[:], n.title)
		copyUTF16(nid.szInfo[:], n.msg)
		nid.dwInfoFlags = niifInfo
		procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
	}
}

func (c *Controller) cleanup() {
	c.closed.Store(true)
	c.stopScanTimer()
	c.closeFlyout()
	c.deleteIcon()
	if hwnd := c.hwnd.Swap(0); hwnd != 0 {
		activeControllers.Delete(hwnd)
		procDestroyWindow.Call(hwnd)
	}
	destroyAllIcons(c.icons)
	c.icons = nil
	destroyScanIconArray(&c.scanIcons)
}

func destroyAllIcons(icons map[IconKind]uintptr) {
	for k, h := range icons {
		destroyIcon(h)
		delete(icons, k)
	}
}

func destroyScanIconArray(icons *[scanFrameCount]uintptr) {
	for i, h := range icons {
		destroyIcon(h)
		icons[i] = 0
	}
}
