//go:build windows

package tray

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/Faboris1/Spotify-ipfinder/internal/brand"
)

const (
	defaultIconSize = 32
	minIconSize     = 16
	maxIconSize     = 64
	biRGB           = 0
	dibRGBColors    = 0
	scanFrameCount  = brand.ScanFrameCount
)

var allIconKinds = [...]IconKind{
	IconGreen,
	IconBrightGreen,
	IconAmber,
	IconRed,
	IconGray,
}

type bitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

type bitmapInfo struct {
	bmiHeader bitmapInfoHeader
	bmiColors [1]uint32
}

type iconInfo struct {
	fIcon    int32
	xHotspot uint32
	yHotspot uint32
	hbmMask  uintptr
	hbmColor uintptr
}

func clampIconSize(size int) int {
	if size < minIconSize {
		return minIconSize
	}
	if size > maxIconSize {
		return maxIconSize
	}
	return size
}

// andMaskBytesLen returns the byte length of a WORD-aligned 1bpp AND mask.
func andMaskBytesLen(size int) int {
	if size <= 0 {
		return 0
	}
	stride := ((size + 15) / 16) * 2
	return stride * size
}

func queryTrayDPI(hwnd uintptr) uint32 {
	if hwnd != 0 && procGetDpiForWindow.Find() == nil {
		if dpi, _, _ := procGetDpiForWindow.Call(hwnd); dpi > 0 {
			return uint32(dpi)
		}
	}
	if procGetDpiForSystem.Find() == nil {
		if dpi, _, _ := procGetDpiForSystem.Call(); dpi > 0 {
			return uint32(dpi)
		}
	}
	return 96
}

func nativeTrayIconSizeForDPI(dpi uint32) int {
	var raw uintptr
	if dpi > 0 && procGetSystemMetricsForDpi.Find() == nil {
		raw, _, _ = procGetSystemMetricsForDpi.Call(smCxSmIcon, uintptr(dpi))
	}
	if raw == 0 {
		raw, _, _ = procGetSystemMetrics.Call(smCxSmIcon)
	}
	if raw == 0 {
		return defaultIconSize
	}
	return clampIconSize(int(raw))
}

func nativeTrayIconSize(hwnd uintptr) int {
	return nativeTrayIconSizeForDPI(queryTrayDPI(hwnd))
}

func statusForIconKind(kind IconKind) brand.Status {
	switch kind {
	case IconGreen:
		return brand.StatusOK
	case IconBrightGreen:
		return brand.StatusScan
	case IconAmber:
		return brand.StatusAmber
	case IconRed:
		return brand.StatusRed
	default:
		return brand.StatusGray
	}
}

func renderBadgePixels(pixels []uint32, size int, kind IconKind) {
	if size <= 0 || len(pixels) < size*size {
		return
	}
	brand.RenderStraightBGRA(pixels, size, statusForIconKind(kind), -1)
}

func renderScanFramePixels(pixels []uint32, size int, frame int) {
	if size <= 0 || len(pixels) < size*size {
		return
	}
	f := ((frame % scanFrameCount) + scanFrameCount) % scanFrameCount
	brand.RenderStraightBGRA(pixels, size, brand.StatusScan, float64(f)/float64(scanFrameCount))
}

func withIconBatch(size int, fn func(hdc, hMask uintptr, size int) error) error {
	size = clampIconSize(size)
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return fmt.Errorf("tray: GetDC failed")
	}
	defer procReleaseDC.Call(0, hdc)

	mask := make([]byte, andMaskBytesLen(size))
	hMask, _, err := procCreateBitmap.Call(uintptr(size), uintptr(size), 1, 1, uintptr(unsafe.Pointer(&mask[0])))
	runtime.KeepAlive(mask)
	if hMask == 0 {
		return wrapWin32Err("CreateBitmap", err)
	}
	defer procDeleteObject.Call(hMask)
	return fn(hdc, hMask, size)
}

