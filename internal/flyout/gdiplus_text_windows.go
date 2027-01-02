//go:build windows

package flyout

import (
	"math"
	"runtime"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	fontOnce     sync.Once
	primaryFont  string
	semiboldFont string
)

// uiFontOpticalK compensates Rubik's asymmetric OS/2 vertical metrics
// (usWinAscent=1066, usWinDescent=466, capHeight=700) so single-line pills,
// badges, buttons, and hero rows sit optically centered under GenericTypographic.
const uiFontOpticalK float32 = 0.040

func uiFontOpticalDY(size float32) float32 {
	if hasEmbeddedUIFont() {
		return size * uiFontOpticalK
	}
	return 0
}

type gpLogfontW struct {
	LfHeight         int32
	LfWidth          int32
	LfEscapement     int32
	LfOrientation    int32
	LfWeight         int32
	LfItalic         byte
	LfUnderline      byte
	LfStrikeOut      byte
	LfCharSet        byte
	LfOutPrecision   byte
	LfClipPrecision  byte
	LfQuality        byte
	LfPitchAndFamily byte
	LfFaceName       [32]uint16
}

type fontCacheKey struct {
	sizeTenths int
	weight     int
}

type fmtCacheKey struct {
	align int32
	wrap  bool
}

type textWidthKey struct {
	text       string
	sizeTenths int
	weight     int
}

func resolveFontFaces() (string, string) {
	if ensureGDIPlus() != nil {
		return "", ""
	}
	fontOnce.Do(func() {
		if fontFamilyExists("Segoe UI Variable Text") {
			primaryFont = "Segoe UI Variable Text"
			semiboldFont = "Segoe UI Variable Text"
			return
		}
		if fontFamilyExists("Segoe UI") {
			primaryFont = "Segoe UI"
			if fontFamilyExists("Segoe UI Semibold") {
				semiboldFont = "Segoe UI Semibold"
			} else {
				semiboldFont = "Segoe UI"
			}
			return
		}
		primaryFont = ""
		semiboldFont = ""
	})
	return primaryFont, semiboldFont
}

func fontFamilyExists(name string) bool {
	u16, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	var fam uintptr
	r, _, _ := procGdipCreateFontFamilyFromName.Call(
		uintptr(unsafe.Pointer(u16)), 0, uintptr(unsafe.Pointer(&fam)),
	)
	runtime.KeepAlive(u16)
	if r == 0 && fam != 0 {
		procGdipDeleteFontFamily.Call(fam)
		return true
	}
	return false
}

func normalizeFontWeight(weight int) int {
	if weight == 500 {
		return 400
	}
	return weight
}

func (gp *gpGraphics) getFont(size float32, weight int) uintptr {
	weight = normalizeFontWeight(weight)
	px := gp.sc(size)
	key := fontCacheKey{sizeTenths: int(math.Round(float64(px * 10))), weight: weight}
	if f, ok := gp.fonts[key]; ok {
		return f
	}
	f := gp.createFont(px, weight)
	if f != 0 {
		gp.fonts[key] = f
	}
	return f
}

func (gp *gpGraphics) createFont(px float32, weight int) uintptr {
	if f := createEmbeddedUIFont(px, weight); f != 0 {
		return f
	}
	return gp.createFallbackFont(px, weight)
}

func (gp *gpGraphics) createSemiboldLogfont(face string, px float32, weight int) uintptr {
	var lf gpLogfontW
	lf.LfHeight = -int32(math.Round(float64(px)))
	lf.LfWeight = int32(weight)
	if u16, err := syscall.UTF16FromString(face); err == nil {
		copy(lf.LfFaceName[:], u16)
		lf.LfFaceName[len(lf.LfFaceName)-1] = 0
	}
	var font uintptr
	r, _, _ := procGdipCreateFontFromLogfontW.Call(gp.hdc, uintptr(unsafe.Pointer(&lf)), uintptr(unsafe.Pointer(&font)))
	runtime.KeepAlive(&lf)
	if r == 0 && font != 0 {
		return font
	}
	return 0
}

