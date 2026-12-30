//go:build windows

package flyout

import (
	"math"
	"sync"

	"github.com/Faboris1/Spotify-ipfinder/internal/brand"
)

const (
	brandScanFrames     = 12
	brandSpriteCacheMax = 32
)

type brandSpriteKey struct {
	size   int
	status brand.Status
	frame  int
}

var (
	brandSpriteMu    sync.Mutex
	brandSpriteCache = make(map[brandSpriteKey][]byte, brandSpriteCacheMax)
)

// iconGrid maps a strict 24x24 Lucide/Spotify coordinate grid onto logical pixels.
type iconGrid struct {
	gp   *gpGraphics
	x0   float32
	y0   float32
	unit float32 // size / 24.0
	sw   float32 // optical stroke width = max(1.25, 1.9 * size / 24.0)
}

func newIconGrid(gp *gpGraphics, cx, cy, size float32) iconGrid {
	u := size / 24.0
	sw := 1.9 * u
	if sw < 1.25 {
		sw = 1.25
	}
	return iconGrid{
		gp:   gp,
		x0:   cx - size/2,
		y0:   cy - size/2,
		unit: u,
		sw:   sw,
	}
}

func (g iconGrid) pt(x, y float32) Point {
	return Point{X: g.x0 + x*g.unit, Y: g.y0 + y*g.unit}
}

func (g iconGrid) line(x1, y1, x2, y2 float32, argb uint32) {
	p1, p2 := g.pt(x1, y1), g.pt(x2, y2)
	g.gp.drawLine(p1.X, p1.Y, p2.X, p2.Y, argb, g.sw, false)
}

func (g iconGrid) poly(coords [][2]float32, argb uint32, closed bool) {
	pts := make([]Point, len(coords))
	for i, c := range coords {
		pts[i] = g.pt(c[0], c[1])
	}
	g.gp.drawPolyline(pts, argb, g.sw, closed)
}

func (g iconGrid) fillPoly(coords [][2]float32, argb uint32) {
	pts := make([]Point, len(coords))
	for i, c := range coords {
		pts[i] = g.pt(c[0], c[1])
	}
	g.gp.fillPolygon(pts, argb)
}

func (g iconGrid) circle(cx, cy, r float32, argb uint32) {
	c := g.pt(cx, cy)
	rr := r * g.unit
	g.gp.strokeEllipse(c.X, c.Y, rr, rr, argb, g.sw)
}

func (g iconGrid) circleStroke(cx, cy, r, sw float32, argb uint32) {
	c := g.pt(cx, cy)
	rr := r * g.unit
	g.gp.strokeEllipse(c.X, c.Y, rr, rr, argb, sw)
}

func (g iconGrid) fillCircle(cx, cy, r float32, argb uint32) {
	c := g.pt(cx, cy)
	rr := r * g.unit
	g.gp.fillEllipse(c.X, c.Y, rr, rr, argb)
}

func (g iconGrid) arc(cx, cy, r, startDeg, sweepDeg float32, argb uint32) {
	c := g.pt(cx, cy)
	rr := r * g.unit
	g.gp.drawArc(c.X, c.Y, rr, rr, startDeg, sweepDeg, argb, g.sw)
}

func cachedBrandSprite(size int, status brand.Status, frame int) []byte {
	if size < 1 {
		size = 1
	}
	if frame < 0 {
		frame = -1
	} else {
		frame %= brandScanFrames
	}
	key := brandSpriteKey{size: size, status: status, frame: frame}
	brandSpriteMu.Lock()
	if px, ok := brandSpriteCache[key]; ok {
		brandSpriteMu.Unlock()
		return px
	}
	brandSpriteMu.Unlock()

	phase := -1.0
	if frame >= 0 {
		phase = float64(frame) / float64(brandScanFrames)
	}
	px := brand.RenderPremulBGRABytes(size, status, phase)

	brandSpriteMu.Lock()
	if len(brandSpriteCache) >= brandSpriteCacheMax {
		clear(brandSpriteCache)
	}
	brandSpriteCache[key] = px
	brandSpriteMu.Unlock()
	return px
}

func brandStatusForState(state string) brand.Status {
	switch state {
	case "ok":
		return brand.StatusOK
	case "scanning":
		return brand.StatusScan
	case "suspect", "pending", "needs_apply", "offline", "cooldown":
		return brand.StatusAmber
	case "error":
		return brand.StatusRed
	default:
		return brand.StatusGray
	}
}

func drawBrandEmblem(gp *gpGraphics, r Rect, status brand.Status, frame int) {
	px := int(math.Round(float64(min32(r.W, r.H)) * gp.scale))
	if px < 1 {
		px = 1
	}
	gp.drawPARGBSprite(r, cachedBrandSprite(px, status, frame), px, px)
}

func drawIconStatusEmblem(gp *gpGraphics, r Rect, status brand.Status) {
	drawBrandEmblem(gp, r, status, -1)
}

