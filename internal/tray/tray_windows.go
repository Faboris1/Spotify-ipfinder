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

var (
	modUser32   = syscall.NewLazyDLL("user32.dll")
	modShell32  = syscall.NewLazyDLL("shell32.dll")
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modGdi32    = syscall.NewLazyDLL("gdi32.dll")

	procRegisterClassExW    = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW     = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow       = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW      = modUser32.NewProc("DefWindowProcW")
	procGetMessageW         = modUser32.NewProc("GetMessageW")
	procTranslateMessage    = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW    = modUser32.NewProc("DispatchMessageW")
	procPostMessageW        = modUser32.NewProc("PostMessageW")
	procPostQuitMessage     = modUser32.NewProc("PostQuitMessage")
	procRegisterWindowMsgW  = modUser32.NewProc("RegisterWindowMessageW")
	procCreatePopupMenu     = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW         = modUser32.NewProc("AppendMenuW")
	procCheckMenuRadioItem  = modUser32.NewProc("CheckMenuRadioItem")
	procSetMenuDefaultItem  = modUser32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenuEx    = modUser32.NewProc("TrackPopupMenuEx")
	procEndMenu             = modUser32.NewProc("EndMenu")
	procDestroyMenu         = modUser32.NewProc("DestroyMenu")
	procGetCursorPos        = modUser32.NewProc("GetCursorPos")
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procGetDC               = modUser32.NewProc("GetDC")
	procReleaseDC           = modUser32.NewProc("ReleaseDC")
	procDestroyIcon         = modUser32.NewProc("DestroyIcon")
	procCreateIconIndirect  = modUser32.NewProc("CreateIconIndirect")
	procMessageBoxW         = modUser32.NewProc("MessageBoxW")
	procShowWindow          = modUser32.NewProc("ShowWindow")
	procShellNotifyIconW    = modShell32.NewProc("Shell_NotifyIconW")
	procShellExecuteW       = modShell32.NewProc("ShellExecuteW")
	procGetModuleHandleW    = modKernel32.NewProc("GetModuleHandleW")
	procCreateMutexW        = modKernel32.NewProc("CreateMutexW")
	procCloseHandle         = modKernel32.NewProc("CloseHandle")
	procGetConsoleWindow    = modKernel32.NewProc("GetConsoleWindow")
	procCreateDIBSection    = modGdi32.NewProc("CreateDIBSection")
	procCreateBitmap        = modGdi32.NewProc("CreateBitmap")
	procDeleteObject        = modGdi32.NewProc("DeleteObject")
	wndProcCallback         = syscall.NewCallback(wndProc)
	activeControllers       sync.Map // map[uintptr]*Controller
	classNameDefault        = "SpotifyIPFinderTrayWindow"
)

