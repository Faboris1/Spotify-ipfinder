//go:build windows

package flyout

import (
	"fmt"
	"math"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modGdiplus = windows.NewLazySystemDLL("gdiplus.dll")

	procGdiplusStartup                = modGdiplus.NewProc("GdiplusStartup")
	procGdipCreateFromHDC             = modGdiplus.NewProc("GdipCreateFromHDC")
	procGdipDeleteGraphics            = modGdiplus.NewProc("GdipDeleteGraphics")
	procGdipSetSmoothingMode          = modGdiplus.NewProc("GdipSetSmoothingMode")
	procGdipSetPixelOffsetMode        = modGdiplus.NewProc("GdipSetPixelOffsetMode")
	procGdipSetCompositingQuality     = modGdiplus.NewProc("GdipSetCompositingQuality")
	procGdipSetTextRenderingHint      = modGdiplus.NewProc("GdipSetTextRenderingHint")
	procGdipSetClipRect               = modGdiplus.NewProc("GdipSetClipRect")
	procGdipResetClip                 = modGdiplus.NewProc("GdipResetClip")
	procGdipTranslateWorldTransform   = modGdiplus.NewProc("GdipTranslateWorldTransform")
	procGdipResetWorldTransform       = modGdiplus.NewProc("GdipResetWorldTransform")
	procGdipCreateSolidFill           = modGdiplus.NewProc("GdipCreateSolidFill")
	procGdipSetSolidFillColor         = modGdiplus.NewProc("GdipSetSolidFillColor")
	procGdipCreateLineBrush           = modGdiplus.NewProc("GdipCreateLineBrush")
	procGdipDeleteBrush               = modGdiplus.NewProc("GdipDeleteBrush")
	procGdipCreatePen1                = modGdiplus.NewProc("GdipCreatePen1")
	procGdipSetPenColor               = modGdiplus.NewProc("GdipSetPenColor")
	procGdipSetPenWidth               = modGdiplus.NewProc("GdipSetPenWidth")
	procGdipSetPenLineCap197819       = modGdiplus.NewProc("GdipSetPenLineCap197819")
	procGdipSetPenLineJoin            = modGdiplus.NewProc("GdipSetPenLineJoin")
	procGdipSetPenDashStyle           = modGdiplus.NewProc("GdipSetPenDashStyle")
	procGdipDeletePen                 = modGdiplus.NewProc("GdipDeletePen")
	procGdipCreatePath                = modGdiplus.NewProc("GdipCreatePath")
	procGdipClonePath                 = modGdiplus.NewProc("GdipClonePath")
	procGdipAddPathArc                = modGdiplus.NewProc("GdipAddPathArc")
	procGdipAddPathLine               = modGdiplus.NewProc("GdipAddPathLine")
	procGdipAddPathBezier             = modGdiplus.NewProc("GdipAddPathBezier")
	procGdipClosePathFigure           = modGdiplus.NewProc("GdipClosePathFigure")
	procGdipFillPath                  = modGdiplus.NewProc("GdipFillPath")
	procGdipDrawPath                  = modGdiplus.NewProc("GdipDrawPath")
	procGdipDeletePath                = modGdiplus.NewProc("GdipDeletePath")
	procGdipDrawLine                  = modGdiplus.NewProc("GdipDrawLine")
	procGdipFillRectangle             = modGdiplus.NewProc("GdipFillRectangle")
	procGdipFillEllipse               = modGdiplus.NewProc("GdipFillEllipse")
	procGdipCreateFontFamilyFromName  = modGdiplus.NewProc("GdipCreateFontFamilyFromName")
	procGdipGetGenericSansSerifFamily = modGdiplus.NewProc("GdipGetGenericFontFamilySansSerif")
	procGdipDeleteFontFamily          = modGdiplus.NewProc("GdipDeleteFontFamily")
	procGdipCreateFont                = modGdiplus.NewProc("GdipCreateFont")
	procGdipCreateFontFromLogfontW    = modGdiplus.NewProc("GdipCreateFontFromLogfontW")
	procGdipDeleteFont                = modGdiplus.NewProc("GdipDeleteFont")
	procGdipCreateStringFormat        = modGdiplus.NewProc("GdipCreateStringFormat")
	procGdipSetStringFormatAlign      = modGdiplus.NewProc("GdipSetStringFormatAlign")
	procGdipSetStringFormatLineAlign  = modGdiplus.NewProc("GdipSetStringFormatLineAlign")
	procGdipSetStringFormatFlags      = modGdiplus.NewProc("GdipSetStringFormatFlags")
	procGdipSetStringFormatTrimming   = modGdiplus.NewProc("GdipSetStringFormatTrimming")
	procGdipDeleteStringFormat        = modGdiplus.NewProc("GdipDeleteStringFormat")
	procGdipDrawString                = modGdiplus.NewProc("GdipDrawString")
	procGdipMeasureString             = modGdiplus.NewProc("GdipMeasureString")
	procGdipCreateBitmapFromScan0     = modGdiplus.NewProc("GdipCreateBitmapFromScan0")
	procGdipDrawImageRectI            = modGdiplus.NewProc("GdipDrawImageRectI")
	procGdipDisposeImage              = modGdiplus.NewProc("GdipDisposeImage")

	gdipOnce    sync.Once
	gdipToken   uintptr
	gdipInitErr error
)

