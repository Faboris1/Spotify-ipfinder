//go:build windows

package tray

import (
	"fmt"
	"strings"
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
	mbYesNo        = 0x00000004
	mbIconQuestion = 0x00000020
	mbTopMost      = 0x00040000
	idYes          = 6
)

// MessageBoxConfirm shows a topmost Yes/No Windows confirmation dialog.
func MessageBoxConfirm(title, message string) bool {
	tPtr, err1 := syscall.UTF16PtrFromString(title)
	mPtr, err2 := syscall.UTF16PtrFromString(message)
	if err1 != nil || err2 != nil {
		return false
	}
	res, _, _ := procMessageBoxW.Call(
		0,
		uintptr(unsafe.Pointer(mPtr)),
		uintptr(unsafe.Pointer(tPtr)),
		mbYesNo|mbIconQuestion|mbTopMost,
	)
	return res == idYes
}

// OpenTarget opens a file, directory, or URL using the default Windows handler.
func OpenTarget(target string) error {
	if target == "" {
		return fmt.Errorf("tray: empty target")
	}
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	tPtr, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(tPtr)),
		0,
		0,
		1,
	)
	if ret <= 32 {
		return fmt.Errorf("tray: ShellExecuteW failed (code %d): %w", ret, callErr)
	}
	return nil
}

func (c *Controller) showPopupMenu() {
	if c.menuOpen {
		return
	}
	c.menuOpen = true
	defer func() { c.menuOpen = false }()

	snap := c.backend.Snapshot()
	menu, err := buildWin32Menu(BuildMenuSpec(snap))
	if err != nil {
		return
	}
	defer procDestroyMenu.Call(menu)

	var pt winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(c.hwnd)

	flags := uintptr(tpmLeftAlign | tpmBottomAlign | tpmRightButton | tpmReturnCmd)
	cmdID, _, _ := procTrackPopupMenuEx.Call(menu, flags, uintptr(pt.x), uintptr(pt.y), c.hwnd, 0)
	procPostMessageW.Call(c.hwnd, wmNull, 0, 0)
	if cmdID != 0 {
		go DispatchCommand(uint32(cmdID), snap, c.backend)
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
		procAppendMenuW.Call(menu, flags, sub, uintptr(unsafe.Pointer(labelPtr)))
		return nil
	}
	flags := uintptr(mfString)
	if !spec.Enabled {
		flags |= mfGrayed
	}
	if spec.Checked && !spec.Radio {
		flags |= mfChecked
	}
	procAppendMenuW.Call(menu, flags, uintptr(spec.ID), uintptr(unsafe.Pointer(labelPtr)))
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
		if last := u16[len(u16)-1]; last >= 0xD800 && last <= 0xDBFF {
			u16 = u16[:len(u16)-1]
		}
	}
	copy(dst, u16)
	dst[len(u16)] = 0
}
