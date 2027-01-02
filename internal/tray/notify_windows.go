//go:build windows

package tray

import (
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var shellNotifyIconFn = func(action uintptr, nid *notifyIconDataW) bool {
	ret, _, _ := procShellNotifyIconW.Call(action, uintptr(unsafe.Pointer(nid)))
	runtime.KeepAlive(nid)
	return ret != 0
}

type notifyPayload struct {
	seq   uint64
	title string
	msg   string
}

// Notify queues a Windows balloon notification on the tray icon.
// It posts wmAppNotify only on an empty->non-empty transition to coalesce bursts.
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
	shouldPost := !c.notifyPosted
	if shouldPost {
		c.notifyPosted = true
	}
	c.mu.Unlock()
	if !shouldPost {
		return
	}
	if ret, _, _ := procPostMessageW.Call(hwnd, wmAppNotify, 0, 0); ret == 0 {
		c.mu.Lock()
		c.notifyPosted = false
		c.mu.Unlock()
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

func (c *Controller) currentIconHandle(state string) uintptr {
	if state == "scanning" && !c.reducedMotion {
		c.ensureScanIcons()
		if h := c.scanIcons[c.scanFrame%scanFrameCount]; h != 0 {
			return h
		}
	}
	return c.icons[IconKindForState(state)]
}

func (c *Controller) buildNID(snap StateSnapshot, flags uint32) notifyIconDataW {
	nid := notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             c.hwnd.Load(),
		uID:              trayIconID,
		uFlags:           flags,
		uCallbackMessage: wmTrayCallback,
		hIcon:            c.currentIconHandle(snap.State),
	}
	if flags&nifTip != 0 {
		copyUTF16(nid.szTip[:], FormatTooltip(snap))
	}
	return nid
}

func oppositeNotifyIconAction(action uintptr) (uintptr, bool) {
	switch action {
	case nimAdd:
		return nimModify, true
	case nimModify:
		return nimAdd, true
	default:
		return 0, false
	}
}

func (c *Controller) applyIcon(snap StateSnapshot, action uintptr, flags uint32) bool {
	if c.hwnd.Load() == 0 {
		return false
	}
	fullFlags := flags | nifMessage | nifIcon | nifTip
	if !c.hasIcon && action == nimModify {
		action = nimAdd
		flags = fullFlags
	}
	nid := c.buildNID(snap, flags)
	if shellNotifyIconFn(action, &nid) {
		c.recordIconResult(action, flags, nid.hIcon, snap, true)
		return true
	}
	fallback, ok := oppositeNotifyIconAction(action)
	if !ok {
		return false
	}
	nid = c.buildNID(snap, fullFlags)
	ok = shellNotifyIconFn(fallback, &nid)
	c.recordIconResult(fallback, fullFlags, nid.hIcon, snap, ok)
	return ok
}

func (c *Controller) recordIconResult(action uintptr, flags uint32, hIcon uintptr, snap StateSnapshot, ok bool) {
	if action == nimDelete {
		if ok {
			c.hasIcon = false
			c.lastIconHandle = 0
			c.lastTooltip = ""
		}
		return
	}
	if !ok {
		c.hasIcon = false
		c.lastIconHandle = 0
		c.lastTooltip = ""
		return
	}
	c.hasIcon = true
	if flags&nifIcon != 0 {
		c.lastIconHandle = hIcon
	}
	if flags&nifTip != 0 {
		c.lastTooltip = FormatTooltip(snap)
	}
}

func (c *Controller) installIcon() {
	if c.backend == nil {
		return
	}
	snap := c.backend.Snapshot()
	c.syncScanTimer(snap.State)
	if c.applyIcon(snap, nimAdd, nifMessage|nifIcon|nifTip) {
		c.stopRetryTimer()
		c.iconRetryAttempts = 0
		return
	}
	c.scheduleIconRetry()
}

func (c *Controller) updateIcon() {
	if c.backend == nil {
		return
	}
	snap := c.backend.Snapshot()
	c.syncScanTimer(snap.State)
	if c.hasIcon {
		hIcon := c.currentIconHandle(snap.State)
		tip := FormatTooltip(snap)
		if hIcon == c.lastIconHandle && tip == c.lastTooltip {
			return
		}
	}
	if c.applyIcon(snap, nimModify, nifMessage|nifIcon|nifTip) {
		c.stopRetryTimer()
		c.iconRetryAttempts = 0
	}
}

func (c *Controller) deleteIcon() {
	hwnd := c.hwnd.Load()
	if hwnd == 0 {
		return
	}
	nid := notifyIconDataW{
		cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:   hwnd,
		uID:    trayIconID,
	}
	shellNotifyIconFn(nimDelete, &nid)
	c.hasIcon = false
	c.lastIconHandle = 0
	c.lastTooltip = ""
}

func (c *Controller) buildNotifyNID(snap StateSnapshot, n notifyPayload) notifyIconDataW {
	nid := c.buildNID(snap, nifInfo|nifIcon|nifTip|nifMessage)
	copyUTF16(nid.szInfoTitle[:], n.title)
	copyUTF16(nid.szInfo[:], n.msg)
	nid.dwInfoFlags = niifInfo
	return nid
}

func (c *Controller) flushNotifications() {
	c.mu.Lock()
	items := c.notifyQueue
	c.notifyQueue = nil
	c.notifyPosted = false
	c.mu.Unlock()
	if len(items) == 0 || c.hwnd.Load() == 0 || c.backend == nil {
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
		nid := c.buildNotifyNID(snap, n)
		if shellNotifyIconFn(nimModify, &nid) {
			c.hasIcon = true
			continue
		}
		c.installIcon()
		if !c.hasIcon {
			return
		}
		snap = c.backend.Snapshot()
		nid = c.buildNotifyNID(snap, n)
		if shellNotifyIconFn(nimModify, &nid) {
			c.hasIcon = true
		}
	}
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