func (gp *gpGraphics) createFallbackFont(px float32, weight int) uintptr {
	primary, semi := resolveFontFaces()
	face := primary
	if weight >= 600 && weight < 700 && semi != "" {
		face = semi
	}
	if face != "" && weight >= 600 && weight < 700 {
		if font := gp.createSemiboldLogfont(face, px, weight); font != 0 {
			return font
		}
	}
	var fam uintptr
	if face != "" {
		if u16, err := syscall.UTF16PtrFromString(face); err == nil {
			procGdipCreateFontFamilyFromName.Call(uintptr(unsafe.Pointer(u16)), 0, uintptr(unsafe.Pointer(&fam)))
			runtime.KeepAlive(u16)
		}
	}
	if fam == 0 {
		procGdipGetGenericSansSerifFamily.Call(uintptr(unsafe.Pointer(&fam)))
	}
	if fam == 0 {
		return 0
	}
	defer procGdipDeleteFontFamily.Call(fam)
	style := int32(gpFontStyleRegular)
	if weight >= 700 {
		style = gpFontStyleBold
	}
	var font uintptr
	procGdipCreateFont.Call(fam, f32(px), uintptr(style), gpUnitPixel, uintptr(unsafe.Pointer(&font)))
	return font
}

func (gp *gpGraphics) getStringFormat(align int32, wrap bool) uintptr {
	key := fmtCacheKey{align: align, wrap: wrap}
	if sf, ok := gp.fmts[key]; ok {
		return sf
	}
	var genSF, sf uintptr
	if st, _, _ := procGdipStringFormatGetGenericTypographic.Call(uintptr(unsafe.Pointer(&genSF))); st == 0 && genSF != 0 {
		procGdipCloneStringFormat.Call(genSF, uintptr(unsafe.Pointer(&sf)))
	}
	if sf == 0 {
		flags := uint32(0)
		if !wrap {
			flags = gpStringFormatFlagsNoWrap
		}
		procGdipCreateStringFormat.Call(uintptr(flags), 0, uintptr(unsafe.Pointer(&sf)))
	}
	if sf != 0 {
		procGdipSetStringFormatAlign.Call(sf, uintptr(align))
		procGdipSetStringFormatLineAlign.Call(sf, gpStringAlignCenter)
		if !wrap {
			procGdipSetStringFormatFlags.Call(sf, gpStringFormatFlagsNoWrap)
			procGdipSetStringFormatTrimming.Call(sf, gpStringTrimmingEllipsisChar)
		}
	}
	gp.fmts[key] = sf
	return sf
}

func (gp *gpGraphics) encodeUTF16NoNUL(text string) []uint16 {
	if text == "" {
		return nil
	}
	gp.u16Scratch = gp.u16Scratch[:0]
	for _, r := range text {
		if r == 0 {
			continue
		}
		if r < 0x10000 {
			gp.u16Scratch = append(gp.u16Scratch, uint16(r))
		} else {
			r1, r2 := utf16.EncodeRune(r)
			gp.u16Scratch = append(gp.u16Scratch, uint16(r1), uint16(r2))
		}
	}
	return gp.u16Scratch
}

func (gp *gpGraphics) drawText(text string, r Rect, size float32, weight int, argb uint32, align int32) {
	gp.drawTextInternal(text, r, size, weight, argb, align, false)
}

func (gp *gpGraphics) drawTextWrap(text string, r Rect, size float32, weight int, argb uint32, align int32) {
	gp.drawTextInternal(text, r, size, weight, argb, align, true)
}

func (gp *gpGraphics) drawTextInternal(text string, r Rect, size float32, weight int, argb uint32, align int32, wrap bool) {
	if text == "" {
		return
	}
	font := gp.getFont(size, weight)
	sf := gp.getStringFormat(align, wrap)
	b, owned := gp.getSolidBrush(argb)
	if font == 0 || sf == 0 || b == 0 {
		if owned && b != 0 {
			procGdipDeleteBrush.Call(b)
		}
		return
	}
	if owned {
		defer procGdipDeleteBrush.Call(b)
	}
	u16 := gp.encodeUTF16NoNUL(text)
	if len(u16) == 0 {
		return
	}
	var dx, dy float32
	if !wrap {
		if align == gpStringAlignCenter && hasEmbeddedUIFont() {
			// Counteract GDI+ AntiAliasGridFit leftward snap relative to HighQuality rounded pills.
			dx = 0.5
		}
		dy = uiFontOpticalDY(size)
	}
	rf := gpRectF{X: gp.sc(r.X + dx), Y: gp.sc(r.Y + dy), W: gp.sc(r.W), H: gp.sc(r.H)}
	procGdipDrawString.Call(
		gp.g, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)),
		font, uintptr(unsafe.Pointer(&rf)), sf, b,
	)
	runtime.KeepAlive(u16)
	runtime.KeepAlive(&rf)
}

