//go:build windows

package tray

import (
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const (
	mfByCommand    = 0x00000000
	mfString       = 0x00000000
	mfGrayed       = 0x00000001
	mfChecked      = 0x00000008
	mfPopup        = 0x00000010
	mfSeparator    = 0x00000800
	tpmLeftAlign   = 0x0000
	tpmBottomAlign = 0x0020
	tpmRightButton = 0x0002
	tpmReturnCmd   = 0x0100
	mbOK           = 0x00000000
	mbYesNo        = 0x00000004
	mbIconError    = 0x00000010
	mbIconQuestion = 0x00000020
	mbTopMost      = 0x00040000
	idYes          = 6
)

var (
	confirming  atomic.Bool
	messageBoxW = func(text, caption *uint16, flags uintptr) uintptr {
		res, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(caption)), flags)
		runtime.KeepAlive(text)
		runtime.KeepAlive(caption)
		return res
	}
	getCursorPosFn = func(pt *winPoint) bool {
		ret, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(pt)))
		runtime.KeepAlive(pt)
		return ret != 0
	}
)

// MessageBoxConfirm shows a topmost Yes/No Windows confirmation dialog.
// If another confirmation dialog is already open, it returns false immediately.
func MessageBoxConfirm(title, message string) bool {
	if !confirming.CompareAndSwap(false, true) {
		return false
	}
	defer confirming.Store(false)

	tPtr, err1 := syscall.UTF16PtrFromString(title)
	mPtr, err2 := syscall.UTF16PtrFromString(message)
	if err1 != nil || err2 != nil {
		return false
	}
	return messageBoxW(mPtr, tPtr, mbYesNo|mbIconQuestion|mbTopMost) == idYes
}

// MessageBoxError shows a topmost error dialog with an OK button.
func MessageBoxError(title, message string) {
	tPtr, err1 := syscall.UTF16PtrFromString(title)
	mPtr, err2 := syscall.UTF16PtrFromString(message)
	if err1 != nil || err2 != nil {
		return
	}
	messageBoxW(mPtr, tPtr, mbOK|mbIconError|mbTopMost)
}

func (c *Controller) popupMenuAnchor() winPoint {
	var pt winPoint
	if getCursorPosFn(&pt) {
		return pt
	}
	x, y := c.trayAnchorOrWorkArea()
	return winPoint{x: x, y: y}
}

func (c *Controller) showPopupMenu() {
	if c.menuOpen || c.closed.Load() {
		return
	}
	hwnd := c.hwnd.Load()
	if hwnd == 0 {
		return
	}
	c.menuOpen = true

	snap := c.backend.Snapshot()
	menu, err := buildWin32Menu(BuildMenuSpec(snap))
	if err != nil {
		c.menuOpen = false
		return
	}

	pt := c.popupMenuAnchor()
	procSetForegroundWindow.Call(hwnd)

	flags := uintptr(tpmLeftAlign | tpmBottomAlign | tpmRightButton | tpmReturnCmd)
	cmdID, _, _ := procTrackPopupMenuEx.Call(menu, flags, uintptr(pt.x), uintptr(pt.y), hwnd, 0)
	procPostMessageW.Call(hwnd, wmNull, 0, 0)
	procDestroyMenu.Call(menu)
	c.menuOpen = false

	if c.pendingStop {
		c.pendingStop = false
		c.deleteIcon()
		if cur := c.hwnd.Load(); cur != 0 {
			procDestroyWindow.Call(cur)
		}
		return
	}
	if cmdID != 0 && !c.closed.Load() {
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			DispatchCommand(uint32(cmdID), snap, c.backend)
		}()
	}
}

func buildWin32Menu(specs []MenuItemSpec) (uintptr, error) {
	menu, _, err := procCreatePopupMenu.Call()
	if menu == 0 {
		return 0, fmt.Errorf("tray: CreatePopupMenu failed: %w", err)
	}
	if err := populateWin32Menu(menu, specs); err != nil {
		procDestroyMenu.Call(menu)
		return 0, err
	}
	return menu, nil
}

func populateWin32Menu(menu uintptr, specs []MenuItemSpec) error {
	for _, spec := range specs {
		if spec.Separator {
			procAppendMenuW.Call(menu, mfSeparator, 0, 0)
			continue
		}
		if err := appendMenuEntry(menu, spec); err != nil {
			return err
		}
	}
	return nil
}

func appendMenuEntry(menu uintptr, spec MenuItemSpec) error {
	labelPtr, err := syscall.UTF16PtrFromString(strings.ReplaceAll(spec.Label, "\x00", ""))
	if err != nil {
		return err
	}
	if len(spec.Submenu) > 0 {
		sub, err := buildWin32Menu(spec.Submenu)
		if err != nil {
			return err
		}
		flags := uintptr(mfPopup | mfString)
		if !spec.Enabled {
			flags |= mfGrayed
		}
		ret, _, callErr := procAppendMenuW.Call(menu, flags, sub, uintptr(unsafe.Pointer(labelPtr)))
		runtime.KeepAlive(labelPtr)
		if ret == 0 {
			procDestroyMenu.Call(sub)
			return fmt.Errorf("tray: AppendMenuW submenu failed: %w", callErr)
		}
		return nil
	}
	flags := uintptr(mfString)
	if !spec.Enabled {
		flags |= mfGrayed
	}
	if spec.Checked && !spec.Radio {
		flags |= mfChecked
	}
	ret, _, callErr := procAppendMenuW.Call(menu, flags, uintptr(spec.ID), uintptr(unsafe.Pointer(labelPtr)))
	runtime.KeepAlive(labelPtr)
	if ret == 0 {
		return fmt.Errorf("tray: AppendMenuW failed: %w", callErr)
	}
	if spec.Radio && spec.Checked {
		procCheckMenuRadioItem.Call(menu, uintptr(spec.ID), uintptr(spec.ID), uintptr(spec.ID), mfByCommand)
	}
	if spec.Default {
		procSetMenuDefaultItem.Call(menu, uintptr(spec.ID), 0)
	}
	return nil
}

func copyUTF16(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	clean := strings.ReplaceAll(s, "\x00", "")
	u16, err := syscall.UTF16FromString(clean)
	if err != nil || len(u16) == 0 {
		dst[0] = 0
		return
	}
	// Strip trailing NUL before bounding to dst.
	u16 = u16[:len(u16)-1]
	limit := len(dst) - 1
	if len(u16) > limit {
		u16 = u16[:limit]
		// Avoid splitting a UTF-16 surrogate pair.
		if len(u16) > 0 {
			if last := u16[len(u16)-1]; last >= 0xD800 && last <= 0xDBFF {
				u16 = u16[:len(u16)-1]
			}
		}
	}
	copy(dst, u16)
	dst[len(u16)] = 0
}