func drawIconSignalWaveScan(gp *gpGraphics, r Rect, eqTime float64) {
	phase := math.Mod(eqTime*0.85, 1.0)
	if phase < 0 {
		phase += 1.0
	}
	frame := int(phase * float64(brandScanFrames))
	if frame >= brandScanFrames {
		frame = brandScanFrames - 1
	}
	drawBrandEmblem(gp, r, brand.StatusScan, frame)
}

func drawIconEQ(gp *gpGraphics, cx, cy, size float32, argb uint32, bars [3]float64) {
	g := newIconGrid(gp, cx, cy, size)
	const barW = float32(4.2)
	const minH = float32(4.4)
	const maxH = float32(20.0)
	centers := [3]float32{5.5, 12.0, 18.5}
	w := barW * g.unit
	for i := 0; i < 3; i++ {
		h := (minH + float32(Clamp01(bars[i]))*(maxH-minH)) * g.unit
		c := g.pt(centers[i], 12.0)
		gp.fillRoundRect(Rect{c.X - w/2, c.Y - h/2, w, h}, w/2, argb)
	}
}

func drawIconClose(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	g := newIconGrid(gp, cx, cy, size)
	g.line(6.5, 6.5, 17.5, 17.5, argb)
	g.line(17.5, 6.5, 6.5, 17.5, argb)
}

func drawIconScanRadar(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	// Lucide Search: clean magnifying glass with handle meeting perimeter at 45 deg.
	g := newIconGrid(gp, cx, cy, size)
	g.circle(10.5, 10.5, 6.5, argb)
	g.line(15.1, 15.1, 20.5, 20.5, argb)
}

func drawIconCheckmark(gp *gpGraphics, cx, cy, size float32, argb uint32, progress float64) {
	p := Clamp01(progress)
	if p <= 0 {
		return
	}
	g := newIconGrid(gp, cx, cy, size)
	sw := 2.2 * g.unit
	if sw < 1.4 {
		sw = 1.4
	}
	p0 := g.pt(4.5, 12.5)
	p1 := g.pt(9.5, 17.5)
	p2 := g.pt(19.5, 6.8)
	const split = 0.33
	if p <= split {
		t := float32(p / split)
		mid := Point{p0.X + (p1.X-p0.X)*t, p0.Y + (p1.Y-p0.Y)*t}
		gp.drawPolyline([]Point{p0, mid}, argb, sw, false)
		return
	}
	t := float32((p - split) / (1 - split))
	end := Point{p1.X + (p2.X-p1.X)*t, p1.Y + (p2.Y-p1.Y)*t}
	gp.drawPolyline([]Point{p0, p1, end}, argb, sw, false)
}

func drawIconErrorCross(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	g := newIconGrid(gp, cx, cy, size)
	g.circle(12, 12, 9.0, argb)
	g.line(9.0, 9.0, 15.0, 15.0, argb)
	g.line(15.0, 9.0, 9.0, 15.0, argb)
}

func drawIconPulseBolt(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	// Lucide Activity.
	g := newIconGrid(gp, cx, cy, size)
	g.poly([][2]float32{
		{2.5, 12}, {6.5, 12}, {9.5, 4.5}, {14.5, 19.5}, {17.5, 12}, {21.5, 12},
	}, argb, false)
}

func drawIconRefresh(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	// Lucide RotateCw: arc 15..315 deg CW, tangent tail into flush 90 deg arrowhead.
	g := newIconGrid(gp, cx, cy, size)
	const r = float32(8.2)
	const endRad = -45.0 * math.Pi / 180.0
	endX := 12.0 + r*float32(math.Cos(endRad))
	endY := 12.0 + r*float32(math.Sin(endRad))
	tipX := endX + 1.4
	tipY := endY + 1.4
	g.arc(12, 12, r, 15, 300, argb)
	g.line(endX, endY, tipX, tipY, argb)
	g.poly([][2]float32{{tipX, tipY - 4.6}, {tipX, tipY}, {tipX - 4.6, tipY}}, argb, false)
}

func drawIconUndoRestore(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	// Lucide RotateCcw: exact horizontal mirror of RotateCw (arc 225..165 deg CW).
	g := newIconGrid(gp, cx, cy, size)
	const r = float32(8.2)
	const endRad = -135.0 * math.Pi / 180.0
	endX := 12.0 + r*float32(math.Cos(endRad))
	endY := 12.0 + r*float32(math.Sin(endRad))
	tipX := endX - 1.4
	tipY := endY + 1.4
	g.arc(12, 12, r, 225, 300, argb)
	g.line(endX, endY, tipX, tipY, argb)
	g.poly([][2]float32{{tipX, tipY - 4.6}, {tipX, tipY}, {tipX + 4.6, tipY}}, argb, false)
}

func drawIconPlayTriangle(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	// +0.8 optical right offset balances triangular visual mass.
	g := newIconGrid(gp, cx, cy, size)
	g.fillPoly([][2]float32{{8.0, 5.5}, {19.0, 12.0}, {8.0, 18.5}}, argb)
}

func drawIconCrownStar(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	g := newIconGrid(gp, cx, cy, size)
	g.poly([][2]float32{
		{3.5, 18.5}, {4.5, 8.5}, {8.8, 12.5}, {12, 5.5},
		{15.2, 12.5}, {19.5, 8.5}, {20.5, 18.5},
	}, argb, true)
}

