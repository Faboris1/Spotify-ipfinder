//go:build windows

package flyout

import (
	"fmt"
	"runtime"
	"unsafe"

	"github.com/Faboris1/Spotify-ipfinder/internal/brand"
)

var (
	procGetDC                  = modUser32.NewProc("GetDC")
	procReleaseDC              = modUser32.NewProc("ReleaseDC")
	procCreateBitmap           = modGdi32.NewProc("CreateBitmap")
	procCreateIconIndirect     = modUser32.NewProc("CreateIconIndirect")
	procDestroyIcon            = modUser32.NewProc("DestroyIcon")
	procSendMessageW           = modUser32.NewProc("SendMessageW")
	procGetSystemMetrics       = modUser32.NewProc("GetSystemMetrics")
	procGetSystemMetricsForDpi = modUser32.NewProc("GetSystemMetricsForDpi")
	procDwmSetWindowAttribute  = modDwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	smCxIcon   = 11
	smCxSmIcon = 49
	wmSetIcon  = 0x0080
	iconSmall  = 0
	iconBig    = 1

	dwmwaUseImmersiveDarkMode   = 20
	dwmwaWindowCornerPreference = 33
	dwmwaBorderColor            = 34
	dwmwcpRound                 = 2
)

type iconInfo struct {
	fIcon    int32
	xHotspot uint32
	yHotspot uint32
	hbmMask  uintptr
	hbmColor uintptr
}

func applyDWMChrome(hwnd uintptr) {
	if procDwmSetWindowAttribute.Find() != nil {
		return
	}
	dark := int32(1)
	procDwmSetWindowAttribute.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), unsafe.Sizeof(dark))
	round := int32(dwmwcpRound)
	procDwmSetWindowAttribute.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&round)), unsafe.Sizeof(round))
	border := ColorDWMBorderRef
	procDwmSetWindowAttribute.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&border)), unsafe.Sizeof(border))
	runtime.KeepAlive(&dark)
	runtime.KeepAlive(&round)
	runtime.KeepAlive(&border)
}

func iconMetricForDPI(index, dpi, minSize, maxSize int) int {
	var sz uintptr
	if dpi > 0 && procGetSystemMetricsForDpi.Find() == nil {
		sz, _, _ = procGetSystemMetricsForDpi.Call(uintptr(index), uintptr(dpi))
	}
	if sz == 0 {
		sz, _, _ = procGetSystemMetrics.Call(uintptr(index))
	}
	n := int(sz)
	if n < minSize {
		return minSize
	}
	if n > maxSize {
		return maxSize
	}
	return n
}

func createIconColorDIB(hdc uintptr, size int, status brand.Status) (uintptr, error) {
	bmi := newTopDownBitmapInfo(size, size)
	var bits unsafe.Pointer
	hbmColor, _, _ := procCreateDIBSection.Call(hdc, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	runtime.KeepAlive(&bmi)
	runtime.KeepAlive(&bits)
	if hbmColor == 0 || bits == nil {
		if hbmColor != 0 {
			procDeleteObject.Call(hbmColor)
		}
		return 0, fmt.Errorf("CreateDIBSection failed")
	}
	pixels := unsafe.Slice((*uint32)(bits), size*size)
	brand.RenderStraightBGRA(pixels, size, status, -1)
	return hbmColor, nil
}

func createZeroMaskBitmap(size int) (uintptr, error) {
	mask := make([]byte, ((size+15)/16)*2*size)
	hbmMask, _, _ := procCreateBitmap.Call(uintptr(size), uintptr(size), 1, 1, uintptr(unsafe.Pointer(&mask[0])))
	runtime.KeepAlive(mask)
	if hbmMask == 0 {
		return 0, fmt.Errorf("CreateBitmap mask failed")
	}
	return hbmMask, nil
}

func createBrandHICON(size int, status brand.Status) (uintptr, error) {
	if size <= 0 || size > 1024 {
		return 0, fmt.Errorf("invalid icon size %d", size)
	}
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return 0, fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, hdc)

	hbmColor, err := createIconColorDIB(hdc, size, status)
	if err != nil {
		return 0, err
	}
	defer procDeleteObject.Call(hbmColor)

	hbmMask, err := createZeroMaskBitmap(size)
	if err != nil {
		return 0, err
	}
	defer procDeleteObject.Call(hbmMask)

	ii := iconInfo{fIcon: 1, hbmMask: hbmMask, hbmColor: hbmColor}
	hicon, _, callErr := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	runtime.KeepAlive(&ii)
	if hicon == 0 {
		return 0, fmt.Errorf("CreateIconIndirect failed: %v", callErr)
	}
	return hicon, nil
}

func (w *Window) applyWindowIcons(dpi int) {
	if w == nil {
		return
	}
	hwnd := w.hwnd.Load()
	if hwnd == 0 {
		return
	}
	if dpi <= 0 {
		dpi = 96
	}
	if w.iconDPI == dpi && w.hIconSm != 0 && w.hIconBig != 0 {
		return
	}
	smSize := iconMetricForDPI(smCxSmIcon, dpi, 16, 64)
	bigSize := iconMetricForDPI(smCxIcon, dpi, 16, 128)
	newSm, errSm := createBrandHICON(smSize, brand.StatusOK)
	newBig, errBig := createBrandHICON(bigSize, brand.StatusOK)

	if errSm == nil && newSm != 0 {
		oldSm := w.hIconSm
		w.hIconSm = newSm
		procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, newSm)
		if oldSm != 0 {
			procDestroyIcon.Call(oldSm)
		}
	}
	if errBig == nil && newBig != 0 {
		oldBig := w.hIconBig
		w.hIconBig = newBig
		procSendMessageW.Call(hwnd, wmSetIcon, iconBig, newBig)
		if oldBig != 0 {
			procDestroyIcon.Call(oldBig)
		}
	}
	if w.hIconSm != 0 && w.hIconBig != 0 {
		w.iconDPI = dpi
	}
}

func (w *Window) destroyWindowIcons() {
	if w == nil {
		return
	}
	if w.hIconSm != 0 {
		procDestroyIcon.Call(w.hIconSm)
		w.hIconSm = 0
	}
	if w.hIconBig != 0 {
		procDestroyIcon.Call(w.hIconBig)
		w.hIconBig = 0
	}
	w.iconDPI = 0
}
