//go:build windows

package tray

import (
	"fmt"
	"math"
	"unsafe"
)

const (
	iconSize         = 32
	biRGB            = 0
	dibRGBColors     = 0
	iconBadgeBG      = uint32(0x00121212) // #121212 dark inner cutout emblem
	iconGreenHex     = uint32(0x001DB954) // #1DB954 Spotify green
	iconBrightHex    = uint32(0x001ED760) // #1ED760 bright green
	iconAmberHex     = uint32(0x00F59E0B) // #F59E0B amber
	iconRedHex       = uint32(0x00F15E6C) // #F15E6C coral red
	iconGrayHex      = uint32(0x007A8288) // #7A8288 muted gray
	iconBadgeRad     = 15.2
	iconWaveOriginX  = 9.5
	iconWaveOriginY  = 22.5
	iconWaveDotRad   = 2.6
	iconWaveHalfW    = 1.45
	iconWaveStartRad = -82.0 * math.Pi / 180.0
	iconWaveEndRad   = -8.0 * math.Pi / 180.0
	scanFrameCount   = 6
	scanWaveMinMix   = 0.28
)

var iconWaveRadii = [3]float64{7.4, 12.0, 16.6}

type waveArc struct {
	radius float64
	ep0X   float64
	ep0Y   float64
	ep1X   float64
	ep1Y   float64
}

var iconWaveArcs = [3]waveArc{
	newWaveArc(iconWaveRadii[0]),
	newWaveArc(iconWaveRadii[1]),
	newWaveArc(iconWaveRadii[2]),
}

func newWaveArc(radius float64) waveArc {
	return waveArc{
		radius: radius,
		ep0X:   iconWaveOriginX + radius*math.Cos(iconWaveStartRad),
		ep0Y:   iconWaveOriginY + radius*math.Sin(iconWaveStartRad),
		ep1X:   iconWaveOriginX + radius*math.Cos(iconWaveEndRad),
		ep1Y:   iconWaveOriginY + radius*math.Sin(iconWaveEndRad),
	}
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
	if size <= 0 || len(pixels) < size*size {
		return
	}
	scale := float64(size) / float64(iconSize)
	center := (float64(size) - 1.0) / 2.0
	weights := [3]float64{1, 1, 1}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px := float64(x) / scale
			py := float64(y) / scale
			dist := math.Hypot(float64(x)-center, float64(y)-center) / scale
			pixels[y*size+x] = signalWavePixel(px, py, dist, accent, weights)
		}
	}
}

func renderScanFramePixels(pixels []uint32, size int, frame int) {
	if size <= 0 || len(pixels) < size*size {
		return
	}
	f := ((frame % scanFrameCount) + scanFrameCount) % scanFrameCount
	weights := scanWaveWeights(f)
	scale := float64(size) / float64(iconSize)
	center := (float64(size) - 1.0) / 2.0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px := float64(x) / scale
			py := float64(y) / scale
			dist := math.Hypot(float64(x)-center, float64(y)-center) / scale
			pixels[y*size+x] = signalWavePixel(px, py, dist, iconBrightHex, weights)
		}
	}
}

func scanWaveWeights(frame int) [3]float64 {
	var w [3]float64
	base := float64(frame) / float64(scanFrameCount)
	for i := range w {
		phase := 2.0 * math.Pi * (base - float64(i)/3.0)
		w[i] = scanWaveMinMix + (1.0-scanWaveMinMix)*(0.5+0.5*math.Cos(phase))
	}
	return w
}

func signalWavePixel(x, y, discDist float64, accent uint32, waveWeights [3]float64) uint32 {
	bgAlpha := smoothCoverage(iconBadgeRad - discDist)
	if bgAlpha <= 0 {
		return 0
	}
	cutout := smoothCoverage(iconWaveDotRad - math.Hypot(x-iconWaveOriginX, y-iconWaveOriginY))
	for i, arc := range iconWaveArcs {
		cov := smoothCoverage(iconWaveHalfW - distToWaveArc(x, y, arc))
		if cov*waveWeights[i] > cutout {
			cutout = cov * waveWeights[i]
		}
	}
	return blendPremultipliedARGB(accent, iconBadgeBG, bgAlpha, cutout)
}

func distToWaveArc(x, y float64, arc waveArc) float64 {
	vx := x - iconWaveOriginX
	vy := y - iconWaveOriginY
	ang := math.Atan2(vy, vx)
	mid := (iconWaveStartRad + iconWaveEndRad) * 0.5
	halfSpan := (iconWaveEndRad - iconWaveStartRad) * 0.5
	delta := math.Remainder(ang-mid, 2.0*math.Pi)
	if math.Abs(delta) <= halfSpan {
		return math.Abs(math.Hypot(vx, vy) - arc.radius)
	}
	if delta < 0 {
		return math.Hypot(x-arc.ep0X, y-arc.ep0Y)
	}
	return math.Hypot(x-arc.ep1X, y-arc.ep1Y)
}

func badgePixelColor(dist float64, accent uint32) uint32 {
	bgAlpha := smoothCoverage(iconBadgeRad - dist)
	if bgAlpha <= 0 {
		return 0
	}
	return blendPremultipliedARGB(accent, iconBadgeBG, bgAlpha, 0)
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
