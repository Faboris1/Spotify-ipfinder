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
	procGdipCreateSolidFill           = modGdiplus.NewProc("GdipCreateSolidFill")
	procGdipCreateLineBrush           = modGdiplus.NewProc("GdipCreateLineBrush")
	procGdipDeleteBrush               = modGdiplus.NewProc("GdipDeleteBrush")
	procGdipCreatePen1                = modGdiplus.NewProc("GdipCreatePen1")
	procGdipSetPenLineCap197819       = modGdiplus.NewProc("GdipSetPenLineCap197819")
	procGdipSetPenLineJoin            = modGdiplus.NewProc("GdipSetPenLineJoin")
	procGdipSetPenDashStyle           = modGdiplus.NewProc("GdipSetPenDashStyle")
	procGdipDeletePen                 = modGdiplus.NewProc("GdipDeletePen")
	procGdipCreatePath                = modGdiplus.NewProc("GdipCreatePath")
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

// ensureGDIPlus initializes GDI+ once for the lifetime of the process.
func ensureGDIPlus() error {
	gdipOnce.Do(func() {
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
		}
	})
	return gdipInitErr
}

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
	textWidths     map[textWidthKey]float32
	wordmarkFont   uintptr
	wordmarkOwned  bool
	wordmarkSF     uintptr
	wordmarkPart1W float32
	wordmarkReady  bool
	u16Scratch     []uint16
	spriteScratch  []byte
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
		textWidths: make(map[textWidthKey]float32, 32),
	}, nil
}

