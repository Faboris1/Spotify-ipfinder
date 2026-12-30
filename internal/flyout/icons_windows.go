//go:build windows

package flyout

import "math"

func drawIconStatusEmblem(gp *gpGraphics, r Rect, accentARGB uint32) {
	cx := r.X + r.W/2
	cy := r.Y + r.H/2
	gp.fillEllipse(cx, cy, r.W/2, r.H/2, ColorBgCanvas)
	gp.strokeEllipse(cx, cy, 11.5, 11.5, accentARGB, 2.5)
	gp.fillEllipse(cx, cy, 4.8, 4.8, accentARGB)
}

func drawIconEQ(gp *gpGraphics, cx, cy, size float32, argb uint32, bars [3]float64) {
	scale := size / 14.0
	barW := 3.0 * scale
	gap := 2.0 * scale
	totalW := barW*3 + gap*2
	startX := cx - totalW/2
	maxH := size * 0.92
	minH := 3.0 * scale
	for i := 0; i < 3; i++ {
		bh := minH + float32(Clamp01(bars[i]))*(maxH-minH)
		bx := startX + float32(i)*(barW+gap)
		by := cy - bh/2
		gp.fillRoundRect(Rect{bx, by, barW, bh}, barW/2, argb)
	}
}

func drawIconClose(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	h := size * 0.36
	gp.drawLine(cx-h, cy-h, cx+h, cy+h, argb, 1.6, false)
	gp.drawLine(cx+h, cy-h, cx-h, cy+h, argb, 1.6, false)
}

func drawIconScanRadar(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	rOuter := size * 0.44
	rInner := size * 0.24
	gp.drawArc(cx, cy, rOuter, rOuter, -45, 270, argb, 1.6)
	gp.drawArc(cx, cy, rInner, rInner, -45, 270, argb, 1.5)
	gp.drawLine(cx, cy, cx+rOuter*0.72, cy-rOuter*0.72, argb, 1.6, false)
	gp.fillEllipse(cx, cy, size*0.09, size*0.09, argb)
}

func drawIconCheckmark(gp *gpGraphics, cx, cy, size float32, argb uint32, progress float64) {
	p := Clamp01(progress)
	if p <= 0 {
		return
	}
	p0 := Point{cx - size*0.34, cy + size*0.02}
	p1 := Point{cx - size*0.08, cy + size*0.28}
	p2 := Point{cx + size*0.36, cy - size*0.26}
	const split = 0.38
	if p <= split {
		t := float32(p / split)
		mid := Point{p0.X + (p1.X-p0.X)*t, p0.Y + (p1.Y-p0.Y)*t}
		gp.drawPolyline([]Point{p0, mid}, argb, 2.0, false)
		return
	}
	t := float32((p - split) / (1 - split))
	end := Point{p1.X + (p2.X-p1.X)*t, p1.Y + (p2.Y-p1.Y)*t}
	gp.drawPolyline([]Point{p0, p1, end}, argb, 2.0, false)
}

func drawIconErrorCross(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	r := size * 0.44
	d := size * 0.20
	gp.strokeEllipse(cx, cy, r, r, argb, 1.6)
	gp.drawLine(cx-d, cy-d, cx+d, cy+d, argb, 1.6, false)
	gp.drawLine(cx+d, cy-d, cx-d, cy+d, argb, 1.6, false)
}

func drawIconPulseBolt(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	s := size * 0.48
	pts := []Point{
		{cx - s, cy + s*0.05},
		{cx - s*0.42, cy + s*0.05},
		{cx - s*0.18, cy - s*0.72},
		{cx + s*0.14, cy + s*0.72},
		{cx + s*0.38, cy + s*0.05},
		{cx + s, cy + s*0.05},
	}
	gp.drawPolyline(pts, argb, 1.6, false)
}

func drawIconRefresh(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	r := size * 0.40
	gp.drawArc(cx, cy, r, r, -50, 295, argb, 1.6)
	tipX := cx + r*float32(math.Cos(-50*math.Pi/180))
	tipY := cy + r*float32(math.Sin(-50*math.Pi/180))
	gp.drawLine(tipX, tipY, tipX-size*0.24, tipY-size*0.04, argb, 1.6, false)
	gp.drawLine(tipX, tipY, tipX-size*0.04, tipY-size*0.24, argb, 1.6, false)
}

func drawIconPlayTriangle(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	// +1px optical horizontal offset centers the triangle mass visually.
	ox := cx + 1.0
	h := size * 0.46
	w := size * 0.42
	pts := []Point{
		{ox - w*0.75, cy - h},
		{ox + w*1.05, cy},
		{ox - w*0.75, cy + h},
	}
	gp.fillPolygon(pts, argb)
}

func drawIconCrownStar(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	s := size * 0.46
	pts := []Point{
		{cx - s, cy + s*0.62},
		{cx - s*0.92, cy - s*0.35},
		{cx - s*0.38, cy + s*0.12},
		{cx, cy - s*0.65},
		{cx + s*0.38, cy + s*0.12},
		{cx + s*0.92, cy - s*0.35},
		{cx + s, cy + s*0.62},
	}
	gp.drawPolyline(pts, argb, 1.5, true)
}

func drawIconCheckCircle(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	r := size * 0.44
	gp.strokeEllipse(cx, cy, r, r, argb, 1.4)
	drawIconCheckmark(gp, cx, cy, size*0.62, argb, 1)
}

func drawIconMinusCircle(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	r := size * 0.44
	d := size * 0.22
	gp.strokeEllipse(cx, cy, r, r, argb, 1.4)
	gp.drawLine(cx-d, cy, cx+d, cy, argb, 1.4, false)
}

