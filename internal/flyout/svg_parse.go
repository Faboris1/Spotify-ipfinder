package flyout

import (
	"fmt"
	"math"
	"strconv"
)

const (
	maxSVGPathLen  = 8192
	maxSVGCommands = 2048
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
	v, err := strconv.ParseFloat(sc.s[start:sc.i], 64)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("svg path: non-finite number at %d", start)
	}
	return v, nil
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

func finitePoint(x, y float64) bool {
	return !math.IsNaN(x) && !math.IsInf(x, 0) && !math.IsNaN(y) && !math.IsInf(y, 0)
}

func (st *svgPathState) appendCmd(cm svgCmd) error {
	if len(st.out) >= maxSVGCommands {
		return fmt.Errorf("svg path: command count exceeds limit %d", maxSVGCommands)
	}
	for i := 0; i < 3; i++ {
		if !finitePoint(cm.pts[i][0], cm.pts[i][1]) {
			return fmt.Errorf("svg path: non-finite coordinate")
		}
	}
	st.out = append(st.out, cm)
	return nil
}

func parseSVGPath(d string) ([]svgCmd, error) {
	if len(d) > maxSVGPathLen {
		return nil, fmt.Errorf("svg path: length %d exceeds limit %d", len(d), maxSVGPathLen)
	}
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
		if err := st.appendCmd(svgCmd{kind: svgCmdClose}); err != nil {
			return 0, err
		}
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
	if err := st.appendCmd(svgCmd{kind: svgCmdMove, pts: [3][2]float64{{x, y}}}); err != nil {
		return 0, err
	}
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
	if err := st.appendCmd(svgCmd{kind: svgCmdLine, pts: [3][2]float64{{x, y}}}); err != nil {
		return err
	}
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
	if err := st.appendCmd(svgCmd{kind: svgCmdLine, pts: [3][2]float64{{st.curX, st.curY}}}); err != nil {
		return err
	}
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
	if err := st.appendCmd(svgCmd{kind: svgCmdCubic, pts: [3][2]float64{{x1, y1}, {x2, y2}, {x, y}}}); err != nil {
		return err
	}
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
	if err := st.appendCmd(svgCmd{kind: svgCmdCubic, pts: [3][2]float64{{c1x, c1y}, {c2x, c2y}, {x, y}}}); err != nil {
		return err
	}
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
	for _, cm := range arcToCubics(st.curX, st.curY, rx, ry, rot, largeArc, sweep, x, y) {
		if err := st.appendCmd(cm); err != nil {
			return err
		}
	}
	st.curX, st.curY, st.lastCmd = x, y, 'A'
	return nil
}