func (gp *gpGraphics) close() {
	for _, b := range gp.brushes {
		if b != 0 {
			procGdipDeleteBrush.Call(b)
		}
	}
	for _, p := range gp.pens {
		if p != 0 {
			procGdipDeletePen.Call(p)
		}
	}
	if gp.wordmarkOwned && gp.wordmarkFont != 0 {
		procGdipDeleteFont.Call(gp.wordmarkFont)
	}
	if gp.wordmarkSF != 0 {
		procGdipDeleteStringFormat.Call(gp.wordmarkSF)
	}
	for _, f := range gp.fonts {
		if f != 0 {
			procGdipDeleteFont.Call(f)
		}
	}
	for _, sf := range gp.fmts {
		if sf != 0 {
			procGdipDeleteStringFormat.Call(sf)
		}
	}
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

func (gp *gpGraphics) getSolidBrush(argb uint32) (handle uintptr, owned bool) {
	c := uint32(gp.col(argb))
	if b, ok := gp.brushes[c]; ok {
		return b, false
	}
	var b uintptr
	procGdipCreateSolidFill.Call(uintptr(c), uintptr(unsafe.Pointer(&b)))
	if b == 0 {
		return 0, false
	}
	if len(gp.brushes) < gpBrushCacheMax {
		gp.brushes[c] = b
		return b, false
	}
	return b, true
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
	var p uintptr
	procGdipCreatePen1.Call(uintptr(c), f32(pw), gpUnitPixel, uintptr(unsafe.Pointer(&p)))
	if p == 0 {
		return 0, false
	}
	procGdipSetPenLineCap197819.Call(p, gpLineCapRound, gpLineCapRound, gpDashCapRound)
	procGdipSetPenLineJoin.Call(p, gpLineJoinRound)
	if dashed {
		procGdipSetPenDashStyle.Call(p, gpDashStyleDash)
	}
	if len(gp.pens) < gpPenCacheMax {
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

func (gp *gpGraphics) roundedRectPath(r Rect, radius float32) uintptr {
	var path uintptr
	procGdipCreatePath.Call(gpFillModeAlternate, uintptr(unsafe.Pointer(&path)))
	if path == 0 {
		return 0
	}
	x, y, w, h := gp.sc(r.X), gp.sc(r.Y), gp.sc(r.W), gp.sc(r.H)
	rad := gp.sc(radius)
	if maxR := min32(w, h) / 2; rad > maxR {
		rad = maxR
	}
	d := rad * 2
	if d <= 0.1 {
		procGdipAddPathLine.Call(path, f32(x), f32(y), f32(x+w), f32(y))
		procGdipAddPathLine.Call(path, f32(x+w), f32(y), f32(x+w), f32(y+h))
		procGdipAddPathLine.Call(path, f32(x+w), f32(y+h), f32(x), f32(y+h))
		procGdipClosePathFigure.Call(path)
		return path
	}
	procGdipAddPathArc.Call(path, f32(x), f32(y), f32(d), f32(d), f32(180), f32(90))
	procGdipAddPathArc.Call(path, f32(x+w-d), f32(y), f32(d), f32(d), f32(270), f32(90))
	procGdipAddPathArc.Call(path, f32(x+w-d), f32(y+h-d), f32(d), f32(d), f32(0), f32(90))
	procGdipAddPathArc.Call(path, f32(x), f32(y+h-d), f32(d), f32(d), f32(90), f32(90))
	procGdipClosePathFigure.Call(path)
	return path
}

func (gp *gpGraphics) fillRect(r Rect, argb uint32) {
	b, owned := gp.getSolidBrush(argb)
	if b == 0 {
		return
	}
	if owned {
		defer procGdipDeleteBrush.Call(b)
	}
	procGdipFillRectangle.Call(gp.g, b, f32(gp.sc(r.X)), f32(gp.sc(r.Y)), f32(gp.sc(r.W)), f32(gp.sc(r.H)))
}

func (gp *gpGraphics) fillRectGradV(r Rect, topARGB, botARGB uint32) {
	p1 := gpPointF{X: gp.sc(r.X), Y: gp.sc(r.Y)}
	p2 := gpPointF{X: gp.sc(r.X), Y: gp.sc(r.Y + r.H)}
	var br uintptr
	procGdipCreateLineBrush.Call(
		uintptr(unsafe.Pointer(&p1)), uintptr(unsafe.Pointer(&p2)),
		gp.col(topARGB), gp.col(botARGB), gpWrapModeTileFlipXY, uintptr(unsafe.Pointer(&br)),
	)
	runtime.KeepAlive(&p1)
	runtime.KeepAlive(&p2)
	if br == 0 {
		return
	}
	defer procGdipDeleteBrush.Call(br)
	procGdipFillRectangle.Call(gp.g, br, f32(gp.sc(r.X)), f32(gp.sc(r.Y)), f32(gp.sc(r.W)), f32(gp.sc(r.H)))
}

func (gp *gpGraphics) fillRoundRect(r Rect, radius float32, argb uint32) {
	b, owned := gp.getSolidBrush(argb)
	if b == 0 {
		return
	}
	if owned {
		defer procGdipDeleteBrush.Call(b)
	}
	path := gp.roundedRectPath(r, radius)
	if path == 0 {
		return
	}
	defer procGdipDeletePath.Call(path)
	procGdipFillPath.Call(gp.g, b, path)
}

func (gp *gpGraphics) strokeRoundRect(r Rect, radius float32, argb uint32, width float32) {
	p, owned := gp.getPen(argb, width, false)
	if p == 0 {
		return
	}
	if owned {
		defer procGdipDeletePen.Call(p)
	}
	path := gp.roundedRectPath(r, radius)
	if path == 0 {
		return
	}
	defer procGdipDeletePath.Call(path)
	procGdipDrawPath.Call(gp.g, p, path)
}

func (gp *gpGraphics) fillAndStrokeRoundRect(r Rect, radius float32, fillARGB, strokeARGB uint32, strokeWidth float32) {
	path := gp.roundedRectPath(r, radius)
	if path == 0 {
		return
	}
	defer procGdipDeletePath.Call(path)
	if b, owned := gp.getSolidBrush(fillARGB); b != 0 {
		procGdipFillPath.Call(gp.g, b, path)
		if owned {
			procGdipDeleteBrush.Call(b)
		}
	}
	if p, owned := gp.getPen(strokeARGB, strokeWidth, false); p != 0 {
		procGdipDrawPath.Call(gp.g, p, path)
		if owned {
			procGdipDeletePen.Call(p)
		}
	}
}

func (gp *gpGraphics) fillEllipse(cx, cy, rx, ry float32, argb uint32) {
	b, owned := gp.getSolidBrush(argb)
	if b == 0 {
		return
	}
	if owned {
		defer procGdipDeleteBrush.Call(b)
	}
	procGdipFillEllipse.Call(gp.g, b, f32(gp.sc(cx-rx)), f32(gp.sc(cy-ry)), f32(gp.sc(rx*2)), f32(gp.sc(ry*2)))
}

func (gp *gpGraphics) drawLine(x1, y1, x2, y2 float32, argb uint32, width float32, dashed bool) {
	p, owned := gp.getPen(argb, width, dashed)
	if p == 0 {
		return
	}
	if owned {
		defer procGdipDeletePen.Call(p)
	}
	procGdipDrawLine.Call(gp.g, p, f32(gp.sc(x1)), f32(gp.sc(y1)), f32(gp.sc(x2)), f32(gp.sc(y2)))
}

func (gp *gpGraphics) drawPolyline(pts []Point, argb uint32, width float32, closed bool) {
	if len(pts) < 2 {
		return
	}
	p, owned := gp.getPen(argb, width, false)
	if p == 0 {
		return
	}
	if owned {
		defer procGdipDeletePen.Call(p)
	}
	var path uintptr
	procGdipCreatePath.Call(gpFillModeAlternate, uintptr(unsafe.Pointer(&path)))
	if path == 0 {
		return
	}
	defer procGdipDeletePath.Call(path)
	for i := 0; i < len(pts)-1; i++ {
		procGdipAddPathLine.Call(
			path,
			f32(gp.sc(pts[i].X)), f32(gp.sc(pts[i].Y)),
			f32(gp.sc(pts[i+1].X)), f32(gp.sc(pts[i+1].Y)),
		)
	}
	if closed {
		procGdipClosePathFigure.Call(path)
	}
	procGdipDrawPath.Call(gp.g, p, path)
}

func (gp *gpGraphics) drawSparkline(pts []Point, segs []CubicSegment, baseY float32, strokeARGB, topARGB, botARGB uint32) {
	if len(pts) < 2 || len(segs) == 0 {
		return
	}
	var path uintptr
	procGdipCreatePath.Call(gpFillModeAlternate, uintptr(unsafe.Pointer(&path)))
	if path == 0 {
		return
	}
	defer procGdipDeletePath.Call(path)
	gp.appendBezierSegs(path, segs)
	gp.fillSparklineArea(pts, segs, baseY, topARGB, botARGB)
	if pen, owned := gp.getPen(strokeARGB, 2.0, false); pen != 0 {
		procGdipDrawPath.Call(gp.g, pen, path)
		if owned {
			procGdipDeletePen.Call(pen)
		}
	}
}

func (gp *gpGraphics) appendBezierSegs(path uintptr, segs []CubicSegment) {
	for _, s := range segs {
		procGdipAddPathBezier.Call(
			path,
			f32(gp.sc(s.P0.X)), f32(gp.sc(s.P0.Y)),
			f32(gp.sc(s.C1.X)), f32(gp.sc(s.C1.Y)),
			f32(gp.sc(s.C2.X)), f32(gp.sc(s.C2.Y)),
			f32(gp.sc(s.P1.X)), f32(gp.sc(s.P1.Y)),
		)
	}
}

func (gp *gpGraphics) fillSparklineArea(pts []Point, segs []CubicSegment, baseY float32, topARGB, botARGB uint32) {
	minY := pts[0].Y
	for _, pt := range pts[1:] {
		if pt.Y < minY {
			minY = pt.Y
		}
	}
	var fillPath uintptr
	procGdipCreatePath.Call(gpFillModeAlternate, uintptr(unsafe.Pointer(&fillPath)))
	if fillPath == 0 {
		return
	}
	defer procGdipDeletePath.Call(fillPath)
	gp.appendBezierSegs(fillPath, segs)
	first, last := pts[0], pts[len(pts)-1]
	procGdipAddPathLine.Call(fillPath, f32(gp.sc(last.X)), f32(gp.sc(last.Y)), f32(gp.sc(last.X)), f32(gp.sc(baseY)))
	procGdipAddPathLine.Call(fillPath, f32(gp.sc(last.X)), f32(gp.sc(baseY)), f32(gp.sc(first.X)), f32(gp.sc(baseY)))
	procGdipClosePathFigure.Call(fillPath)
	p1 := gpPointF{X: gp.sc(first.X), Y: gp.sc(minY)}
	p2 := gpPointF{X: gp.sc(first.X), Y: gp.sc(baseY)}
	var br uintptr
	procGdipCreateLineBrush.Call(
		uintptr(unsafe.Pointer(&p1)), uintptr(unsafe.Pointer(&p2)),
		gp.col(topARGB), gp.col(botARGB), gpWrapModeTileFlipXY, uintptr(unsafe.Pointer(&br)),
	)
	runtime.KeepAlive(&p1)
	runtime.KeepAlive(&p2)
	if br != 0 {
		defer procGdipDeleteBrush.Call(br)
		procGdipFillPath.Call(gp.g, br, fillPath)
	}
}

func min32(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}
