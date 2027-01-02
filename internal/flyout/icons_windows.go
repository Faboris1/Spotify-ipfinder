//go:build windows

package flyout

import (
	"math"
	"sync"

	"github.com/Faboris1/Spotify-ipfinder/internal/brand"
)

const (
	brandScanFrames     = 12
	brandSpriteCacheMax = 64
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

// iconGrid maps a 24x24 coordinate grid onto logical pixels for animated
// custom icons (EQ bars, stroke-drawn checkmark, and notification badges).
type iconGrid struct {
	gp   *gpGraphics
	x0   float32
	y0   float32
	unit float32 // size / 24.0
}

func newIconGrid(gp *gpGraphics, cx, cy, size float32) iconGrid {
	return iconGrid{
		gp:   gp,
		x0:   cx - size/2,
		y0:   cy - size/2,
		unit: size / 24.0,
	}
}

func (g iconGrid) pt(x, y float32) Point {
	return Point{X: g.x0 + x*g.unit, Y: g.y0 + y*g.unit}
}

func (g iconGrid) fillCircle(cx, cy, r float32, argb uint32) {
	c := g.pt(cx, cy)
	rr := r * g.unit
	g.gp.fillEllipse(c.X, c.Y, rr, rr, argb)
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
	if gp == nil {
		return
	}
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
	if math.IsNaN(eqTime) || math.IsInf(eqTime, 0) {
		eqTime = 0
	}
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
	if gp == nil || size <= 0 {
		return
	}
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
	drawLucideIcon(gp, lucideX, cx, cy, size, argb)
}

func drawIconScanRadar(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucideSearch, cx, cy, size, argb)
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
	drawLucideIcon(gp, lucideCircleX, cx, cy, size, argb)
}

func drawIconPulseBolt(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucideActivity, cx, cy, size, argb)
}

func drawIconRefresh(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucideRefreshCW, cx, cy, size, argb)
}

func drawIconUndoRestore(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucideRotateCCW, cx, cy, size, argb)
}

func drawIconPlayTriangle(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucidePlay, cx, cy, size, argb)
}

func drawIconCrownStar(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucideCrown, cx, cy, size, argb)
}

func drawIconCheckCircle(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucideCircleCheck, cx, cy, size, argb)
}

func drawIconMinusCircle(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucideCircleMinus, cx, cy, size, argb)
}

func drawIconAlertTriangle(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucideTriangleAlert, cx, cy, size, argb)
}

func drawIconShield(gp *gpGraphics, cx, cy, size float32, argb uint32, checked bool) {
	if checked {
		drawLucideIcon(gp, lucideShieldCheck, cx, cy, size, argb)
		return
	}
	drawLucideIcon(gp, lucideShield, cx, cy, size, argb)
}

func drawIconTrash(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucideTrash2, cx, cy, size, argb)
}

func drawIconFolder(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucideFolder, cx, cy, size, argb)
}

func drawIconFileLog(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucideFileText, cx, cy, size, argb)
}

func drawIconUpdateArrowOnBg(gp *gpGraphics, cx, cy, size float32, argb uint32, hasUpdate bool, haloBg uint32) {
	drawLucideIcon(gp, lucideCloudDownload, cx, cy, size, argb)
	if hasUpdate {
		g := newIconGrid(gp, cx, cy, size)
		g.fillCircle(20.5, 4.0, 4.2, haloBg)
		g.fillCircle(20.5, 4.0, 3.0, ColorWarnAmber)
	}
}

func drawIconPowerQuit(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucidePower, cx, cy, size, argb)
}

func drawIconExternalArrow(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucideArrowUpRight, cx, cy, size, argb)
}

func drawIconSignalEmpty(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	drawLucideIcon(gp, lucideRadio, cx, cy, size, argb)
}

func drawIconSignalScanning(gp *gpGraphics, cx, cy, size float32, eqTime float64, reducedMotion bool) {
	if gp == nil || size <= 0 {
		return
	}
	if reducedMotion {
		drawLucideIcon(gp, lucideRadio, cx, cy, size, ColorBrandGreenHover)
		return
	}
	if math.IsNaN(eqTime) || math.IsInf(eqTime, 0) {
		eqTime = 0
	}
	const period = 1.6
	phase := math.Mod(eqTime/period, 1.0)
	if phase < 0 {
		phase += 1.0
	}

	layers := lucideRadioLayerCommands()
	fadeIns := [3][2]float64{{0.00, 0.18}, {0.20, 0.38}, {0.40, 0.58}}
	for i := 0; i < 3; i++ {
		w := radarCumulativeWeight(phase, fadeIns[i][0], fadeIns[i][1])
		drawCachedSVG(gp, int(lucideIconCount)+i, layers[i], cx, cy, size, LerpARGB(ColorTextMuted, ColorBrandGreenHover, w))
	}
}

func radarCumulativeWeight(phase, fadeInStart, fadeInEnd float64) float64 {
	const (
		fadeOutStart = 0.72
		fadeOutEnd   = 0.92
	)
	if phase < fadeInStart || phase >= fadeOutEnd {
		return 0.0
	}
	if phase < fadeInEnd {
		return EaseOutCubic((phase - fadeInStart) / (fadeInEnd - fadeInStart))
	}
	if phase < fadeOutStart {
		return 1.0
	}
	return 1.0 - EaseInCubic((phase-fadeOutStart)/(fadeOutEnd-fadeOutStart))
}