func drawIconCheckCircle(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	g := newIconGrid(gp, cx, cy, size)
	g.circle(12, 12, 9.0, argb)
	g.poly([][2]float32{{8.2, 12.2}, {10.8, 14.8}, {16.0, 9.4}}, argb, false)
}

func drawIconMinusCircle(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	g := newIconGrid(gp, cx, cy, size)
	g.circle(12, 12, 9.0, argb)
	g.line(8.0, 12, 16.0, 12, argb)
}

func drawIconAlertTriangle(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	// Lucide TriangleAlert.
	g := newIconGrid(gp, cx, cy, size)
	g.poly([][2]float32{{12, 3.2}, {21.2, 19.6}, {2.8, 19.6}}, argb, true)
	g.line(12, 9.2, 12, 13.6, argb)
	dotR := 1.25 * g.unit
	if dotR < 0.9 {
		dotR = 0.9
	}
	c := g.pt(12, 16.6)
	gp.fillEllipse(c.X, c.Y, dotR, dotR, argb)
}

func drawIconShield(gp *gpGraphics, cx, cy, size float32, argb uint32, checked bool) {
	// Lucide Shield / ShieldCheck.
	g := newIconGrid(gp, cx, cy, size)
	g.poly([][2]float32{
		{12, 2.5}, {19.5, 5.5}, {19.5, 11.5}, {17.5, 16.5},
		{12, 21.5}, {6.5, 16.5}, {4.5, 11.5}, {4.5, 5.5},
	}, argb, true)
	if checked {
		g.poly([][2]float32{{8.8, 12.0}, {11.0, 14.2}, {15.4, 9.6}}, argb, false)
	}
}

func drawIconTrash(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	// Lucide Trash2.
	g := newIconGrid(gp, cx, cy, size)
	g.line(3.5, 6, 20.5, 6, argb)
	g.poly([][2]float32{{8.5, 6}, {8.5, 3.5}, {15.5, 3.5}, {15.5, 6}}, argb, false)
	g.poly([][2]float32{{5.5, 6}, {6.5, 20.5}, {17.5, 20.5}, {18.5, 6}}, argb, false)
	g.line(10, 10.5, 10, 16.5, argb)
	g.line(14, 10.5, 14, 16.5, argb)
}

func drawIconFolder(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	// Lucide Folder.
	g := newIconGrid(gp, cx, cy, size)
	g.poly([][2]float32{
		{3, 5.5}, {9.5, 5.5}, {11.5, 8}, {21, 8}, {21, 19.5}, {3, 19.5},
	}, argb, true)
}

func drawIconFileLog(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	// Lucide FileText.
	g := newIconGrid(gp, cx, cy, size)
	g.poly([][2]float32{
		{5.5, 2.5}, {14, 2.5}, {18.5, 7}, {18.5, 21.5}, {5.5, 21.5},
	}, argb, true)
	g.poly([][2]float32{{14, 2.5}, {14, 7}, {18.5, 7}}, argb, false)
	g.line(8.5, 12.5, 15.5, 12.5, argb)
	g.line(8.5, 16.5, 13.5, 16.5, argb)
}

func drawIconUpdateArrow(gp *gpGraphics, cx, cy, size float32, argb uint32, hasUpdate bool) {
	// Lucide Upload with haloed amber notification badge.
	g := newIconGrid(gp, cx, cy, size)
	g.line(12, 15.5, 12, 4.5, argb)
	g.poly([][2]float32{{7.5, 9}, {12, 4.5}, {16.5, 9}}, argb, false)
	g.poly([][2]float32{{4.5, 15.5}, {4.5, 19.5}, {19.5, 19.5}, {19.5, 15.5}}, argb, false)
	if hasUpdate {
		g.fillCircle(20.5, 4.0, 4.2, ColorBgCard)
		g.fillCircle(20.5, 4.0, 3.0, ColorWarnAmber)
	}
}

func drawIconPowerQuit(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	// Lucide Power.
	g := newIconGrid(gp, cx, cy, size)
	g.arc(12, 12.5, 7.8, -55, 290, argb)
	g.line(12, 3.2, 12, 11.2, argb)
}

func drawIconExternalArrow(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	// Lucide ArrowUpRight.
	g := newIconGrid(gp, cx, cy, size)
	g.line(7, 17, 17, 7, argb)
	g.poly([][2]float32{{8.5, 7}, {17, 7}, {17, 15.5}}, argb, false)
}

func drawIconSignalEmpty(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	// Lucide Radio: symmetric left/right broadcast waves inside subtle outer ring.
	g := newIconGrid(gp, cx, cy, size)
	g.circleStroke(12, 12, 11.0, max32(1.25, g.sw*0.55), ColorBorderSubtle)
	g.arc(12, 12, 8.2, 140, 80, argb)
	g.arc(12, 12, 8.2, -40, 80, argb)
	g.arc(12, 12, 4.8, 140, 80, argb)
	g.arc(12, 12, 4.8, -40, 80, argb)
	g.fillCircle(12, 12, 1.6, argb)
}

func max32(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}