func createStatusIconsAtSize(size int) (map[IconKind]uintptr, error) {
	icons := make(map[IconKind]uintptr, len(allIconKinds))
	err := withIconBatch(size, func(hdc, hMask uintptr, s int) error {
		return populateStatusIcons(icons, hdc, hMask, s)
	})
	if err != nil {
		destroyAllIcons(icons)
		return nil, err
	}
	return icons, nil
}

func createScanIconsAtSize(size int) ([scanFrameCount]uintptr, error) {
	var scanIcons [scanFrameCount]uintptr
	err := withIconBatch(size, func(hdc, hMask uintptr, s int) error {
		return populateScanIcons(&scanIcons, hdc, hMask, s)
	})
	if err != nil {
		destroyScanIconArray(&scanIcons)
		return scanIcons, err
	}
	return scanIcons, nil
}

func createAllTrayIconsAtSize(size int) (map[IconKind]uintptr, [scanFrameCount]uintptr, error) {
	var scanIcons [scanFrameCount]uintptr
	icons := make(map[IconKind]uintptr, len(allIconKinds))
	err := withIconBatch(size, func(hdc, hMask uintptr, s int) error {
		if err := populateStatusIcons(icons, hdc, hMask, s); err != nil {
			return err
		}
		return populateScanIcons(&scanIcons, hdc, hMask, s)
	})
	if err != nil {
		destroyAllIcons(icons)
		destroyScanIconArray(&scanIcons)
		return nil, scanIcons, err
	}
	return icons, scanIcons, nil
}

func populateStatusIcons(icons map[IconKind]uintptr, hdc, hMask uintptr, size int) error {
	for _, k := range allIconKinds {
		kind := k
		h, err := createBadgeIconShared(hdc, hMask, size, func(pixels []uint32, s int) {
			renderBadgePixels(pixels, s, kind)
		})
		if err != nil {
			return err
		}
		icons[kind] = h
	}
	return nil
}

func populateScanIcons(scanIcons *[scanFrameCount]uintptr, hdc, hMask uintptr, size int) error {
	for i := 0; i < scanFrameCount; i++ {
		frame := i
		h, err := createBadgeIconShared(hdc, hMask, size, func(pixels []uint32, s int) {
			renderScanFramePixels(pixels, s, frame)
		})
		if err != nil {
			return err
		}
		scanIcons[i] = h
	}
	return nil
}

func createStatusIconAtSize(kind IconKind, size int) (uintptr, error) {
	return createBadgeIcon(size, func(pixels []uint32, s int) {
		renderBadgePixels(pixels, s, kind)
	})
}

func createScanFrameIconAtSize(frame, size int) (uintptr, error) {
	return createBadgeIcon(size, func(pixels []uint32, s int) {
		renderScanFramePixels(pixels, s, frame)
	})
}

func (c *Controller) hasStatusIcons() bool {
	if len(c.icons) < len(allIconKinds) {
		return false
	}
	for _, k := range allIconKinds {
		if c.icons[k] == 0 {
			return false
		}
	}
	return true
}

func (c *Controller) hasScanIcons() bool {
	for _, h := range c.scanIcons {
		if h == 0 {
			return false
		}
	}
	return true
}

func (c *Controller) hasAnyScanIcon() bool {
	for _, h := range c.scanIcons {
		if h != 0 {
			return true
		}
	}
	return false
}

func (c *Controller) hasAllIcons() bool {
	return c.hasStatusIcons() && c.hasScanIcons()
}

func (c *Controller) ensureScanIcons() bool {
	if c == nil || c.reducedMotion {
		return false
	}
	if c.hasScanIcons() {
		c.scanIconsLoaded = true
		return true
	}
	size := c.iconSize
	if size < minIconSize || size > maxIconSize {
		size = nativeTrayIconSize(c.hwnd.Load())
	}
	scanIcons, err := createScanIconsAtSize(size)
	if err != nil {
		return false
	}
	oldScan := c.scanIcons
	c.scanIcons = scanIcons
	c.scanIconsLoaded = true
	destroyScanIconArray(&oldScan)
	return true
}