const (
	gpBrushCacheMax = 64
	gpPenCacheMax   = 48
	gpTextWidthMax  = 128

	gpUnitPixel                     = 2
	gpSmoothingAntiAlias            = 4
	gpPixelOffsetModeHighQuality    = 4
	gpCompositingQualityHighQuality = 2
	gpTextRenderingAntiAliasGridFit = 3
	gpFillModeAlternate             = 0
	gpWrapModeTileFlipXY            = 3
	gpLineCapRound                  = 2
	gpDashCapRound                  = 2
	gpLineJoinRound                 = 2
	gpDashStyleDash                 = 1
	gpFontStyleRegular              = 0
	gpFontStyleBold                 = 1
	gpStringAlignNear               = 0
	gpStringAlignCenter             = 1
	gpStringAlignFar                = 2
	gpStringFormatFlagsNoWrap       = 0x00001000
	gpStringTrimmingEllipsisChar    = 3
	gpCombineModeReplace            = 0
	gpMatrixOrderPrepend            = 0
	gpPixelFormat32bppPARGB         = 0x000E200B
)

type gdipStartupInput struct {
	GdiplusVersion           uint32
	DebugEventCallback       uintptr
	SuppressBackgroundThread int32
	SuppressExternalCodecs   int32
}

type gpRectF struct {
	X, Y, W, H float32
}

type gpPointF struct {
	X, Y float32
}

type penCacheKey struct {
	col         uint32
	widthTenths int
	dashed      bool
}

type iconPathKey struct {
	id         int
	sizeTenths int
}

// ensureGDIPlus initializes GDI+ once for the lifetime of the process.
func ensureGDIPlus() error {
	gdipOnce.Do(func() {
		if err := procGdiplusStartup.Find(); err != nil {
			gdipInitErr = fmt.Errorf("gdiplus startup proc missing: %w", err)
			return
		}
		var tok uintptr
		si := gdipStartupInput{GdiplusVersion: 1}
		r, _, _ := procGdiplusStartup.Call(
			uintptr(unsafe.Pointer(&tok)),
			uintptr(unsafe.Pointer(&si)),
			0,
		)
		runtime.KeepAlive(&si)
		if r != 0 {
			gdipInitErr = fmt.Errorf("gdiplus startup failed: status %d", r)
			return
		}
		gdipToken = tok
	})
	return gdipInitErr
}

// f32 packs float32 bits into uintptr for GDI+ calls on windows/amd64 and windows/386.
func f32(v float32) uintptr {
	return uintptr(math.Float32bits(v))
}

