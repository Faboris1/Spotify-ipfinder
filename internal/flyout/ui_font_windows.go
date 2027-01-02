//go:build windows

package flyout

import (
	_ "embed"
	"encoding/binary"
	"sync"
	"unsafe"
)

//go:embed fonts/Rubik-Regular.ttf
var uiFontRegularTTF []byte

//go:embed fonts/Rubik-SemiBold.ttf
var uiFontSemiBoldTTF []byte

//go:embed fonts/Rubik-Bold.ttf
var uiFontBoldTTF []byte

const os2FSSelectionBold = 0x0020

type uiFontSlot struct {
	pfc   uintptr
	fam   uintptr
	style int32
}

type uiFontFamilies struct {
	regular  uiFontSlot
	semibold uiFontSlot
	bold     uiFontSlot
}

var (
	procGdipIsStyleAvailable = modGdiplus.NewProc("GdipIsStyleAvailable")

	uiFontOnce    sync.Once
	uiFonts       uiFontFamilies
	uiFontHasMain bool
)

// ensureUIFontFamilies loads each embedded Rubik weight (Regular, SemiBold, Bold)
// once into its own process-lifetime GDI+ PrivateFontCollection so GDI+ never
// conflates weights sharing the same family name. Callers must never delete the
// collection-owned GpFontFamily handles.
func ensureUIFontFamilies() uiFontFamilies {
	uiFontOnce.Do(func() {
		uiFonts = uiFontFamilies{
			regular:  loadEmbeddedUIFontSlot(uiFontRegularTTF),
			semibold: loadEmbeddedUIFontSlot(uiFontSemiBoldTTF),
			bold:     loadEmbeddedUIFontSlot(uiFontBoldTTF),
		}
		uiFontHasMain = uiFonts.regular.fam != 0
	})
	return uiFonts
}

func hasEmbeddedUIFont() bool {
	ensureUIFontFamilies()
	return uiFontHasMain
}

func loadEmbeddedUIFontSlot(data []byte) uiFontSlot {
	pfc, fam := loadEmbeddedFontFamily(data)
	if fam == 0 {
		return uiFontSlot{}
	}
	return uiFontSlot{
		pfc:   pfc,
		fam:   fam,
		style: embeddedFontStyle(data, fam),
	}
}

func embeddedFontStyle(data []byte, fam uintptr) int32 {
	style := int32(gpFontStyleRegular)
	if ttfHasOS2BoldBit(data) {
		style = gpFontStyleBold
	}
	var avail int32
	procGdipIsStyleAvailable.Call(fam, uintptr(style), uintptr(unsafe.Pointer(&avail)))
	if avail == 0 {
		return gpFontStyleRegular
	}
	return style
}

func ttfHasOS2BoldBit(data []byte) bool {
	os2 := parseTTFTable(data, "OS/2")
	if len(os2) < 64 {
		return false
	}
	return (binary.BigEndian.Uint16(os2[62:64]) & os2FSSelectionBold) != 0
}

func parseTTFTable(data []byte, tag string) []byte {
	if len(data) < 12 || len(tag) != 4 {
		return nil
	}
	numTables := int(binary.BigEndian.Uint16(data[4:6]))
	for i := 0; i < numTables; i++ {
		off := 12 + i*16
		if off+16 > len(data) {
			break
		}
		if string(data[off:off+4]) != tag {
			continue
		}
		tOff := binary.BigEndian.Uint32(data[off+8 : off+12])
		tLen := binary.BigEndian.Uint32(data[off+12 : off+16])
		if uint64(tOff)+uint64(tLen) <= uint64(len(data)) {
			return data[tOff : tOff+tLen]
		}
	}
	return nil
}

func selectUIFontSlot(fonts uiFontFamilies, weight int) uiFontSlot {
	switch {
	case weight >= 700:
		return fonts.bold
	case weight >= 600:
		return fonts.semibold
	default:
		return fonts.regular
	}
}

// createEmbeddedUIFont creates a pixel-sized GDI+ font from the embedded Rubik
// weight matching weight (400 Regular, 600 SemiBold, 700+ Bold). Returns 0 if
// the embedded font could not be loaded so callers can fall back to system UI.
func createEmbeddedUIFont(px float32, weight int) uintptr {
	if px <= 0 {
		return 0
	}
	slot := selectUIFontSlot(ensureUIFontFamilies(), weight)
	if slot.fam == 0 {
		return 0
	}
	var f uintptr
	st, _, _ := procGdipCreateFont.Call(
		slot.fam,
		f32(px),
		uintptr(slot.style),
		gpUnitPixel,
		uintptr(unsafe.Pointer(&f)),
	)
	if st != 0 || f == 0 {
		return 0
	}
	return f
}
