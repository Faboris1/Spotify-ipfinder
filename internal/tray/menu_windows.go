//go:build windows

package tray

import (
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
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

const allowedRepoPathPrefix = "/Faboris1/Spotify-ipfinder/"

var confirming atomic.Bool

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
	res, _, _ := procMessageBoxW.Call(
		0,
		uintptr(unsafe.Pointer(mPtr)),
		uintptr(unsafe.Pointer(tPtr)),
		mbYesNo|mbIconQuestion|mbTopMost,
	)
	return res == idYes
}

// MessageBoxError shows a topmost error dialog with an OK button.
func MessageBoxError(title, message string) {
	tPtr, err1 := syscall.UTF16PtrFromString(title)
	mPtr, err2 := syscall.UTF16PtrFromString(message)
	if err1 != nil || err2 != nil {
		return
	}
	procMessageBoxW.Call(
		0,
		uintptr(unsafe.Pointer(mPtr)),
		uintptr(unsafe.Pointer(tPtr)),
		mbOK|mbIconError|mbTopMost,
	)
}

// OpenTarget opens an allowlisted GitHub release URL, a local directory, or a
// local regular .log/.txt file using the default Windows handler.
func OpenTarget(target string) error {
	safeTarget, err := validateOpenTarget(target)
	if err != nil {
		return err
	}
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	tPtr, err := syscall.UTF16PtrFromString(safeTarget)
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

func validateOpenTarget(target string) (string, error) {
	if target == "" {
		return "", fmt.Errorf("tray: empty target")
	}
	if hasControlChar(target) {
		return "", fmt.Errorf("tray: target contains control characters")
	}
	if u, err := url.Parse(target); err == nil && len(u.Scheme) > 1 {
		return validateAllowedURL(u, target)
	}
	return validateLocalTarget(target)
}

func isSafeRepoPath(p string) bool {
	if strings.Contains(p, `\`) || !strings.HasPrefix(p, allowedRepoPathPrefix) {
		return false
	}
	if slices.Contains(strings.Split(p, "/"), "..") {
		return false
	}
	return strings.HasPrefix(path.Clean(p), allowedRepoPathPrefix)
}

func validateAllowedURL(u *url.URL, raw string) (string, error) {
	if !strings.EqualFold(u.Scheme, "https") {
		return "", fmt.Errorf("tray: disallowed URL scheme %q", u.Scheme)
	}
	if !strings.EqualFold(u.Host, "github.com") || u.User != nil || u.Opaque != "" {
		return "", fmt.Errorf("tray: disallowed URL host")
	}
	if !isSafeRepoPath(u.Path) {
		return "", fmt.Errorf("tray: disallowed URL path")
	}
	return raw, nil
}

func validateLocalTarget(target string) (string, error) {
	if strings.HasPrefix(target, `\\`) || strings.HasPrefix(target, "//") {
		return "", fmt.Errorf("tray: UNC paths are not allowed")
	}
	clean := filepath.Clean(target)
	if strings.HasPrefix(clean, `\\`) || !filepath.IsAbs(clean) {
		return "", fmt.Errorf("tray: target must be a local absolute path")
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return "", fmt.Errorf("tray: stat target: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("tray: symlink targets are not allowed")
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("tray: resolve target: %w", err)
	}
	if strings.HasPrefix(resolved, `\\`) || !filepath.IsAbs(resolved) {
		return "", fmt.Errorf("tray: resolved path must be local and absolute")
	}
	return checkResolvedTarget(resolved)
}

func checkResolvedTarget(resolved string) (string, error) {
	info, err := os.Lstat(resolved)
	if err != nil {
		return "", fmt.Errorf("tray: stat resolved target: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("tray: resolved target is a symlink")
	}
	if info.IsDir() {
		return resolved, nil
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("tray: target is not a regular file or directory")
	}
	ext := strings.ToLower(filepath.Ext(resolved))
	if ext != ".log" && ext != ".txt" {
		return "", fmt.Errorf("tray: disallowed file extension %q", ext)
	}
	return resolved, nil
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r <= 0x1f || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}

func (c *Controller) showPopupMenu() {
	if c.menuOpen || c.closed.Load() {
		return
	}
	c.menuOpen = true

	snap := c.backend.Snapshot()
	menu, err := buildWin32Menu(BuildMenuSpec(snap))
	if err != nil {
		c.menuOpen = false
		return
	}

	var pt winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(c.hwnd)

	flags := uintptr(tpmLeftAlign | tpmBottomAlign | tpmRightButton | tpmReturnCmd)
	cmdID, _, _ := procTrackPopupMenuEx.Call(menu, flags, uintptr(pt.x), uintptr(pt.y), c.hwnd, 0)
	procPostMessageW.Call(c.hwnd, wmNull, 0, 0)
	procDestroyMenu.Call(menu)
	c.menuOpen = false

	if c.pendingStop {
		c.pendingStop = false
		c.deleteIcon()
		procDestroyWindow.Call(c.hwnd)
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
	if ret, _, callErr := procAppendMenuW.Call(menu, flags, uintptr(spec.ID), uintptr(unsafe.Pointer(labelPtr))); ret == 0 {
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
		if last := u16[len(u16)-1]; last >= 0xD800 && last <= 0xDBFF {
			u16 = u16[:len(u16)-1]
		}
	}
	copy(dst, u16)
	dst[len(u16)] = 0
}