type gpGraphics struct {
	hdc            uintptr
	g              uintptr
	scale          float64
	alphaMul       float64
	fonts          map[fontCacheKey]uintptr
	fmts           map[fmtCacheKey]uintptr
	brushes        map[uint32]uintptr
	pens           map[penCacheKey]uintptr
	iconPaths      map[iconPathKey]uintptr
	textWidths     map[textWidthKey]float32
	scratchBrush   uintptr
	scratchPen     uintptr
	wordmarkFont   uintptr
	wordmarkOwned  bool
	wordmarkSF     uintptr
	wordmarkPart1W float32
	wordmarkReady  bool
	u16Scratch     []uint16
	spriteScratch  []byte
	sparkPts       []Point
	sparkSegs      []CubicSegment
}

func newGPGraphics(hdc uintptr, scale float64) (*gpGraphics, error) {
	if err := ensureGDIPlus(); err != nil {
		return nil, err
	}
	if scale <= 0 {
		scale = 1
	}
	var g uintptr
	r, _, _ := procGdipCreateFromHDC.Call(hdc, uintptr(unsafe.Pointer(&g)))
	if r != 0 || g == 0 {
		return nil, fmt.Errorf("GdipCreateFromHDC failed: status %d", r)
	}
	procGdipSetSmoothingMode.Call(g, gpSmoothingAntiAlias)
	procGdipSetPixelOffsetMode.Call(g, gpPixelOffsetModeHighQuality)
	procGdipSetCompositingQuality.Call(g, gpCompositingQualityHighQuality)
	procGdipSetTextRenderingHint.Call(g, gpTextRenderingAntiAliasGridFit)
	return &gpGraphics{
		hdc:        hdc,
		g:          g,
		scale:      scale,
		alphaMul:   1,
		fonts:      make(map[fontCacheKey]uintptr, 12),
		fmts:       make(map[fmtCacheKey]uintptr, 6),
		brushes:    make(map[uint32]uintptr, gpBrushCacheMax),
		pens:       make(map[penCacheKey]uintptr, gpPenCacheMax),
		iconPaths:  make(map[iconPathKey]uintptr, 24),
		textWidths: make(map[textWidthKey]float32, 32),
	}, nil
}

func (gp *gpGraphics) close() {
	if gp == nil {
		return
	}
	if gp.scratchBrush != 0 {
		procGdipDeleteBrush.Call(gp.scratchBrush)
		gp.scratchBrush = 0
	}
	if gp.scratchPen != 0 {
		procGdipDeletePen.Call(gp.scratchPen)
		gp.scratchPen = 0
	}
	for _, b := range gp.brushes {
		if b != 0 {
			procGdipDeleteBrush.Call(b)
		}
	}
	clear(gp.brushes)
	for _, p := range gp.pens {
		if p != 0 {
			procGdipDeletePen.Call(p)
		}
	}
	clear(gp.pens)
	for _, path := range gp.iconPaths {
		if path != 0 {
			procGdipDeletePath.Call(path)
		}
	}
	clear(gp.iconPaths)
	gp.closeFontsAndGraphics()
}

func (gp *gpGraphics) closeFontsAndGraphics() {
	if gp.wordmarkOwned && gp.wordmarkFont != 0 {
		procGdipDeleteFont.Call(gp.wordmarkFont)
	}
	gp.wordmarkFont = 0
	gp.wordmarkOwned = false
	if gp.wordmarkSF != 0 {
		procGdipDeleteStringFormat.Call(gp.wordmarkSF)
		gp.wordmarkSF = 0
	}
	gp.wordmarkPart1W = 0
	gp.wordmarkReady = false
	for _, f := range gp.fonts {
		if f != 0 {
			procGdipDeleteFont.Call(f)
		}
	}
	clear(gp.fonts)
	for _, sf := range gp.fmts {
		if sf != 0 {
			procGdipDeleteStringFormat.Call(sf)
		}
	}
	clear(gp.fmts)
	if gp.g != 0 {
		procGdipDeleteGraphics.Call(gp.g)
		gp.g = 0
	}
}

func (gp *gpGraphics) sc(v float32) float32 {
	return float32(float64(v) * gp.scale)
}

