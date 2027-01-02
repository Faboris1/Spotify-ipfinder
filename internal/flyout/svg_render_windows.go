//go:build windows

package flyout

import (
	"fmt"
	"math"
	"unsafe"
)

var procGdipStartPathFigure = modGdiplus.NewProc("GdipStartPathFigure")

const (
	lucideViewBoxSize   = 24.0
	lucideStrokeNominal = 2.0
	lucideMinStrokePx   = 1.25
	svgKappa            = 0.5522847498307936 // 4*(sqrt(2)-1)/3
	svgMinDotSegmentPx  = 0.05
)

type svgCircle struct {
	cx, cy, r float64
}

type svgIconSpec struct {
	name    string
	paths   []string
	circles []svgCircle
}

func compileSVGIcon(spec svgIconSpec) ([]svgCmd, error) {
	var out []svgCmd
	for i, d := range spec.paths {
		cmds, err := parseSVGPath(d)
		if err != nil {
			return nil, fmt.Errorf("svg icon %s path %d: %w", spec.name, i, err)
		}
		out = append(out, cmds...)
	}
	for _, c := range spec.circles {
		out = append(out, circleToSVGCommands(c)...)
	}
	return out, nil
}

func lucideStrokeWidth(size float32) float32 {
	sw := float32(lucideStrokeNominal) * size / float32(lucideViewBoxSize)
	if sw < lucideMinStrokePx {
		return lucideMinStrokePx
	}
	return sw
}

// drawSVGCommands strokes precompiled 0..24 SVG commands onto (cx, cy, size)
// using a rounded-cap, rounded-join GDI+ pen with zero interior fill.
func drawSVGCommands(gp *gpGraphics, cmds []svgCmd, cx, cy, size float32, argb uint32) {
	if gp == nil || gp.g == 0 || len(cmds) == 0 || size <= 0 {
		return
	}
	pen, owned := gp.getPen(argb, lucideStrokeWidth(size), false)
	if pen == 0 {
		return
	}
	if owned {
		defer procGdipDeletePen.Call(pen)
	}
	pxSize := float64(gp.sc(size))
	x0 := float64(gp.sc(cx)) - pxSize/2.0
	y0 := float64(gp.sc(cy)) - pxSize/2.0
	path := buildSVGPath(cmds, x0, y0, pxSize/lucideViewBoxSize)
	if path == 0 {
		return
	}
	defer procGdipDeletePath.Call(path)
	procGdipDrawPath.Call(gp.g, pen, path)
}

// drawCachedSVG caches a native GpPath per (cacheID, pxSizeTenths) on gp and
// draws it translated to (cx, cy) without rebuilding path vertices per frame.
func drawCachedSVG(gp *gpGraphics, cacheID int, cmds []svgCmd, cx, cy, size float32, argb uint32) {
	if gp == nil || gp.g == 0 || len(cmds) == 0 || size <= 0 {
		return
	}
	pen, owned := gp.getPen(argb, lucideStrokeWidth(size), false)
	if pen == 0 {
		return
	}
	if owned {
		defer procGdipDeletePen.Call(pen)
	}
	pxSize := gp.sc(size)
	x0f := float64(gp.sc(cx)) - float64(pxSize)/2.0
	y0f := float64(gp.sc(cy)) - float64(pxSize)/2.0
	x0, y0 := float32(x0f), float32(y0f)
	// GDI+ float32 world-transform translation can shift AA coverage by 1 LSB
	// on sub-pixel origins; use exact float64 baked vertices in that case.
	if math.Abs(x0f-math.Round(x0f)) > 1e-4 || math.Abs(y0f-math.Round(y0f)) > 1e-4 {
		drawSVGCommandsWithPen(gp, pen, cmds, x0f, y0f, float64(pxSize)/lucideViewBoxSize)
		return
	}
	key := iconPathKey{id: cacheID, sizeTenths: int(math.Round(float64(pxSize * 10)))}
	path, ok := gp.iconPaths[key]
	if !ok {
		path = buildSVGPath(cmds, 0, 0, float64(pxSize)/lucideViewBoxSize)
		if path == 0 {
			return
		}
		gp.iconPaths[key] = path
	}
	procGdipTranslateWorldTransform.Call(gp.g, f32(x0), f32(y0), gpMatrixOrderPrepend)
	procGdipDrawPath.Call(gp.g, pen, path)
	procGdipResetWorldTransform.Call(gp.g)
}

