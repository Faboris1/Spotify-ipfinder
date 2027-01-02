package flyout

import "math"

type svgArcCenter struct {
	cx, cy     float64
	rx, ry     float64
	cosP, sinP float64
	theta1     float64
	dTheta     float64
}

func arcSweepAngles(x1p, y1p, cxp, cyp, rx, ry float64, sweep bool) (theta1, dTheta float64) {
	ux, uy := (x1p-cxp)/rx, (y1p-cyp)/ry
	vx, vy := (-x1p-cxp)/rx, (-y1p-cyp)/ry
	theta1 = vecAngle(1, 0, ux, uy)
	dTheta = vecAngle(ux, uy, vx, vy)
	if !sweep && dTheta > 0 {
		dTheta -= 2.0 * math.Pi
	} else if sweep && dTheta < 0 {
		dTheta += 2.0 * math.Pi
	}
	return theta1, dTheta
}

func arcCenterParams(x1, y1, rx, ry, angleDeg float64, largeArc, sweep bool, x2, y2 float64) (svgArcCenter, bool) {
	phi := angleDeg * math.Pi / 180.0
	cosP, sinP := math.Cos(phi), math.Sin(phi)
	dx, dy := (x1-x2)/2.0, (y1-y2)/2.0
	x1p, y1p := cosP*dx+sinP*dy, -sinP*dx+cosP*dy
	lam := (x1p*x1p)/(rx*rx) + (y1p*y1p)/(ry*ry)
	if math.IsNaN(lam) || math.IsInf(lam, 0) {
		return svgArcCenter{}, false
	}
	if lam > 1.0 {
		s := math.Sqrt(lam)
		rx, ry = rx*s, ry*s
	}
	rx2, ry2, x1p2, y1p2 := rx*rx, ry*ry, x1p*x1p, y1p*y1p
	num, den := rx2*ry2-rx2*y1p2-ry2*x1p2, rx2*y1p2+ry2*x1p2
	if math.IsNaN(num) || math.IsInf(num, 0) || math.IsNaN(den) || math.IsInf(den, 0) {
		return svgArcCenter{}, false
	}
	sq := 0.0
	if num > 0 && den > 1e-12 {
		sq = math.Sqrt(num / den)
	}
	if largeArc == sweep {
		sq = -sq
	}
	cxp, cyp := sq*(rx*y1p/ry), sq*(-ry*x1p/rx)
	cx, cy := cosP*cxp-sinP*cyp+(x1+x2)/2.0, sinP*cxp+cosP*cyp+(y1+y2)/2.0
	theta1, dTheta := arcSweepAngles(x1p, y1p, cxp, cyp, rx, ry, sweep)
	if !finitePoint(cx, cy) || math.IsNaN(theta1) || math.IsNaN(dTheta) {
		return svgArcCenter{}, false
	}
	return svgArcCenter{cx: cx, cy: cy, rx: rx, ry: ry, cosP: cosP, sinP: sinP, theta1: theta1, dTheta: dTheta}, true
}

func (ac svgArcCenter) mapPt(px, py float64) [2]float64 {
	ex, ey := ac.rx*px, ac.ry*py
	return [2]float64{ac.cosP*ex - ac.sinP*ey + ac.cx, ac.sinP*ex + ac.cosP*ey + ac.cy}
}

func arcToCubics(x1, y1, rx, ry, angleDeg float64, largeArc, sweep bool, x2, y2 float64) []svgCmd {
	if x1 == x2 && y1 == y2 {
		return nil
	}
	rx, ry = math.Abs(rx), math.Abs(ry)
	if rx < 1e-9 || ry < 1e-9 {
		return []svgCmd{{kind: svgCmdLine, pts: [3][2]float64{{x2, y2}}}}
	}
	ac, ok := arcCenterParams(x1, y1, rx, ry, angleDeg, largeArc, sweep, x2, y2)
	if !ok {
		return []svgCmd{{kind: svgCmdLine, pts: [3][2]float64{{x2, y2}}}}
	}
	nSegs := int(math.Ceil(math.Abs(ac.dTheta) / (math.Pi / 2.0)))
	if nSegs < 1 {
		nSegs = 1
	}
	segTheta := ac.dTheta / float64(nSegs)
	alpha := (4.0 / 3.0) * math.Tan(segTheta/4.0)
	out := make([]svgCmd, 0, nSegs)
	t := ac.theta1
	for i := 0; i < nSegs; i++ {
		t2 := t + segTheta
		cos1, sin1 := math.Cos(t), math.Sin(t)
		cos2, sin2 := math.Cos(t2), math.Sin(t2)
		out = append(out, svgCmd{
			kind: svgCmdCubic,
			pts: [3][2]float64{
				ac.mapPt(cos1-alpha*sin1, sin1+alpha*cos1),
				ac.mapPt(cos2+alpha*sin2, sin2-alpha*cos2),
				ac.mapPt(cos2, sin2),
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
