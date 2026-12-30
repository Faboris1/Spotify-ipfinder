//go:build windows

package tray

import (
	"fmt"
	"runtime"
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

func nativeTrayIconSize(hwnd uintptr) int {
	dpi := queryTrayDPI(hwnd)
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

func createStatusIcon(kind IconKind) (uintptr, error) {
	return createStatusIconAtSize(kind, nativeTrayIconSize(0))
}

func createStatusIconAtSize(kind IconKind, size int) (uintptr, error) {
	size = clampIconSize(size)
	return createBadgeIcon(size, func(pixels []uint32, s int) {
		renderBadgePixels(pixels, s, kind)
	})
}

func createScanFrameIcon(frame int) (uintptr, error) {
	return createScanFrameIconAtSize(frame, nativeTrayIconSize(0))
}

func createScanFrameIconAtSize(frame, size int) (uintptr, error) {
	size = clampIconSize(size)
	return createBadgeIcon(size, func(pixels []uint32, s int) {
		renderScanFramePixels(pixels, s, frame)
	})
}

func createAllTrayIconsAtSize(size int) (map[IconKind]uintptr, [scanFrameCount]uintptr, error) {
	size = clampIconSize(size)
	var scanIcons [scanFrameCount]uintptr
	icons := make(map[IconKind]uintptr, len(allIconKinds))
	for _, k := range allIconKinds {
		h, err := createStatusIconAtSize(k, size)
		if err != nil {
			destroyAllIcons(icons)
			return nil, scanIcons, err
		}
		icons[k] = h
	}
	for i := 0; i < scanFrameCount; i++ {
		h, err := createScanFrameIconAtSize(i, size)
		if err != nil {
			destroyAllIcons(icons)
			destroyScanIconArray(&scanIcons)
			return nil, scanIcons, err
		}
		scanIcons[i] = h
	}
	return icons, scanIcons, nil
}

func (c *Controller) hasAllIcons() bool {
	if len(c.icons) < len(allIconKinds) {
		return false
	}
	for _, k := range allIconKinds {
		if c.icons[k] == 0 {
			return false
		}
	}
	for _, h := range c.scanIcons {
		if h == 0 {
			return false
		}
	}
	return true
}

func (c *Controller) rebuildIconsForSize(newSize int) bool {
	if c == nil || newSize < minIconSize || newSize > maxIconSize {
		return false
	}
	if newSize == c.iconSize && c.hasAllIcons() {
		return false
	}
	icons, scanIcons, err := createAllTrayIconsAtSize(newSize)
	if err != nil {
		return false
	}
	oldIcons := c.icons
	oldScan := c.scanIcons
	c.icons = icons
	c.scanIcons = scanIcons
	c.iconSize = newSize
	destroyAllIcons(oldIcons)
	destroyScanIconArray(&oldScan)
	return true
}

func (c *Controller) rebuildIconsIfDPIChanged() bool {
	return c.rebuildIconsForSize(nativeTrayIconSize(c.hwnd))
}

func createBadgeIcon(size int, render func(pixels []uint32, size int)) (uintptr, error) {
	size = clampIconSize(size)
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return 0, fmt.Errorf("tray: GetDC failed")
	}
	defer procReleaseDC.Call(0, hdc)

	hColor, err := newBadgeDIB(hdc, size, render)
	if err != nil {
		return 0, err
	}
	defer procDeleteObject.Call(hColor)

	mask := make([]byte, andMaskBytesLen(size))
	hMask, _, err := procCreateBitmap.Call(uintptr(size), uintptr(size), 1, 1, uintptr(unsafe.Pointer(&mask[0])))
	runtime.KeepAlive(mask)
	if hMask == 0 {
		return 0, fmt.Errorf("tray: CreateBitmap failed: %w", err)
	}
	defer procDeleteObject.Call(hMask)

	ii := iconInfo{fIcon: 1, hbmMask: hMask, hbmColor: hColor}
	hIcon, _, err := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	if hIcon == 0 {
		return 0, fmt.Errorf("tray: CreateIconIndirect failed: %w", err)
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
	if hColor == 0 || bits == nil {
		if hColor != 0 {
			procDeleteObject.Call(hColor)
		}
		return 0, fmt.Errorf("tray: CreateDIBSection failed: %w", err)
	}
	pixels := unsafe.Slice((*uint32)(bits), size*size)
	render(pixels, size)
	return hColor, nil
}

func destroyIcon(h uintptr) {
	if h != 0 {
		procDestroyIcon.Call(h)
	}
}
