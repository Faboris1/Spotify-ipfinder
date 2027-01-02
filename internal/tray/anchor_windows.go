//go:build windows

package tray

import (
	"runtime"
	"unsafe"
)

// notifyIconIdentifier matches Windows amd64 NOTIFYICONIDENTIFIER (40 bytes).
type notifyIconIdentifier struct {
	cbSize   uint32
	hWnd     uintptr
	uID      uint32
	guidItem winGUID
}

func (c *Controller) trayAnchorOrCursor() (int32, int32) {
	if x, y, ok := c.trayRectAnchor(); ok {
		return x, y
	}
	var pt winPoint
	if getCursorPosFn(&pt) {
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
	runtime.KeepAlive(&id)
	runtime.KeepAlive(&rc)
	if hr != 0 || rc.right <= rc.left || rc.bottom <= rc.top {
		return 0, 0, false
	}
	return rc.left + (rc.right-rc.left)/2, rc.top + (rc.bottom-rc.top)/2, true
}

func workAreaBottomRight() (int32, int32) {
	var rc winRect
	ret, _, _ := procSystemParametersInf.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&rc)), 0)
	runtime.KeepAlive(&rc)
	if ret == 0 {
		return 0, 0
	}
	return rc.right, rc.bottom
}