func (gp *gpGraphics) col(argb uint32) uintptr {
	if gp.alphaMul >= 0.999 {
		return uintptr(argb)
	}
	a := float64((argb>>24)&0xFF) * Clamp01(gp.alphaMul)
	return uintptr((uint32(math.Round(a)) << 24) | (argb & 0x00FFFFFF))
}

func (gp *gpGraphics) useScratchBrush(c uint32) uintptr {
	if gp.scratchBrush == 0 {
		var b uintptr
		if st, _, _ := procGdipCreateSolidFill.Call(uintptr(c), uintptr(unsafe.Pointer(&b))); st != 0 || b == 0 {
			return 0
		}
		gp.scratchBrush = b
		return b
	}
	procGdipSetSolidFillColor.Call(gp.scratchBrush, uintptr(c))
	return gp.scratchBrush
}

func (gp *gpGraphics) getSolidBrush(argb uint32) (handle uintptr, owned bool) {
	c := uint32(gp.col(argb))
	if b, ok := gp.brushes[c]; ok {
		return b, false
	}
	// Never let fade/transient alpha colors poison the steady-state brush cache.
	if gp.alphaMul < 0.999 || len(gp.brushes) >= gpBrushCacheMax {
		return gp.useScratchBrush(c), false
	}
	var b uintptr
	if st, _, _ := procGdipCreateSolidFill.Call(uintptr(c), uintptr(unsafe.Pointer(&b))); st != 0 || b == 0 {
		return 0, false
	}
	gp.brushes[c] = b
	return b, false
}

func (gp *gpGraphics) useScratchPen(c uint32, pw float32) uintptr {
	if gp.scratchPen == 0 {
		var p uintptr
		if st, _, _ := procGdipCreatePen1.Call(uintptr(c), f32(pw), gpUnitPixel, uintptr(unsafe.Pointer(&p))); st != 0 || p == 0 {
			return 0
		}
		procGdipSetPenLineCap197819.Call(p, gpLineCapRound, gpLineCapRound, gpDashCapRound)
		procGdipSetPenLineJoin.Call(p, gpLineJoinRound)
		gp.scratchPen = p
		return p
	}
	procGdipSetPenColor.Call(gp.scratchPen, uintptr(c))
	procGdipSetPenWidth.Call(gp.scratchPen, f32(pw))
	return gp.scratchPen
}

func (gp *gpGraphics) getPen(argb uint32, width float32, dashed bool) (handle uintptr, owned bool) {
	pw := gp.sc(width)
	if pw < 1 {
		pw = 1
	}
	c := uint32(gp.col(argb))
	key := penCacheKey{col: c, widthTenths: int(math.Round(float64(pw * 10))), dashed: dashed}
	if p, ok := gp.pens[key]; ok {
		return p, false
	}
	if !dashed && (gp.alphaMul < 0.999 || len(gp.pens) >= gpPenCacheMax) {
		return gp.useScratchPen(c, pw), false
	}
	var p uintptr
	if st, _, _ := procGdipCreatePen1.Call(uintptr(c), f32(pw), gpUnitPixel, uintptr(unsafe.Pointer(&p))); st != 0 || p == 0 {
		return 0, false
	}
	procGdipSetPenLineCap197819.Call(p, gpLineCapRound, gpLineCapRound, gpDashCapRound)
	procGdipSetPenLineJoin.Call(p, gpLineJoinRound)
	if dashed {
		procGdipSetPenDashStyle.Call(p, gpDashStyleDash)
	}
	if gp.alphaMul >= 0.999 && len(gp.pens) < gpPenCacheMax {
		gp.pens[key] = p
		return p, false
	}
	return p, true
}

func (gp *gpGraphics) setClipRect(r Rect) {
	procGdipSetClipRect.Call(
		gp.g, f32(gp.sc(r.X)), f32(gp.sc(r.Y)), f32(gp.sc(r.W)), f32(gp.sc(r.H)), gpCombineModeReplace,
	)
}

func (gp *gpGraphics) resetClip() {
	procGdipResetClip.Call(gp.g)
}

func min32(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}
