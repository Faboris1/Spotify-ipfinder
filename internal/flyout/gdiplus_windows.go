//go:build windows

package flyout

import (
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"syscall"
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
	procGdipDrawEllipse               = modGdiplus.NewProc("GdipDrawEllipse")
	procGdipFillEllipse               = modGdiplus.NewProc("GdipFillEllipse")
	procGdipDrawArc                   = modGdiplus.NewProc("GdipDrawArc")
	procGdipFillPolygon               = modGdiplus.NewProc("GdipFillPolygon")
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

	gdipOnce     sync.Once
	gdipInitErr  error
	gdipToken    uintptr
	fontOnce     sync.Once
	primaryFont  string
	semiboldFont string
)

// uiFontOpticalK compensates Rubik's asymmetric OS/2 vertical metrics
// (usWinAscent=1066, usWinDescent=466, capHeight=700) so single-line pills,
// badges, buttons, and hero rows sit optically centered under GenericTypographic.
// Empirically calibrated at 96 & 144 DPI: 0.0px error on pills/badges/CTA/Restart,
// <=1.0px on mixed-case rows without descenders.
const uiFontOpticalK float32 = 0.040

func uiFontOpticalDY(size float32) float32 {
	if ensureUIFontFamilies().regular.fam != 0 {
		return size * uiFontOpticalK
	}
	return 0
}

const (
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
		if r != 0 {
			gdipInitErr = fmt.Errorf("gdiplus startup failed: status %d", r)
			return
		}
		gdipToken = tok
	})
	return gdipInitErr
}

func resolveFontFaces() (string, string) {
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
	if r == 0 && fam != 0 {
		procGdipDeleteFontFamily.Call(fam)
		return true
	}
	return false
}

func f32(v float32) uintptr {
	return uintptr(math.Float32bits(v))
}

type gpGraphics struct {
	hdc      uintptr
	g        uintptr
	scale    float64
	alphaMul float64
	fonts    map[fontCacheKey]uintptr
	fmts     map[fmtCacheKey]uintptr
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
		hdc:      hdc,
		g:        g,
		scale:    scale,
		alphaMul: 1,
		fonts:    make(map[fontCacheKey]uintptr, 12),
		fmts:     make(map[fmtCacheKey]uintptr, 6),
	}, nil
}

