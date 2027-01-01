//go:build windows

package flyout

import (
	"fmt"
	"math"
	"strconv"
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

type svgCmdKind uint8

const (
	svgCmdMove svgCmdKind = iota
	svgCmdLine
	svgCmdCubic
	svgCmdClose
)

type svgCmd struct {
	kind svgCmdKind
	pts  [3][2]float64
}

type svgCircle struct {
	cx, cy, r float64
}

type svgLine struct {
	x1, y1, x2, y2 float64
}

type svgRect struct {
	x, y, w, h, rx, ry float64
}

type svgPoly struct {
	pts    [][2]float64
	closed bool
}

type svgIconSpec struct {
	name    string
	paths   []string
	circles []svgCircle
	lines   []svgLine
	rects   []svgRect
	polys   []svgPoly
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
	for _, l := range spec.lines {
		out = append(out, lineToSVGCommands(l)...)
	}
	for _, r := range spec.rects {
		out = append(out, rectToSVGCommands(r)...)
	}
	for _, p := range spec.polys {
		out = append(out, polyToSVGCommands(p)...)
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

func buildSVGPath(cmds []svgCmd, x0, y0, unit float64) uintptr {
	var path uintptr
	procGdipCreatePath.Call(gpFillModeAlternate, uintptr(unsafe.Pointer(&path)))
	if path == 0 {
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

func lineToSVGCommands(l svgLine) []svgCmd {
	return []svgCmd{
		{kind: svgCmdMove, pts: [3][2]float64{{l.x1, l.y1}}},
		{kind: svgCmdLine, pts: [3][2]float64{{l.x2, l.y2}}},
	}
}

func rectToSVGCommands(rc svgRect) []svgCmd {
	if rc.w <= 0 || rc.h <= 0 {
		return nil
	}
	rx, ry := rc.rx, rc.ry
	if rx <= 0 && ry > 0 {
		rx = ry
	} else if ry <= 0 && rx > 0 {
		ry = rx
	}
	if rx <= 0 || ry <= 0 {
		return []svgCmd{
			{kind: svgCmdMove, pts: [3][2]float64{{rc.x, rc.y}}},
			{kind: svgCmdLine, pts: [3][2]float64{{rc.x + rc.w, rc.y}}},
			{kind: svgCmdLine, pts: [3][2]float64{{rc.x + rc.w, rc.y + rc.h}}},
			{kind: svgCmdLine, pts: [3][2]float64{{rc.x, rc.y + rc.h}}},
			{kind: svgCmdClose},
		}
	}
	rx = math.Min(rx, rc.w/2)
	ry = math.Min(ry, rc.h/2)
	cx, cy := rx*(1-svgKappa), ry*(1-svgKappa)
	x, y, x2, y2 := rc.x, rc.y, rc.x+rc.w, rc.y+rc.h
	return []svgCmd{
		{kind: svgCmdMove, pts: [3][2]float64{{x + rx, y}}},
		{kind: svgCmdLine, pts: [3][2]float64{{x2 - rx, y}}},
		{kind: svgCmdCubic, pts: [3][2]float64{{x2 - cx, y}, {x2, y + cy}, {x2, y + ry}}},
		{kind: svgCmdLine, pts: [3][2]float64{{x2, y2 - ry}}},
		{kind: svgCmdCubic, pts: [3][2]float64{{x2, y2 - cy}, {x2 - cx, y2}, {x2 - rx, y2}}},
		{kind: svgCmdLine, pts: [3][2]float64{{x + rx, y2}}},
		{kind: svgCmdCubic, pts: [3][2]float64{{x + cx, y2}, {x, y2 - cy}, {x, y2 - ry}}},
		{kind: svgCmdLine, pts: [3][2]float64{{x, y + ry}}},
		{kind: svgCmdCubic, pts: [3][2]float64{{x, y + cy}, {x + cx, y}, {x + rx, y}}},
		{kind: svgCmdClose},
	}
}

func polyToSVGCommands(p svgPoly) []svgCmd {
	if len(p.pts) < 2 {
		return nil
	}
	extra := 0
	if p.closed {
		extra = 1
	}
	out := make([]svgCmd, 0, len(p.pts)+extra)
	out = append(out, svgCmd{kind: svgCmdMove, pts: [3][2]float64{p.pts[0]}})
	for _, pt := range p.pts[1:] {
		out = append(out, svgCmd{kind: svgCmdLine, pts: [3][2]float64{pt}})
	}
	if p.closed {
		out = append(out, svgCmd{kind: svgCmdClose})
	}
	return out
}

type svgScanner struct {
	s string
	i int
}

func (sc *svgScanner) skipSep() {
	for sc.i < len(sc.s) {
		switch sc.s[sc.i] {
		case ' ', '\t', '\r', '\n', ',':
			sc.i++
		default:
			return
		}
	}
}

func (sc *svgScanner) hasMore() bool {
	sc.skipSep()
	return sc.i < len(sc.s)
}

func isSVGPathCmd(b byte) bool {
	switch b {
	case 'M', 'm', 'L', 'l', 'H', 'h', 'V', 'v',
		'C', 'c', 'S', 's', 'Q', 'q', 'T', 't',
		'A', 'a', 'Z', 'z':
		return true
	}
	return false
}

func (sc *svgScanner) nextCmd() (byte, bool) {
	sc.skipSep()
	if sc.i < len(sc.s) && isSVGPathCmd(sc.s[sc.i]) {
		ch := sc.s[sc.i]
		sc.i++
		return ch, true
	}
	return 0, false
}

func (sc *svgScanner) readNumber() (float64, error) {
	sc.skipSep()
	if sc.i >= len(sc.s) {
		return 0, fmt.Errorf("svg path: unexpected EOF reading number at %d", sc.i)
	}
	start := sc.i
	if sc.s[sc.i] == '+' || sc.s[sc.i] == '-' {
		sc.i++
	}
	digits := sc.scanDigits()
	if sc.i < len(sc.s) && sc.s[sc.i] == '.' {
		sc.i++
		digits += sc.scanDigits()
	}
	if digits == 0 {
		return 0, fmt.Errorf("svg path: expected number at %d", start)
	}
	if sc.i < len(sc.s) && (sc.s[sc.i] == 'e' || sc.s[sc.i] == 'E') {
		sc.i++
		if sc.i < len(sc.s) && (sc.s[sc.i] == '+' || sc.s[sc.i] == '-') {
			sc.i++
		}
		if sc.scanDigits() == 0 {
			return 0, fmt.Errorf("svg path: malformed exponent at %d", start)
		}
	}
	return strconv.ParseFloat(sc.s[start:sc.i], 64)
}

func (sc *svgScanner) scanDigits() int {
	n := 0
	for sc.i < len(sc.s) && sc.s[sc.i] >= '0' && sc.s[sc.i] <= '9' {
		sc.i++
		n++
	}
	return n
}

func (sc *svgScanner) readPair() (float64, float64, error) {
	x, err := sc.readNumber()
	if err != nil {
		return 0, 0, err
	}
	y, err := sc.readNumber()
	if err != nil {
		return 0, 0, err
	}
	return x, y, nil
}

func (sc *svgScanner) readFlag() (bool, error) {
	sc.skipSep()
	if sc.i >= len(sc.s) {
		return false, fmt.Errorf("svg path: unexpected EOF reading arc flag at %d", sc.i)
	}
	switch sc.s[sc.i] {
	case '0':
		sc.i++
		return false, nil
	case '1':
		sc.i++
		return true, nil
	default:
		return false, fmt.Errorf("svg path: invalid arc flag %q at %d", sc.s[sc.i], sc.i)
	}
}

type svgPathState struct {
	out            []svgCmd
	curX, curY     float64
	startX, startY float64
	lastCX, lastCY float64
	lastCmd        byte
}

func parseSVGPath(d string) ([]svgCmd, error) {
	sc := svgScanner{s: d}
	var st svgPathState
	var cmd byte
	for sc.hasMore() {
		if ch, ok := sc.nextCmd(); ok {
			cmd = ch
		} else if cmd == 0 {
			return nil, fmt.Errorf("svg path: expected command at %d", sc.i)
		}
		next, err := st.step(&sc, cmd)
		if err != nil {
			return nil, err
		}
		cmd = next
	}
	return st.out, nil
}

func (st *svgPathState) step(sc *svgScanner, cmd byte) (byte, error) {
	switch cmd {
	case 'M', 'm':
		return st.stepMove(sc, cmd)
	case 'L', 'l':
		return cmd, st.stepLine(sc, cmd == 'l')
	case 'H', 'h', 'V', 'v':
		return cmd, st.stepAxis(sc, cmd)
	case 'C', 'c', 'S', 's':
		return cmd, st.stepCubic(sc, cmd)
	case 'Q', 'q', 'T', 't':
		return cmd, st.stepQuad(sc, cmd)
	case 'A', 'a':
		return cmd, st.stepArc(sc, cmd == 'a')
	case 'Z', 'z':
		st.out = append(st.out, svgCmd{kind: svgCmdClose})
		st.curX, st.curY, st.lastCmd = st.startX, st.startY, cmd
		return 0, nil
	default:
		return 0, fmt.Errorf("svg path: unsupported command %q", cmd)
	}
}

func (st *svgPathState) stepMove(sc *svgScanner, cmd byte) (byte, error) {
	x, y, err := sc.readPair()
	if err != nil {
		return 0, err
	}
	if cmd == 'm' {
		x += st.curX
		y += st.curY
	}
	st.out = append(st.out, svgCmd{kind: svgCmdMove, pts: [3][2]float64{{x, y}}})
	st.curX, st.curY = x, y
	st.startX, st.startY = x, y
	st.lastCmd = cmd
	if cmd == 'M' {
		return 'L', nil
	}
	return 'l', nil
}

func (st *svgPathState) stepLine(sc *svgScanner, rel bool) error {
	x, y, err := sc.readPair()
	if err != nil {
		return err
	}
	if rel {
		x += st.curX
		y += st.curY
	}
	st.out = append(st.out, svgCmd{kind: svgCmdLine, pts: [3][2]float64{{x, y}}})
	st.curX, st.curY = x, y
	st.lastCmd = 'L'
	return nil
}

func (st *svgPathState) stepAxis(sc *svgScanner, cmd byte) error {
	v, err := sc.readNumber()
	if err != nil {
		return err
	}
	switch cmd {
	case 'H':
		st.curX = v
	case 'h':
		st.curX += v
	case 'V':
		st.curY = v
	case 'v':
		st.curY += v
	}
	st.out = append(st.out, svgCmd{kind: svgCmdLine, pts: [3][2]float64{{st.curX, st.curY}}})
	st.lastCmd = cmd
	return nil
}

func (st *svgPathState) stepCubic(sc *svgScanner, cmd byte) error {
	rel := cmd == 'c' || cmd == 's'
	var x1, y1 float64
	if cmd == 'C' || cmd == 'c' {
		var err error
		if x1, y1, err = sc.readPair(); err != nil {
			return err
		}
		if rel {
			x1 += st.curX
			y1 += st.curY
		}
	} else {
		x1, y1 = st.curX, st.curY
		if st.lastCmd == 'C' || st.lastCmd == 'c' || st.lastCmd == 'S' || st.lastCmd == 's' {
			x1, y1 = 2*st.curX-st.lastCX, 2*st.curY-st.lastCY
		}
	}
	x2, y2, err := sc.readPair()
	if err != nil {
		return err
	}
	x, y, err := sc.readPair()
	if err != nil {
		return err
	}
	if rel {
		x2, y2 = x2+st.curX, y2+st.curY
		x, y = x+st.curX, y+st.curY
	}
	st.out = append(st.out, svgCmd{kind: svgCmdCubic, pts: [3][2]float64{{x1, y1}, {x2, y2}, {x, y}}})
	st.lastCX, st.lastCY = x2, y2
	st.curX, st.curY, st.lastCmd = x, y, cmd
	return nil
}

func (st *svgPathState) stepQuad(sc *svgScanner, cmd byte) error {
	rel := cmd == 'q' || cmd == 't'
	var qx, qy float64
	if cmd == 'Q' || cmd == 'q' {
		var err error
		if qx, qy, err = sc.readPair(); err != nil {
			return err
		}
		if rel {
			qx += st.curX
			qy += st.curY
		}
	} else {
		qx, qy = st.curX, st.curY
		if st.lastCmd == 'Q' || st.lastCmd == 'q' || st.lastCmd == 'T' || st.lastCmd == 't' {
			qx, qy = 2*st.curX-st.lastCX, 2*st.curY-st.lastCY
		}
	}
	x, y, err := sc.readPair()
	if err != nil {
		return err
	}
	if rel {
		x += st.curX
		y += st.curY
	}
	c1x, c1y := st.curX+(2.0/3.0)*(qx-st.curX), st.curY+(2.0/3.0)*(qy-st.curY)
	c2x, c2y := x+(2.0/3.0)*(qx-x), y+(2.0/3.0)*(qy-y)
	st.out = append(st.out, svgCmd{kind: svgCmdCubic, pts: [3][2]float64{{c1x, c1y}, {c2x, c2y}, {x, y}}})
	st.lastCX, st.lastCY = qx, qy
	st.curX, st.curY, st.lastCmd = x, y, cmd
	return nil
}

func (st *svgPathState) stepArc(sc *svgScanner, rel bool) error {
	rx, ry, err := sc.readPair()
	if err != nil {
		return err
	}
	rot, err := sc.readNumber()
	if err != nil {
		return err
	}
	largeArc, err := sc.readFlag()
	if err != nil {
		return err
	}
	sweep, err := sc.readFlag()
	if err != nil {
		return err
	}
	x, y, err := sc.readPair()
	if err != nil {
		return err
	}
	if rel {
		x += st.curX
		y += st.curY
	}
	st.out = append(st.out, arcToCubics(st.curX, st.curY, rx, ry, rot, largeArc, sweep, x, y)...)
	st.curX, st.curY, st.lastCmd = x, y, 'A'
	return nil
}

type svgArcCenter struct {
	cx, cy     float64
	rx, ry     float64
	cosP, sinP float64
	theta1     float64
	dTheta     float64
}

func arcCenterParams(x1, y1, rx, ry, angleDeg float64, largeArc, sweep bool, x2, y2 float64) svgArcCenter {
	phi := angleDeg * math.Pi / 180.0
	cosP, sinP := math.Cos(phi), math.Sin(phi)
	dx, dy := (x1-x2)/2.0, (y1-y2)/2.0
	x1p := cosP*dx + sinP*dy
	y1p := -sinP*dx + cosP*dy

	if lam := (x1p*x1p)/(rx*rx) + (y1p*y1p)/(ry*ry); lam > 1.0 {
		s := math.Sqrt(lam)
		rx *= s
		ry *= s
	}
	rx2, ry2 := rx*rx, ry*ry
	x1p2, y1p2 := x1p*x1p, y1p*y1p
	num := math.Max(0, rx2*ry2-rx2*y1p2-ry2*x1p2)
	den := rx2*y1p2 + ry2*x1p2
	sq := 0.0
	if den > 1e-12 {
		sq = math.Sqrt(num / den)
	}
	if largeArc == sweep {
		sq = -sq
	}
	cxp, cyp := sq*(rx*y1p/ry), sq*(-ry*x1p/rx)
	cx := cosP*cxp - sinP*cyp + (x1+x2)/2.0
	cy := sinP*cxp + cosP*cyp + (y1+y2)/2.0

	ux, uy := (x1p-cxp)/rx, (y1p-cyp)/ry
	vx, vy := (-x1p-cxp)/rx, (-y1p-cyp)/ry
	theta1 := vecAngle(1, 0, ux, uy)
	dTheta := vecAngle(ux, uy, vx, vy)
	if !sweep && dTheta > 0 {
		dTheta -= 2.0 * math.Pi
	} else if sweep && dTheta < 0 {
		dTheta += 2.0 * math.Pi
	}
	return svgArcCenter{cx: cx, cy: cy, rx: rx, ry: ry, cosP: cosP, sinP: sinP, theta1: theta1, dTheta: dTheta}
}

func arcToCubics(x1, y1, rx, ry, angleDeg float64, largeArc, sweep bool, x2, y2 float64) []svgCmd {
	if x1 == x2 && y1 == y2 {
		return nil
	}
	rx, ry = math.Abs(rx), math.Abs(ry)
	if rx < 1e-9 || ry < 1e-9 {
		return []svgCmd{{kind: svgCmdLine, pts: [3][2]float64{{x2, y2}}}}
	}
	ac := arcCenterParams(x1, y1, rx, ry, angleDeg, largeArc, sweep, x2, y2)
	nSegs := int(math.Ceil(math.Abs(ac.dTheta) / (math.Pi / 2.0)))
	if nSegs < 1 {
		nSegs = 1
	}
	segTheta := ac.dTheta / float64(nSegs)
	alpha := (4.0 / 3.0) * math.Tan(segTheta/4.0)
	mapPt := func(px, py float64) [2]float64 {
		ex, ey := ac.rx*px, ac.ry*py
		return [2]float64{ac.cosP*ex - ac.sinP*ey + ac.cx, ac.sinP*ex + ac.cosP*ey + ac.cy}
	}

	out := make([]svgCmd, 0, nSegs)
	t := ac.theta1
	for i := 0; i < nSegs; i++ {
		t2 := t + segTheta
		cos1, sin1 := math.Cos(t), math.Sin(t)
		cos2, sin2 := math.Cos(t2), math.Sin(t2)
		out = append(out, svgCmd{
			kind: svgCmdCubic,
			pts: [3][2]float64{
				mapPt(cos1-alpha*sin1, sin1+alpha*cos1),
				mapPt(cos2+alpha*sin2, sin2-alpha*cos2),
				mapPt(cos2, sin2),
			},
		})
		t = t2
	}
	return out
}

func vecAngle(ux, uy, vx, vy float64) float64 {
	n := math.Hypot(ux, uy) * math.Hypot(vx, vy)
	if n < 1e-12 {
		return 0
	}
	c := math.Max(-1, math.Min(1, (ux*vx+uy*vy)/n))
	ang := math.Acos(c)
	if ux*vy-uy*vx < 0 {
		return -ang
	}
	return ang
}