const (
	trayIconID              = 1
	wsPopup                 = 0x80000000
	wsExToolWindow          = 0x00000080
	wmNull                  = 0x0000
	wmDestroy               = 0x0002
	wmLButtonUp             = 0x0202
	wmRButtonUp             = 0x0205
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

type notifyPayload struct {
	seq   uint64
	title string
	msg   string
}

// Controller manages a running Windows system tray icon and message loop.
type Controller struct {
	backend           Backend
	hwnd              uintptr
	taskbarCreatedMsg uint32
	icons             map[IconKind]uintptr
	currentIcon       IconKind
	hasIcon           bool
	closed            atomic.Bool
	pendingStop       bool
	stopOnce          sync.Once
	wg                sync.WaitGroup
	mu                sync.Mutex
	nextNotifySeq     uint64
	notifyQueue       []notifyPayload
	menuOpen          bool
}

// Notify queues a Windows balloon notification on the tray icon.
func (c *Controller) Notify(title, msg string) {
	if c == nil || c.hwnd == 0 || c.closed.Load() {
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
	if ret, _, _ := procPostMessageW.Call(c.hwnd, wmAppNotify, 0, 0); ret == 0 {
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
	if c == nil || c.hwnd == 0 || c.closed.Load() {
		return
	}
	procPostMessageW.Call(c.hwnd, wmAppRefresh, 0, 0)
}

// Stop requests removal of the tray icon and termination of the message loop.
func (c *Controller) Stop() {
	if c == nil || c.hwnd == 0 {
		return
	}
	c.stopOnce.Do(func() {
		c.closed.Store(true)
		procPostMessageW.Call(c.hwnd, wmAppStop, 0, 0)
	})
}

// Run creates the hidden tray window, installs the notification icon, invokes
// onReady, and runs the Win32 message loop until Stop is called or ctx ends.
func Run(ctx context.Context, b Backend, onReady func(*Controller)) error {
	if b == nil {
		return fmt.Errorf("tray: nil backend")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	c, err := newController(b)
	if err != nil {
		return err
	}
	defer c.cleanup()

	activeControllers.Store(c.hwnd, c)
	defer activeControllers.Delete(c.hwnd)

	c.installIcon()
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

func newController(b Backend) (*Controller, error) {
	hwnd, err := createTrayWindow(classNameDefault)
	if err != nil {
		return nil, err
	}
	msgName, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	tbMsg, _, _ := procRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(msgName)))

	icons := make(map[IconKind]uintptr, 5)
	for _, k := range []IconKind{IconGreen, IconBrightGreen, IconAmber, IconRed, IconGray} {
		h, err := createStatusIcon(k)
		if err != nil {
			destroyAllIcons(icons)
			procDestroyWindow.Call(hwnd)
			return nil, err
		}
		icons[k] = h
	}
	return &Controller{
		backend:           b,
		hwnd:              hwnd,
		taskbarCreatedMsg: uint32(tbMsg),
		icons:             icons,
	}, nil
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
	if c.handleMessage(msg, lParam) {
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func (c *Controller) handleMessage(msg uint32, lParam uintptr) bool {
	switch msg {
	case wmTrayCallback:
		if uint32(lParam) == wmLButtonUp || uint32(lParam) == wmRButtonUp {
			c.showPopupMenu()
		}
		return true
	case wmAppRefresh:
		c.updateIcon()
		return true
	case wmAppNotify:
		c.flushNotifications()
		return true
	case wmAppStop:
		c.closed.Store(true)
		if c.menuOpen {
			c.pendingStop = true
			procEndMenu.Call()
			return true
		}
		c.deleteIcon()
		procDestroyWindow.Call(c.hwnd)
		return true
	case wmDestroy:
		c.closed.Store(true)
		c.deleteIcon()
		procPostQuitMessage.Call(0)
		return true
	}
	if c.taskbarCreatedMsg != 0 && msg == c.taskbarCreatedMsg {
		c.installIcon()
		return true
	}
	return false
}

func (c *Controller) buildNID(snap StateSnapshot, flags uint32) notifyIconDataW {
	kind := IconKindForState(snap.State)
	c.currentIcon = kind
	nid := notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             c.hwnd,
		uID:              trayIconID,
		uFlags:           flags,
		uCallbackMessage: wmTrayCallback,
		hIcon:            c.icons[kind],
	}
	copyUTF16(nid.szTip[:], FormatTooltip(snap))
	return nid
}

func (c *Controller) installIcon() {
	snap := c.backend.Snapshot()
	nid := c.buildNID(snap, nifMessage|nifIcon|nifTip)
	ret, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	c.hasIcon = ret != 0
}

func (c *Controller) updateIcon() {
	snap := c.backend.Snapshot()
	nid := c.buildNID(snap, nifMessage|nifIcon|nifTip)
	action := uintptr(nimModify)
	if !c.hasIcon {
		action = nimAdd
	}
	ret, _, _ := procShellNotifyIconW.Call(action, uintptr(unsafe.Pointer(&nid)))
	if action == nimAdd {
		c.hasIcon = ret != 0
	}
}

func (c *Controller) deleteIcon() {
	if !c.hasIcon {
		return
	}
	nid := notifyIconDataW{
		cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:   c.hwnd,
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
	c.deleteIcon()
	destroyAllIcons(c.icons)
	c.icons = nil
}

func destroyAllIcons(icons map[IconKind]uintptr) {
	for k, h := range icons {
		destroyIcon(h)
		delete(icons, k)
	}
}