func drawSVGCommandsWithPen(gp *gpGraphics, pen uintptr, cmds []svgCmd, x0, y0, unit float64) {
	path := buildSVGPath(cmds, x0, y0, unit)
	if path == 0 {
		return
	}
	defer procGdipDeletePath.Call(path)
	procGdipDrawPath.Call(gp.g, pen, path)
}

func buildSVGPath(cmds []svgCmd, x0, y0, unit float64) uintptr {
	var path uintptr
	if st, _, _ := procGdipCreatePath.Call(gpFillModeAlternate, uintptr(unsafe.Pointer(&path))); st != 0 || path == 0 {
		return 0
	}
	var curX, curY, startX, startY float64
	hasSeg := false
	for _, cm := range cmds {
		switch cm.kind {
		case svgCmdMove:
			if hasSeg {
				procGdipStartPathFigure.Call(path)
				hasSeg = false
			}
			curX, curY = cm.pts[0][0], cm.pts[0][1]
			startX, startY = curX, curY
		case svgCmdLine:
			nx, ny := cm.pts[0][0], cm.pts[0][1]
			addSVGPathLine(path, x0+curX*unit, y0+curY*unit, x0+nx*unit, y0+ny*unit)
			curX, curY, hasSeg = nx, ny, true
		case svgCmdCubic:
			c1, c2, end := cm.pts[0], cm.pts[1], cm.pts[2]
			procGdipAddPathBezier.Call(
				path,
				f32(float32(x0+curX*unit)), f32(float32(y0+curY*unit)),
				f32(float32(x0+c1[0]*unit)), f32(float32(y0+c1[1]*unit)),
				f32(float32(x0+c2[0]*unit)), f32(float32(y0+c2[1]*unit)),
				f32(float32(x0+end[0]*unit)), f32(float32(y0+end[1]*unit)),
			)
			curX, curY, hasSeg = end[0], end[1], true
		case svgCmdClose:
			if hasSeg {
				procGdipClosePathFigure.Call(path)
			}
			curX, curY, hasSeg = startX, startY, false
		}
	}
	return path
}

func addSVGPathLine(path uintptr, x1, y1, x2, y2 float64) {
	// Preserve sub-pixel round-cap dots such as Lucide's "M12 17h.01".
	if math.Hypot(x2-x1, y2-y1) < svgMinDotSegmentPx {
		x2 = x1 + svgMinDotSegmentPx
	}
	procGdipAddPathLine.Call(path, f32(float32(x1)), f32(float32(y1)), f32(float32(x2)), f32(float32(y2)))
}

func circleToSVGCommands(c svgCircle) []svgCmd {
	if c.r <= 0 {
		return nil
	}
	k := c.r * svgKappa
	return []svgCmd{
		{kind: svgCmdMove, pts: [3][2]float64{{c.cx + c.r, c.cy}}},
		{kind: svgCmdCubic, pts: [3][2]float64{{c.cx + c.r, c.cy + k}, {c.cx + k, c.cy + c.r}, {c.cx, c.cy + c.r}}},
		{kind: svgCmdCubic, pts: [3][2]float64{{c.cx - k, c.cy + c.r}, {c.cx - c.r, c.cy + k}, {c.cx - c.r, c.cy}}},
		{kind: svgCmdCubic, pts: [3][2]float64{{c.cx - c.r, c.cy - k}, {c.cx - k, c.cy - c.r}, {c.cx, c.cy - c.r}}},
		{kind: svgCmdCubic, pts: [3][2]float64{{c.cx + k, c.cy - c.r}, {c.cx + c.r, c.cy - k}, {c.cx + c.r, c.cy}}},
		{kind: svgCmdClose},
	}
}
