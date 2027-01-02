//go:build windows

package flyout

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modGdi32    = windows.NewLazySystemDLL("gdi32.dll")
	modDwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	modShcore   = windows.NewLazySystemDLL("shcore.dll")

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

	flyoutClassOnce sync.Once
	flyoutClassErr  error
	dpiAwareOnce    sync.Once
	flyoutWndProc   uintptr
	cursorHand      uintptr
	activeFlyouts   sync.Map // map[uintptr]*Window
	flyoutClassName = "SpotifyIPFinderFlyoutWindow"
)

const errClassAlreadyExists = syscall.Errno(1410)

const (
	wsPopup        = 0x80000000
	wsExToolWindow = 0x00000080
	wsExTopmost    = 0x00000008
	wsExLayered    = 0x00080000
	csDropShadow   = 0x00020000
	swHide         = 0
	swShow         = 5
	swpNoActivate  = 0x0010
	hwndTopmost    = ^uintptr(0)
	lwaAlpha       = 0x02

	wmDestroy        = 0x0002
	wmActivate       = 0x0006
	wmPaint          = 0x000F
	wmClose          = 0x0010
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
	flyoutClockTimerID              = 2
	flyoutServersPingTimerID        = 3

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

func registerFlyoutClass() error {
	flyoutClassOnce.Do(func() {
		flyoutWndProc = syscall.NewCallback(wndProc)
		cursorHand, _, _ = procLoadCursorW.Call(0, idcHand)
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
		runtime.KeepAlive(cls)
		runtime.KeepAlive(&wc)
		if atom == 0 && callErr != errClassAlreadyExists {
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

func monitorFromPoint(x, y int32) uintptr {
	if unsafe.Sizeof(uintptr(0)) == 4 {
		mon, _, _ := procMonitorFromPoint.Call(uintptr(uint32(x)), uintptr(uint32(y)), monitorDefaultToNearest)
		return mon
	}
	packed := uint64(uint32(x)) | (uint64(uint32(y)) << 32)
	mon, _, _ := procMonitorFromPoint.Call(uintptr(packed), monitorDefaultToNearest)
	return mon
}

func queryMonitorDPI(x, y int32, hwnd uintptr) int {
	mon := monitorFromPoint(x, y)
	if mon != 0 && procGetDpiForMonitor.Find() == nil {
		var dpiX, dpiY uint32
		r, _, _ := procGetDpiForMonitor.Call(mon, mdtEffectiveDPI, uintptr(unsafe.Pointer(&dpiX)), uintptr(unsafe.Pointer(&dpiY)))
		runtime.KeepAlive(&dpiX)
		runtime.KeepAlive(&dpiY)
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
		ok, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi)))
		runtime.KeepAlive(&mi)
		if ok != 0 {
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

func defWindowProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func wndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) (ret uintptr) {
	defer func() {
		if recover() != nil {
			ret = defWindowProc(hwnd, msg, wParam, lParam)
		}
	}()
	if v, ok := activeFlyouts.Load(hwnd); ok {
		return v.(*Window).handleMessage(hwnd, msg, wParam, lParam)
	}
	return defWindowProc(hwnd, msg, wParam, lParam)
}
