//go:build windows

package tray

import (
	"fmt"
	"math"
	"unsafe"
)

const (
	iconSize        = 32
	biRGB           = 0
	dibRGBColors    = 0
	iconBadgeBG     = uint32(0x00121212) // #121212 dark Spotify badge
	iconDimRingHex  = uint32(0x00282828) // #282828 dim base ring for scan sweep
	iconGreenHex    = uint32(0x001DB954) // #1DB954 Spotify green
	iconBrightHex   = uint32(0x001ED760) // #1ED760 bright green
	iconAmberHex    = uint32(0x00F59E0B) // #F59E0B amber
	iconRedHex      = uint32(0x00F15E6C) // #F15E6C coral red
	iconGrayHex     = uint32(0x007A8288) // #7A8288 muted gray
	iconInnerGapRad = 7.2
	iconDotRad      = 5.2
	iconRingInRad   = 11.2
	iconRingOutRad  = 14.4
	iconBadgeRad    = 15.2
	scanFrameCount  = 6
	scanArcSpan     = 2.0 * math.Pi / 3.0 // 120° bright sweep arc
)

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

func iconAccentColor(kind IconKind) uint32 {
	switch kind {
	case IconGreen:
		return iconGreenHex
	case IconBrightGreen:
		return iconBrightHex
	case IconAmber:
		return iconAmberHex
	case IconRed:
		return iconRedHex
	default:
		return iconGrayHex
	}
}

func createStatusIcon(kind IconKind) (uintptr, error) {
	accent := iconAccentColor(kind)
	return createBadgeIcon(func(pixels []uint32, size int) {
		renderBadgePixels(pixels, size, accent)
	})
}

func createScanFrameIcon(frame int) (uintptr, error) {
	return createBadgeIcon(func(pixels []uint32, size int) {
		renderScanFramePixels(pixels, size, frame)
	})
}

func createBadgeIcon(render func(pixels []uint32, size int)) (uintptr, error) {
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return 0, fmt.Errorf("tray: GetDC failed")
	}
	defer procReleaseDC.Call(0, hdc)

	hColor, err := newBadgeDIB(hdc, render)
	if err != nil {
		return 0, err
	}
	defer procDeleteObject.Call(hColor)

	hMask, _, err := procCreateBitmap.Call(iconSize, iconSize, 1, 1, uintptr(unsafe.Pointer(&zeroMaskBits[0])))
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

// zeroMaskBits holds a zeroed 1bpp AND mask (32x32 / 8 = 128 bytes) so CreateBitmap never gets NULL.
var zeroMaskBits [iconSize * 4]byte

func newBadgeDIB(hdc uintptr, render func(pixels []uint32, size int)) (uintptr, error) {
	bi := bitmapInfo{
		bmiHeader: bitmapInfoHeader{
			biSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			biWidth:       iconSize,
			biHeight:      -iconSize, // top-down DIB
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
	pixels := unsafe.Slice((*uint32)(bits), iconSize*iconSize)
	render(pixels, iconSize)
	return hColor, nil
}

func destroyIcon(h uintptr) {
	if h != 0 {
		procDestroyIcon.Call(h)
	}
}

func renderBadgePixels(pixels []uint32, size int, accent uint32) {
	center := (float64(size) - 1.0) / 2.0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx := float64(x) - center
			dy := float64(y) - center
			dist := math.Hypot(dx, dy)
			pixels[y*size+x] = badgePixelColor(dist, accent)
		}
	}
}

func renderScanFramePixels(pixels []uint32, size int, frame int) {
	if size <= 0 || len(pixels) < size*size {
		return
	}
	f := ((frame % scanFrameCount) + scanFrameCount) % scanFrameCount
	start := float64(f)*(math.Pi/3.0) - math.Pi/2.0
	arcCenter := start + scanArcSpan/2.0
	center := (float64(size) - 1.0) / 2.0
	for y := 0; y < size; y++ {
		dy := float64(y) - center
		for x := 0; x < size; x++ {
			dx := float64(x) - center
			pixels[y*size+x] = scanFramePixelColor(dx, dy, arcCenter)
		}
	}
}

func scanFramePixelColor(dx, dy, arcCenter float64) uint32 {
	dist := math.Hypot(dx, dy)
	bgAlpha := smoothCoverage(iconBadgeRad - dist)
	if bgAlpha <= 0 {
		return 0
	}
	ringAlpha := smoothCoverage(iconRingOutRad-dist) * smoothCoverage(dist-iconRingInRad)
	dotAlpha := smoothCoverage(iconDotRad - dist)
	if dist > iconDotRad+0.5 && dist < iconInnerGapRad {
		ringAlpha = 0
	}
	base := blendRGB(iconBadgeBG, iconDimRingHex, ringAlpha)
	theta := math.Atan2(dy, dx)
	delta := math.Remainder(theta-arcCenter, 2.0*math.Pi)
	arcMask := smoothCoverage((scanArcSpan/2.0 - math.Abs(delta)) * dist)
	accentAlpha := math.Max(ringAlpha*arcMask, dotAlpha)
	return blendPremultipliedARGB(base, iconBrightHex, bgAlpha, accentAlpha)
}

func blendRGB(bg, fg uint32, mix float64) uint32 {
	bgR := float64((bg >> 16) & 0xFF)
	bgG := float64((bg >> 8) & 0xFF)
	bgB := float64(bg & 0xFF)
	fgR := float64((fg >> 16) & 0xFF)
	fgG := float64((fg >> 8) & 0xFF)
	fgB := float64(fg & 0xFF)
	r := uint32(math.Round(bgR*(1-mix) + fgR*mix))
	g := uint32(math.Round(bgG*(1-mix) + fgG*mix))
	b := uint32(math.Round(bgB*(1-mix) + fgB*mix))
	return (r << 16) | (g << 8) | b
}

func badgePixelColor(dist float64, accent uint32) uint32 {
	bgAlpha := smoothCoverage(iconBadgeRad - dist)
	if bgAlpha <= 0 {
		return 0
	}
	ringOuter := smoothCoverage(iconRingOutRad - dist)
	ringInner := smoothCoverage(dist - iconRingInRad)
	ringAlpha := ringOuter * ringInner
	dotAlpha := smoothCoverage(iconDotRad - dist)

	accentAlpha := math.Max(ringAlpha, dotAlpha)
	// Crisp dark gap between dot and ring already sits at iconBadgeBG.
	if dist > iconDotRad+0.5 && dist < iconInnerGapRad {
		accentAlpha = 0
	}
	return blendPremultipliedARGB(iconBadgeBG, accent, bgAlpha, accentAlpha)
}

func smoothCoverage(edgeDist float64) float64 {
	v := edgeDist + 0.5
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func blendPremultipliedARGB(bg, fg uint32, bgAlpha, fgMix float64) uint32 {
	bgR := float64((bg >> 16) & 0xFF)
	bgG := float64((bg >> 8) & 0xFF)
	bgB := float64(bg & 0xFF)

	fgR := float64((fg >> 16) & 0xFF)
	fgG := float64((fg >> 8) & 0xFF)
	fgB := float64(fg & 0xFF)

	r := (bgR*(1-fgMix) + fgR*fgMix) * bgAlpha
	g := (bgG*(1-fgMix) + fgG*fgMix) * bgAlpha
	b := (bgB*(1-fgMix) + fgB*fgMix) * bgAlpha
	a := 255.0 * bgAlpha

	return (uint32(math.Round(a)) << 24) |
		(uint32(math.Round(r)) << 16) |
		(uint32(math.Round(g)) << 8) |
		uint32(math.Round(b))
}