func (c *Controller) rebuildIconsForSize(newSize int) bool {
	if c == nil || newSize < minIconSize || newSize > maxIconSize {
		return false
	}
	wantScan := c.scanIconsLoaded || c.hasAnyScanIcon()
	if newSize == c.iconSize && c.hasStatusIcons() && (!wantScan || c.hasScanIcons()) {
		return false
	}
	if !wantScan {
		return c.swapStatusIcons(newSize)
	}
	icons, scanIcons, err := createAllTrayIconsAtSize(newSize)
	if err != nil {
		return false
	}
	oldIcons, oldScan := c.icons, c.scanIcons
	c.icons, c.scanIcons, c.scanIconsLoaded, c.iconSize = icons, scanIcons, true, newSize
	c.lastIconHandle, c.lastTooltip = 0, ""
	destroyAllIcons(oldIcons)
	destroyScanIconArray(&oldScan)
	return true
}

func (c *Controller) swapStatusIcons(newSize int) bool {
	icons, err := createStatusIconsAtSize(newSize)
	if err != nil {
		return false
	}
	oldIcons := c.icons
	c.icons, c.iconSize = icons, newSize
	c.lastIconHandle, c.lastTooltip = 0, ""
	destroyAllIcons(oldIcons)
	return true
}

func (c *Controller) rebuildIconsForDPI(dpi uint32) bool {
	return c.rebuildIconsForSize(nativeTrayIconSizeForDPI(dpi))
}

func (c *Controller) rebuildIconsIfDPIChanged() bool {
	return c.rebuildIconsForSize(nativeTrayIconSize(c.hwnd.Load()))
}

func createBadgeIcon(size int, render func(pixels []uint32, size int)) (uintptr, error) {
	var hIcon uintptr
	err := withIconBatch(size, func(hdc, hMask uintptr, s int) error {
		var err error
		hIcon, err = createBadgeIconShared(hdc, hMask, s, render)
		return err
	})
	return hIcon, err
}

func createBadgeIconShared(hdc, hMask uintptr, size int, render func(pixels []uint32, size int)) (uintptr, error) {
	hColor, err := newBadgeDIB(hdc, size, render)
	if err != nil {
		return 0, err
	}
	defer procDeleteObject.Call(hColor)

	ii := iconInfo{fIcon: 1, hbmMask: hMask, hbmColor: hColor}
	hIcon, _, err := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	runtime.KeepAlive(&ii)
	if hIcon == 0 {
		return 0, wrapWin32Err("CreateIconIndirect", err)
	}
	return hIcon, nil
}

func newBadgeDIB(hdc uintptr, size int, render func(pixels []uint32, size int)) (uintptr, error) {
	bi := bitmapInfo{
		bmiHeader: bitmapInfoHeader{
			biSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			biWidth:       int32(size),
			biHeight:      -int32(size), // top-down DIB
			biPlanes:      1,
			biBitCount:    32,
			biCompression: biRGB,
		},
	}
	var bits unsafe.Pointer
	hColor, _, err := procCreateDIBSection.Call(
		hdc,
		uintptr(unsafe.Pointer(&bi)),
		dibRGBColors,
		uintptr(unsafe.Pointer(&bits)),
		0,
		0,
	)
	runtime.KeepAlive(&bi)
	if hColor == 0 || bits == nil {
		if hColor != 0 {
			procDeleteObject.Call(hColor)
		}
		return 0, wrapWin32Err("CreateDIBSection", err)
	}
	pixels := unsafe.Slice((*uint32)(bits), size*size)
	render(pixels, size)
	return hColor, nil
}

func wrapWin32Err(op string, err error) error {
	var errno syscall.Errno
	if err != nil && (!errors.As(err, &errno) || errno != 0) {
		return fmt.Errorf("tray: %s failed: %w", op, err)
	}
	return fmt.Errorf("tray: %s failed", op)
}

func destroyIcon(h uintptr) {
	if h != 0 {
		procDestroyIcon.Call(h)
	}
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