func drawIconAlertTriangle(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	s := size * 0.46
	pts := []Point{
		{cx, cy - s*0.88},
		{cx + s, cy + s*0.78},
		{cx - s, cy + s*0.78},
	}
	gp.drawPolyline(pts, argb, 1.5, true)
	gp.drawLine(cx, cy-s*0.28, cx, cy+s*0.22, argb, 1.5, false)
	gp.fillEllipse(cx, cy+s*0.48, 0.9, 0.9, argb)
}

func drawIconShield(gp *gpGraphics, cx, cy, size float32, argb uint32, checked bool) {
	s := size * 0.45
	pts := []Point{
		{cx, cy - s},
		{cx + s*0.86, cy - s*0.62},
		{cx + s*0.76, cy + s*0.18},
		{cx, cy + s},
		{cx - s*0.76, cy + s*0.18},
		{cx - s*0.86, cy - s*0.62},
	}
	gp.drawPolyline(pts, argb, 1.5, true)
	if checked {
		drawIconCheckmark(gp, cx, cy+s*0.02, size*0.50, argb, 1)
	}
}

func drawIconTrash(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	s := size * 0.42
	gp.drawLine(cx-s, cy-s*0.55, cx+s, cy-s*0.55, argb, 1.5, false)
	gp.drawLine(cx-s*0.38, cy-s*0.9, cx+s*0.38, cy-s*0.9, argb, 1.5, false)
	pts := []Point{
		{cx - s*0.72, cy - s*0.52},
		{cx - s*0.58, cy + s*0.95},
		{cx + s*0.58, cy + s*0.95},
		{cx + s*0.72, cy - s*0.52},
	}
	gp.drawPolyline(pts, argb, 1.5, false)
}

func drawIconUndoRestore(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	r := size * 0.40
	gp.drawArc(cx, cy, r, r, -135, 270, argb, 1.6)
	tipX := cx + r*float32(math.Cos(-135*math.Pi/180))
	tipY := cy + r*float32(math.Sin(-135*math.Pi/180))
	gp.drawLine(tipX, tipY, tipX+size*0.24, tipY+size*0.02, argb, 1.6, false)
	gp.drawLine(tipX, tipY, tipX+size*0.02, tipY-size*0.24, argb, 1.6, false)
}

func drawIconFolder(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	s := size * 0.45
	pts := []Point{
		{cx - s, cy - s*0.68},
		{cx - s*0.24, cy - s*0.68},
		{cx - s*0.02, cy - s*0.36},
		{cx + s, cy - s*0.36},
		{cx + s, cy + s*0.72},
		{cx - s, cy + s*0.72},
	}
	gp.drawPolyline(pts, argb, 1.5, true)
}

func drawIconFileLog(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	s := size * 0.42
	pts := []Point{
		{cx - s*0.75, cy - s},
		{cx + s*0.25, cy - s},
		{cx + s*0.75, cy - s*0.5},
		{cx + s*0.75, cy + s},
		{cx - s*0.75, cy + s},
	}
	gp.drawPolyline(pts, argb, 1.5, true)
	gp.drawLine(cx-s*0.42, cy-s*0.1, cx+s*0.42, cy-s*0.1, argb, 1.3, false)
	gp.drawLine(cx-s*0.42, cy+s*0.35, cx+s*0.42, cy+s*0.35, argb, 1.3, false)
}

func drawIconUpdateArrow(gp *gpGraphics, cx, cy, size float32, argb uint32, hasUpdate bool) {
	s := size * 0.42
	gp.drawLine(cx, cy+s*0.62, cx, cy-s*0.72, argb, 1.5, false)
	gp.drawLine(cx-s*0.48, cy-s*0.20, cx, cy-s*0.72, argb, 1.5, false)
	gp.drawLine(cx+s*0.48, cy-s*0.20, cx, cy-s*0.72, argb, 1.5, false)
	gp.drawLine(cx-s*0.78, cy+s*0.86, cx+s*0.78, cy+s*0.86, argb, 1.5, false)
	if hasUpdate {
		gp.fillEllipse(cx+s*0.95, cy-s*0.82, 2.5, 2.5, ColorWarnAmber)
	}
}

func drawIconPowerQuit(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	r := size * 0.39
	gp.drawArc(cx, cy+size*0.04, r, r, -55, 290, argb, 1.6)
	gp.drawLine(cx, cy-size*0.46, cx, cy-size*0.02, argb, 1.6, false)
}

func drawIconExternalArrow(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	s := size * 0.40
	gp.drawLine(cx-s, cy+s, cx+s, cy-s, argb, 1.4, false)
	gp.drawLine(cx-s*0.15, cy-s, cx+s, cy-s, argb, 1.4, false)
	gp.drawLine(cx+s, cy-s, cx+s, cy+s*0.15, argb, 1.4, false)
}

func drawIconSignalEmpty(gp *gpGraphics, cx, cy, size float32, argb uint32) {
	gp.strokeEllipse(cx, cy, size*0.44, size*0.44, ColorBorderSubtle, 2.0)
	gp.drawArc(cx, cy, size*0.30, size*0.30, -145, 110, argb, 2.0)
	gp.drawArc(cx, cy, size*0.30, size*0.30, 35, 110, argb, 2.0)
	gp.drawArc(cx, cy, size*0.17, size*0.17, -145, 110, argb, 2.0)
	gp.drawArc(cx, cy, size*0.17, size*0.17, 35, 110, argb, 2.0)
	gp.fillEllipse(cx, cy, 3.0, 3.0, argb)
}