func (gp *gpGraphics) close() {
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

func (gp *gpGraphics) newSolidBrush(argb uint32) uintptr {
	var b uintptr
	procGdipCreateSolidFill.Call(gp.col(argb), uintptr(unsafe.Pointer(&b)))
	return b
}

func (gp *gpGraphics) newPen(argb uint32, width float32, dashed bool) uintptr {
	var p uintptr
	pw := gp.sc(width)
	if pw < 1 {
		pw = 1
	}
	procGdipCreatePen1.Call(gp.col(argb), f32(pw), gpUnitPixel, uintptr(unsafe.Pointer(&p)))
	if p != 0 {
		procGdipSetPenLineCap197819.Call(p, gpLineCapRound, gpLineCapRound, gpDashCapRound)
		procGdipSetPenLineJoin.Call(p, gpLineJoinRound)
		if dashed {
			procGdipSetPenDashStyle.Call(p, gpDashStyleDash)
		}
	}
	return p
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
	b := gp.newSolidBrush(argb)
	if b == 0 {
		return
	}
	defer procGdipDeleteBrush.Call(b)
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
	if br == 0 {
		return
	}
	defer procGdipDeleteBrush.Call(br)
	procGdipFillRectangle.Call(gp.g, br, f32(gp.sc(r.X)), f32(gp.sc(r.Y)), f32(gp.sc(r.W)), f32(gp.sc(r.H)))
}

func (gp *gpGraphics) fillRoundRect(r Rect, radius float32, argb uint32) {
	b := gp.newSolidBrush(argb)
	if b == 0 {
		return
	}
	defer procGdipDeleteBrush.Call(b)
	path := gp.roundedRectPath(r, radius)
	if path == 0 {
		return
	}
	defer procGdipDeletePath.Call(path)
	procGdipFillPath.Call(gp.g, b, path)
}

func (gp *gpGraphics) strokeRoundRect(r Rect, radius float32, argb uint32, width float32) {
	p := gp.newPen(argb, width, false)
	if p == 0 {
		return
	}
	defer procGdipDeletePen.Call(p)
	path := gp.roundedRectPath(r, radius)
	if path == 0 {
		return
	}
	defer procGdipDeletePath.Call(path)
	procGdipDrawPath.Call(gp.g, p, path)
}

func (gp *gpGraphics) fillEllipse(cx, cy, rx, ry float32, argb uint32) {
	b := gp.newSolidBrush(argb)
	if b == 0 {
		return
	}
	defer procGdipDeleteBrush.Call(b)
	procGdipFillEllipse.Call(gp.g, b, f32(gp.sc(cx-rx)), f32(gp.sc(cy-ry)), f32(gp.sc(rx*2)), f32(gp.sc(ry*2)))
}

func (gp *gpGraphics) strokeEllipse(cx, cy, rx, ry float32, argb uint32, width float32) {
	p := gp.newPen(argb, width, false)
	if p == 0 {
		return
	}
	defer procGdipDeletePen.Call(p)
	procGdipDrawEllipse.Call(gp.g, p, f32(gp.sc(cx-rx)), f32(gp.sc(cy-ry)), f32(gp.sc(rx*2)), f32(gp.sc(ry*2)))
}

func (gp *gpGraphics) drawLine(x1, y1, x2, y2 float32, argb uint32, width float32, dashed bool) {
	p := gp.newPen(argb, width, dashed)
	if p == 0 {
		return
	}
	defer procGdipDeletePen.Call(p)
	procGdipDrawLine.Call(gp.g, p, f32(gp.sc(x1)), f32(gp.sc(y1)), f32(gp.sc(x2)), f32(gp.sc(y2)))
}

func (gp *gpGraphics) drawArc(cx, cy, rx, ry, startDeg, sweepDeg float32, argb uint32, width float32) {
	p := gp.newPen(argb, width, false)
	if p == 0 {
		return
	}
	defer procGdipDeletePen.Call(p)
	procGdipDrawArc.Call(
		gp.g, p,
		f32(gp.sc(cx-rx)), f32(gp.sc(cy-ry)), f32(gp.sc(rx*2)), f32(gp.sc(ry*2)),
		f32(startDeg), f32(sweepDeg),
	)
}

func (gp *gpGraphics) drawPolyline(pts []Point, argb uint32, width float32, closed bool) {
	if len(pts) < 2 {
		return
	}
	p := gp.newPen(argb, width, false)
	if p == 0 {
		return
	}
	defer procGdipDeletePen.Call(p)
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

func (gp *gpGraphics) fillPolygon(pts []Point, argb uint32) {
	if len(pts) < 3 {
		return
	}
	b := gp.newSolidBrush(argb)
	if b == 0 {
		return
	}
	defer procGdipDeleteBrush.Call(b)
	buf := make([]gpPointF, len(pts))
	for i, pt := range pts {
		buf[i] = gpPointF{X: gp.sc(pt.X), Y: gp.sc(pt.Y)}
	}
	procGdipFillPolygon.Call(gp.g, b, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), gpFillModeAlternate)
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
	if pen := gp.newPen(strokeARGB, 2.0, false); pen != 0 {
		defer procGdipDeletePen.Call(pen)
		procGdipDrawPath.Call(gp.g, pen, path)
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
	if br != 0 {
		defer procGdipDeleteBrush.Call(br)
		procGdipFillPath.Call(gp.g, br, fillPath)
	}
}

func (gp *gpGraphics) getFont(size float32, weight int) uintptr {
	px := gp.sc(size)
	key := fontCacheKey{sizeTenths: int(math.Round(float64(px * 10))), weight: weight}
	if f, ok := gp.fonts[key]; ok {
		return f
	}
	f := gp.createFont(px, weight)
	gp.fonts[key] = f
	return f
}

func (gp *gpGraphics) createFont(px float32, weight int) uintptr {
	if f := createEmbeddedUIFont(px, weight); f != 0 {
		return f
	}
	return gp.createFallbackFont(px, weight)
}

func (gp *gpGraphics) createFallbackFont(px float32, weight int) uintptr {
	primary, semi := resolveFontFaces()
	face := primary
	if weight >= 600 && weight < 700 && semi != "" {
		face = semi
	}
	if face != "" && weight >= 600 && weight < 700 {
		var lf gpLogfontW
		lf.LfHeight = -int32(math.Round(float64(px)))
		lf.LfWeight = int32(weight)
		if u16, err := syscall.UTF16FromString(primary); err == nil {
			copy(lf.LfFaceName[:], u16)
		}
		var font uintptr
		if r, _, _ := procGdipCreateFontFromLogfontW.Call(gp.hdc, uintptr(unsafe.Pointer(&lf)), uintptr(unsafe.Pointer(&font))); r == 0 && font != 0 {
			return font
		}
	}
	var fam uintptr
	if face != "" {
		if u16, err := syscall.UTF16PtrFromString(face); err == nil {
			procGdipCreateFontFamilyFromName.Call(uintptr(unsafe.Pointer(u16)), 0, uintptr(unsafe.Pointer(&fam)))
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
	b := gp.newSolidBrush(argb)
	if font == 0 || sf == 0 || b == 0 {
		if b != 0 {
			procGdipDeleteBrush.Call(b)
		}
		return
	}
	defer procGdipDeleteBrush.Call(b)
	u16, err := syscall.UTF16FromString(strings.ReplaceAll(text, "\x00", ""))
	if err != nil || len(u16) <= 1 {
		return
	}
	var dx, dy float32
	if !wrap {
		if align == gpStringAlignCenter && ensureUIFontFamilies().regular.fam != 0 {
			// Counteract GDI+ AntiAliasGridFit leftward snap relative to HighQuality rounded pills.
			dx = 0.5
		}
		dy = uiFontOpticalDY(size)
	}
	rf := gpRectF{X: gp.sc(r.X + dx), Y: gp.sc(r.Y + dy), W: gp.sc(r.W), H: gp.sc(r.H)}
	procGdipDrawString.Call(
		gp.g, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1),
		font, uintptr(unsafe.Pointer(&rf)), sf, b,
	)
}

func (gp *gpGraphics) measureTextWidth(text string, size float32, weight int) float32 {
	if text == "" {
		return 0
	}
	font := gp.getFont(size, weight)
	sf := gp.getStringFormat(gpStringAlignNear, false)
	if font == 0 || sf == 0 {
		return 0
	}
	u16, err := syscall.UTF16FromString(strings.ReplaceAll(text, "\x00", ""))
	if err != nil || len(u16) <= 1 {
		return 0
	}
	layout := gpRectF{X: 0, Y: 0, W: gp.sc(400), H: gp.sc(48)}
	var bound gpRectF
	procGdipMeasureString.Call(
		gp.g, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1),
		font, uintptr(unsafe.Pointer(&layout)), sf, uintptr(unsafe.Pointer(&bound)), 0, 0,
	)
	return float32(float64(bound.W) / gp.scale)
}

func (gp *gpGraphics) drawPARGBSprite(r Rect, pixels []byte, w, h int) {
	if w <= 0 || h <= 0 || len(pixels) < w*h*4 {
		return
	}
	src := pixels[:w*h*4]
	if gp.alphaMul < 0.999 {
		src = scalePARGBAlpha(src, Clamp01(gp.alphaMul))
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

func scalePARGBAlpha(src []byte, mul float64) []byte {
	tmp := make([]byte, len(src))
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

func min32(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}