func (gp *gpGraphics) measureTextWidth(text string, size float32, weight int) float32 {
	if text == "" {
		return 0
	}
	weight = normalizeFontWeight(weight)
	key := textWidthKey{text: text, sizeTenths: int(math.Round(float64(size * 10))), weight: weight}
	if w, ok := gp.textWidths[key]; ok {
		return w
	}
	font := gp.getFont(size, weight)
	sf := gp.getStringFormat(gpStringAlignNear, false)
	if font == 0 || sf == 0 {
		return 0
	}
	u16 := gp.encodeUTF16NoNUL(text)
	if len(u16) == 0 {
		return 0
	}
	layout := gpRectF{X: 0, Y: 0, W: gp.sc(2000), H: gp.sc(48)}
	var bound gpRectF
	st, _, _ := procGdipMeasureString.Call(
		gp.g, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)),
		font, uintptr(unsafe.Pointer(&layout)), sf, uintptr(unsafe.Pointer(&bound)), 0, 0,
	)
	runtime.KeepAlive(u16)
	runtime.KeepAlive(&layout)
	if st != 0 {
		return 0
	}
	w := float32(float64(bound.W) / gp.scale)
	if len(gp.textWidths) >= gpTextWidthMax {
		clear(gp.textWidths)
	}
	gp.textWidths[key] = w
	return w
}

func (gp *gpGraphics) drawPARGBSprite(r Rect, pixels []byte, w, h int) {
	if w <= 0 || h <= 0 || len(pixels)/4 < w*h {
		return
	}
	src := pixels[:w*h*4]
	if gp.alphaMul < 0.999 {
		src = gp.scalePARGBAlpha(src, Clamp01(gp.alphaMul))
	}
	var bmp uintptr
	st, _, _ := procGdipCreateBitmapFromScan0.Call(
		uintptr(w), uintptr(h), uintptr(w*4),
		gpPixelFormat32bppPARGB,
		uintptr(unsafe.Pointer(&src[0])),
		uintptr(unsafe.Pointer(&bmp)),
	)
	if st != 0 || bmp == 0 {
		runtime.KeepAlive(src)
		return
	}
	dx := int32(math.Round(float64(gp.sc(r.X))))
	dy := int32(math.Round(float64(gp.sc(r.Y))))
	dw := int32(math.Round(float64(gp.sc(r.W))))
	dh := int32(math.Round(float64(gp.sc(r.H))))
	procGdipDrawImageRectI.Call(gp.g, bmp, uintptr(dx), uintptr(dy), uintptr(dw), uintptr(dh))
	procGdipDisposeImage.Call(bmp)
	runtime.KeepAlive(src)
}

func (gp *gpGraphics) scalePARGBAlpha(src []byte, mul float64) []byte {
	if cap(gp.spriteScratch) < len(src) {
		gp.spriteScratch = make([]byte, len(src))
	}
	tmp := gp.spriteScratch[:len(src)]
	for i := 0; i < len(src); i += 4 {
		a := uint8(math.Round(float64(src[i+3]) * mul))
		b := uint8(math.Round(float64(src[i+0]) * mul))
		g := uint8(math.Round(float64(src[i+1]) * mul))
		rv := uint8(math.Round(float64(src[i+2]) * mul))
		if b > a {
			b = a
		}
		if g > a {
			g = a
		}
		if rv > a {
			rv = a
		}
		tmp[i+0], tmp[i+1], tmp[i+2], tmp[i+3] = b, g, rv, a
	}
	return tmp
}
