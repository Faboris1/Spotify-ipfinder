//go:build windows

package flyout

import (
	_ "embed"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

//go:embed fonts/Fredoka-SemiBold.ttf
var brandWordmarkTTF []byte

var (
	procGdipNewPrivateFontCollection          = modGdiplus.NewProc("GdipNewPrivateFontCollection")
	procGdipDeletePrivateFontCollection       = modGdiplus.NewProc("GdipDeletePrivateFontCollection")
	procGdipPrivateAddMemoryFont              = modGdiplus.NewProc("GdipPrivateAddMemoryFont")
	procGdipGetFontCollectionFamilyCount      = modGdiplus.NewProc("GdipGetFontCollectionFamilyCount")
	procGdipGetFontCollectionFamilyList       = modGdiplus.NewProc("GdipGetFontCollectionFamilyList")
	procGdipStringFormatGetGenericTypographic = modGdiplus.NewProc("GdipStringFormatGetGenericTypographic")
	procGdipCloneStringFormat                 = modGdiplus.NewProc("GdipCloneStringFormat")

	brandFontOnce   sync.Once
	brandFontFamily uintptr

	brandWordmarkPart1UTF16, _ = windows.UTF16FromString(brandWordmarkPart1)
	brandWordmarkPart2UTF16, _ = windows.UTF16FromString(brandWordmarkPart2)
)

const (
	gpStringFormatFlagsMeasureTrailingSpaces = 0x00000800

	brandWordmarkPart1             = "Spotify "
	brandWordmarkPart2             = "ipfinder"
	brandWordmarkOpticalDY float32 = 0.67
)

// ensureBrandFontFamily loads the embedded Fredoka SemiBold TrueType font once
// into a process-lifetime GDI+ PrivateFontCollection and returns the collection-
// owned GpFontFamily handle (callers must never delete the returned handle).
func ensureBrandFontFamily() uintptr {
	brandFontOnce.Do(func() {
		_, brandFontFamily = loadEmbeddedFontFamily(brandWordmarkTTF)
	})
	return brandFontFamily
}

func deletePrivateFontCollection(pfc uintptr) {
	if pfc != 0 {
		procGdipDeletePrivateFontCollection.Call(uintptr(unsafe.Pointer(&pfc)))
	}
}

func loadEmbeddedFontFamily(data []byte) (uintptr, uintptr) {
	if len(data) == 0 || ensureGDIPlus() != nil {
		return 0, 0
	}
	var pfc uintptr
	if st, _, _ := procGdipNewPrivateFontCollection.Call(uintptr(unsafe.Pointer(&pfc))); st != 0 || pfc == 0 {
		return 0, 0
	}
	st, _, _ := procGdipPrivateAddMemoryFont.Call(
		pfc,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
	)
	runtime.KeepAlive(data)
	if st != 0 {
		deletePrivateFontCollection(pfc)
		return 0, 0
	}
	var count, found int32
	st, _, _ = procGdipGetFontCollectionFamilyCount.Call(pfc, uintptr(unsafe.Pointer(&count)))
	if st != 0 || count < 1 || count > 64 {
		deletePrivateFontCollection(pfc)
		return 0, 0
	}
	fams := make([]uintptr, count)
	st, _, _ = procGdipGetFontCollectionFamilyList.Call(
		pfc,
		uintptr(count),
		uintptr(unsafe.Pointer(&fams[0])),
		uintptr(unsafe.Pointer(&found)),
	)
	runtime.KeepAlive(fams)
	if st != 0 || found < 1 || fams[0] == 0 {
		deletePrivateFontCollection(pfc)
		return 0, 0
	}
	return pfc, fams[0]
}

func (gp *gpGraphics) brandWordmarkFont() (font uintptr, owned bool) {
	if fam := ensureBrandFontFamily(); fam != 0 {
		var f uintptr
		st, _, _ := procGdipCreateFont.Call(
			fam,
			f32(gp.sc(FontSizeBrandTitle)),
			gpFontStyleRegular,
			gpUnitPixel,
			uintptr(unsafe.Pointer(&f)),
		)
		if st == 0 && f != 0 {
			return f, true
		}
	}
	return gp.getFont(FontSizeBrandTitle, 700), false
}

func newTypoStringFormat() uintptr {
	var genSF, sf uintptr
	if st, _, _ := procGdipStringFormatGetGenericTypographic.Call(uintptr(unsafe.Pointer(&genSF))); st == 0 && genSF != 0 {
		procGdipCloneStringFormat.Call(genSF, uintptr(unsafe.Pointer(&sf)))
	}
	if sf == 0 {
		procGdipCreateStringFormat.Call(0, 0, uintptr(unsafe.Pointer(&sf)))
	}
	if sf == 0 {
		return 0
	}
	procGdipSetStringFormatAlign.Call(sf, gpStringAlignNear)
	procGdipSetStringFormatLineAlign.Call(sf, gpStringAlignCenter)
	procGdipSetStringFormatFlags.Call(sf, gpStringFormatFlagsNoWrap|gpStringFormatFlagsMeasureTrailingSpaces)
	return sf
}

func (gp *gpGraphics) measureTypoLogicalWidth(u16 []uint16, font, sf uintptr, maxW, maxH float32) (float32, bool) {
	if len(u16) <= 1 {
		return 0, false
	}
	layout := gpRectF{X: 0, Y: 0, W: gp.sc(maxW), H: gp.sc(maxH)}
	var bound gpRectF
	st, _, _ := procGdipMeasureString.Call(
		gp.g,
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(len(u16)-1),
		font,
		uintptr(unsafe.Pointer(&layout)),
		sf,
		uintptr(unsafe.Pointer(&bound)),
		0,
		0,
	)
	runtime.KeepAlive(u16)
	runtime.KeepAlive(&layout)
	if st != 0 {
		return 0, false
	}
	return float32(float64(bound.W) / gp.scale), true
}

func (gp *gpGraphics) ensureWordmarkCache() bool {
	if gp.wordmarkReady {
		return gp.wordmarkFont != 0 && gp.wordmarkSF != 0
	}
	font, owned := gp.brandWordmarkFont()
	if font == 0 {
		return false
	}
	sf := newTypoStringFormat()
	if sf == 0 {
		if owned {
			procGdipDeleteFont.Call(font)
		}
		return false
	}
	part1W, ok := gp.measureTypoLogicalWidth(brandWordmarkPart1UTF16, font, sf, 400, 48)
	if !ok {
		if owned {
			procGdipDeleteFont.Call(font)
		}
		procGdipDeleteStringFormat.Call(sf)
		return false
	}
	gp.wordmarkFont = font
	gp.wordmarkOwned = owned
	gp.wordmarkSF = sf
	gp.wordmarkPart1W = part1W
	gp.wordmarkReady = true
	return true
}

func (gp *gpGraphics) drawWordmarkRun(u16 []uint16, r Rect, font, sf uintptr, argb uint32) {
	if r.W <= 0 || len(u16) <= 1 {
		return
	}
	b, owned := gp.getSolidBrush(argb)
	if b == 0 {
		return
	}
	if owned {
		defer procGdipDeleteBrush.Call(b)
	}
	rf := gpRectF{X: gp.sc(r.X), Y: gp.sc(r.Y), W: gp.sc(r.W), H: gp.sc(r.H)}
	procGdipDrawString.Call(
		gp.g,
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(len(u16)-1),
		font,
		uintptr(unsafe.Pointer(&rf)),
		sf,
		b,
	)
	runtime.KeepAlive(u16)
	runtime.KeepAlive(&rf)
}

// drawBrandWordmark renders the two-tone Fredoka SemiBold header wordmark
// ("Spotify " in crisp white + "ipfinder" in Encore bright emerald).
func (gp *gpGraphics) drawBrandWordmark(r Rect) {
	if !gp.ensureWordmarkCache() {
		return
	}
	nr := Rect{X: r.X, Y: r.Y + brandWordmarkOpticalDY, W: r.W, H: r.H}
	spotifyW := gp.wordmarkPart1W
	gp.drawWordmarkRun(brandWordmarkPart1UTF16, nr, gp.wordmarkFont, gp.wordmarkSF, ColorTextPrimary)
	gp.drawWordmarkRun(brandWordmarkPart2UTF16, Rect{
		X: nr.X + spotifyW,
		Y: nr.Y,
		W: nr.W - spotifyW,
		H: nr.H,
	}, gp.wordmarkFont, gp.wordmarkSF, ColorBrandGreenHover)
}
