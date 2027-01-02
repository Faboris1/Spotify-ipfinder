//go:build windows

package flyout

import (
	"runtime"
	"unsafe"
)

func (gp *gpGraphics) roundedRectPath(r Rect, radius float32) uintptr {
	if r.W <= 0 || r.H <= 0 {
		return 0
	}
	var path uintptr
	if st, _, _ := procGdipCreatePath.Call(gpFillModeAlternate, uintptr(unsafe.Pointer(&path))); st != 0 || path == 0 {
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
	if r.W <= 0 || r.H <= 0 {
		return
	}
	p1 := gpPointF{X: gp.sc(r.X), Y: gp.sc(r.Y)}
	p2 := gpPointF{X: gp.sc(r.X), Y: gp.sc(r.Y + r.H)}
	if p2.Y <= p1.Y {
		p2.Y = p1.Y + 1
	}
	var br uintptr
	st, _, _ := procGdipCreateLineBrush.Call(
		uintptr(unsafe.Pointer(&p1)), uintptr(unsafe.Pointer(&p2)),
		gp.col(topARGB), gp.col(botARGB), gpWrapModeTileFlipXY, uintptr(unsafe.Pointer(&br)),
	)
	runtime.KeepAlive(&p1)
	runtime.KeepAlive(&p2)
	if st != 0 || br == 0 {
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
	if st, _, _ := procGdipCreatePath.Call(gpFillModeAlternate, uintptr(unsafe.Pointer(&path))); st != 0 || path == 0 {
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
	if st, _, _ := procGdipCreatePath.Call(gpFillModeAlternate, uintptr(unsafe.Pointer(&path))); st != 0 || path == 0 {
		return
	}
	defer procGdipDeletePath.Call(path)
	gp.appendBezierSegs(path, segs)
	gp.fillSparklineAreaFromPath(path, pts, baseY, topARGB, botARGB)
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

func (gp *gpGraphics) fillSparklineAreaFromPath(srcPath uintptr, pts []Point, baseY float32, topARGB, botARGB uint32) {
	minY := pts[0].Y
	for _, pt := range pts[1:] {
		if pt.Y < minY {
			minY = pt.Y
		}
	}
	var fillPath uintptr
	if st, _, _ := procGdipClonePath.Call(srcPath, uintptr(unsafe.Pointer(&fillPath))); st != 0 || fillPath == 0 {
		return
	}
	defer procGdipDeletePath.Call(fillPath)
	first, last := pts[0], pts[len(pts)-1]
	procGdipAddPathLine.Call(fillPath, f32(gp.sc(last.X)), f32(gp.sc(last.Y)), f32(gp.sc(last.X)), f32(gp.sc(baseY)))
	procGdipAddPathLine.Call(fillPath, f32(gp.sc(last.X)), f32(gp.sc(baseY)), f32(gp.sc(first.X)), f32(gp.sc(baseY)))
	procGdipClosePathFigure.Call(fillPath)
	p1 := gpPointF{X: gp.sc(first.X), Y: gp.sc(minY)}
	p2 := gpPointF{X: gp.sc(first.X), Y: gp.sc(baseY)}
	if p2.Y <= p1.Y {
		p2.Y = p1.Y + 1
	}
	var br uintptr
	st, _, _ := procGdipCreateLineBrush.Call(
		uintptr(unsafe.Pointer(&p1)), uintptr(unsafe.Pointer(&p2)),
		gp.col(topARGB), gp.col(botARGB), gpWrapModeTileFlipXY, uintptr(unsafe.Pointer(&br)),
	)
	runtime.KeepAlive(&p1)
	runtime.KeepAlive(&p2)
	if st == 0 && br != 0 {
		defer procGdipDeleteBrush.Call(br)
		procGdipFillPath.Call(gp.g, br, fillPath)
	}
}
