//go:build windows

package tray

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modShell32  = windows.NewLazySystemDLL("shell32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modGdi32    = windows.NewLazySystemDLL("gdi32.dll")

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
	procSystemParametersInf         = modUser32.NewProc("SystemParametersInfoW")
	procShellNotifyIconW            = modShell32.NewProc("Shell_NotifyIconW")
	procShellNotifyIconGetRct       = modShell32.NewProc("Shell_NotifyIconGetRect")
	procShellExecuteW               = modShell32.NewProc("ShellExecuteW")
	procGetModuleHandleW            = modKernel32.NewProc("GetModuleHandleW")
	procCreateMutexW                = modKernel32.NewProc("CreateMutexW")
	procCloseHandle                 = modKernel32.NewProc("CloseHandle")
	procGetConsoleWindow            = modKernel32.NewProc("GetConsoleWindow")
	procLstrcmpiW                   = modKernel32.NewProc("lstrcmpiW")
	procCreateDIBSection            = modGdi32.NewProc("CreateDIBSection")
	procCreateBitmap                = modGdi32.NewProc("CreateBitmap")
	procDeleteObject                = modGdi32.NewProc("DeleteObject")
	wndProcCallback                 = syscall.NewCallback(wndProc)
	classNameDefault                = "SpotifyIPFinderTrayWindow"
)

const (
	trayIconID              = 1
	scanTimerID             = 2
	retryTimerID            = 3
	scanTimerIntervalMs     = 140
	maxIconRetryAttempts    = 5
	showFlyoutMsgName       = "SpotifyIPFinderShowFlyout"
	spiGetWorkArea          = 0x0030
	smCxSmIcon              = 49
	wsPopup                 = 0x80000000
	wsExToolWindow          = 0x00000080
	wmNull                  = 0x0000
	wmDestroy               = 0x0002
	wmEndSession            = 0x0016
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

var iconRetryDelaysMs = [maxIconRetryAttempts]uint32{1000, 2000, 4000, 8000, 8000}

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

func registerWindowMsg(name string) uint32 {
	ptr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	msg, _, _ := procRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(ptr)))
	runtime.KeepAlive(ptr)
	return uint32(msg)
}

func allowWindowMessages(hwnd uintptr, msgs ...uint32) {
	if hwnd == 0 || procChangeWindowMessageFilterEx.Find() != nil {
		return
	}
	for _, m := range msgs {
		if m != 0 {
			procChangeWindowMessageFilterEx.Call(hwnd, uintptr(m), msgfltAllow, 0)
		}
	}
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
	runtime.KeepAlive(&wc)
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
	runtime.KeepAlive(clsPtr)
	if hwnd == 0 {
		return 0, fmt.Errorf("tray: CreateWindowExW failed: %w", callErr)
	}
	return hwnd, nil
}

func runMessageLoop() error {
	var msg winMsg
	for {
		ret, _, err := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		runtime.KeepAlive(&msg)
		if int32(ret) == -1 {
			return fmt.Errorf("tray: GetMessageW failed: %w", err)
		}
		if ret == 0 {
			return nil
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		runtime.KeepAlive(&msg)
	}
}
