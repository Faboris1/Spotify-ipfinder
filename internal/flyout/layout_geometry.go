package flyout

import "math"

// SparklinePoints maps the last <=maxSamples positive samples into box with 2px Y inset.
func SparklinePoints(samples []int, box Rect, maxSamples int) []Point {
	return appendSparklinePoints(nil, samples, box, maxSamples)
}

func collectLastPositiveSamples(samples []int, maxSamples int, stackBuf *[MaxSparklineSamples]int) []int {
	if maxSamples <= 0 {
		maxSamples = MaxSparklineSamples
	}
	if maxSamples <= MaxSparklineSamples {
		n := 0
		for i := len(samples) - 1; i >= 0 && n < maxSamples; i-- {
			if samples[i] > 0 {
				stackBuf[maxSamples-1-n] = samples[i]
				n++
			}
		}
		return stackBuf[maxSamples-n : maxSamples]
	}
	pos := make([]int, 0, len(samples))
	for _, v := range samples {
		if v > 0 {
			pos = append(pos, v)
		}
	}
	if len(pos) > maxSamples {
		return pos[len(pos)-maxSamples:]
	}
	return pos
}

func appendSparklinePoints(dst []Point, samples []int, box Rect, maxSamples int) []Point {
	var stackBuf [MaxSparklineSamples]int
	pos := collectLastPositiveSamples(samples, maxSamples, &stackBuf)
	if len(pos) == 0 {
		return nil
	}
	padY := float32(2)
	if box.H <= 4 {
		padY = 0
	}
	inner := box.Inset(0, padY)
	if len(pos) == 1 {
		return append(dst[:0], Point{X: inner.X + inner.W/2, Y: inner.Y + inner.H/2})
	}
	minV, maxV := pos[0], pos[0]
	for _, v := range pos[1:] {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	span := float32(maxV - minV)
	if cap(dst) < len(pos) {
		dst = make([]Point, len(pos))
	} else {
		dst = dst[:len(pos)]
	}
	denom := float32(len(pos) - 1)
	for i, v := range pos {
		x := inner.X + (float32(i)/denom)*inner.W
		y := inner.Y + inner.H/2
		if span != 0 {
			y = inner.Y + inner.H - (float32(v-minV)/span)*inner.H
		}
		dst[i] = Point{X: x, Y: y}
	}
	return dst
}

// CatmullRomToCubic converts polyline points into smooth cubic Bezier segments.
func CatmullRomToCubic(pts []Point) []CubicSegment {
	return appendCatmullRom(nil, pts)
}

func appendCatmullRom(dst []CubicSegment, pts []Point) []CubicSegment {
	n := len(pts)
	if n < 2 {
		return nil
	}
	if cap(dst) < n-1 {
		dst = make([]CubicSegment, 0, n-1)
	} else {
		dst = dst[:0]
	}
	for i := 0; i < n-1; i++ {
		p0 := pts[i]
		if i > 0 {
			p0 = pts[i-1]
		}
		p1 := pts[i]
		p2 := pts[i+1]
		p3 := p2
		if i+2 < n {
			p3 = pts[i+2]
		}
		c1 := Point{X: p1.X + (p2.X-p0.X)/6, Y: p1.Y + (p2.Y-p0.Y)/6}
		c2 := Point{X: p2.X - (p3.X-p1.X)/6, Y: p2.Y - (p3.Y-p1.Y)/6}
		dst = append(dst, CubicSegment{P0: p1, C1: c1, C2: c2, P1: p2})
	}
	return dst
}

// ComputeAnchorRect positions a flyout window inside workArea near (anchorX, anchorY)
// across all 4 taskbar edges and returns a signed enterDY so it rises from the taskbar.
func ComputeAnchorRect(workArea Rect, anchorX, anchorY, winW, winH, margin float32) (int32, int32, float32) {
	dTop := anchorY - workArea.Y
	dBottom := (workArea.Y + workArea.H) - anchorY
	dLeft := anchorX - workArea.X
	dRight := (workArea.X + workArea.W) - anchorX

	x := anchorX - winW/2
	y := workArea.Y + workArea.H - winH - margin
	enterDY := float32(10)

	minEdge := min(dBottom, dTop, dLeft, dRight)
	switch {
	case minEdge == dBottom:
		// Bottom edge is default; explicit case keeps tie-breaking deterministic.
	case minEdge == dTop:
		y = workArea.Y + margin
		enterDY = -10
	case minEdge == dLeft:
		x = workArea.X + margin
		y = anchorY - winH/2
		enterDY = 10
	case minEdge == dRight:
		x = workArea.X + workArea.W - winW - margin
		y = anchorY - winH/2
		enterDY = 10
	}

	x = clampAxis(x, workArea.X, workArea.W, winW, margin)
	y = clampAxis(y, workArea.Y, workArea.H, winH, margin)
	return int32(math.Round(float64(x))), int32(math.Round(float64(y))), enterDY
}

func clampAxis(val, start, size, winSize, margin float32) float32 {
	lo := start + margin
	hi := start + size - winSize - margin
	if hi < lo {
		lo = start
		hi = start + size - winSize
		if hi < lo {
			return start
		}
	}
	if val < lo {
		return lo
	}
	if val > hi {
		return hi
	}
	return val
}
