package brand

import "math"

type vec2 struct {
	x, y float64
}

func (a vec2) sub(b vec2) vec2 { return vec2{a.x - b.x, a.y - b.y} }
func (a vec2) len() float64    { return math.Sqrt(a.x*a.x + a.y*a.y) }

type linColor struct {
	r, g, b, a float64
}

func srgbToLin(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func linToSrgb(c float64) float64 {
	if c <= 0 {
		return 0
	}
	if c >= 1 {
		return 1
	}
	if c <= 0.0031308 {
		return c * 12.92
	}
	return 1.055*math.Pow(c, 1.0/2.4) - 0.055
}

func hexLin(hex uint32, alpha float64) linColor {
	return linColor{
		r: srgbToLin(float64((hex>>16)&0xFF) / 255.0),
		g: srgbToLin(float64((hex>>8)&0xFF) / 255.0),
		b: srgbToLin(float64(hex&0xFF) / 255.0),
		a: alpha,
	}
}

func lerpLin(a, b linColor, t float64) linColor {
	t = clamp01(t)
	return linColor{
		r: a.r + (b.r-a.r)*t,
		g: a.g + (b.g-a.g)*t,
		b: a.b + (b.b-a.b)*t,
		a: a.a + (b.a-a.a)*t,
	}
}

// over composites straight-alpha src over premultiplied linear dst.
func over(dst, src linColor, cov float64) linColor {
	sa := clamp01(src.a * cov)
	if sa <= 0 {
		return dst
	}
	inv := 1.0 - sa
	return linColor{
		r: src.r*sa + dst.r*inv,
		g: src.g*sa + dst.g*inv,
		b: src.b*sa + dst.b*inv,
		a: sa + dst.a*inv,
	}
}

func clamp01(x float64) float64 {
	if !(x > 0) {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}

func smoothstep(e0, e1, x float64) float64 {
	if e0 == e1 {
		if x < e0 {
			return 0
		}
		return 1
	}
	t := clamp01((x - e0) / (e1 - e0))
	return t * t * (3.0 - 2.0*t)
}

func sdfCov(d, aa float64) float64 {
	return smoothstep(aa, -aa, d)
}

// sdTaperedArc returns signed distance to a circular arc whose half-width tapers smoothly
// from peakHalfW at midAng down to tipHalfW at the rounded capsule endpoints.
// Callers supply precomputed vLen (|p - c|), dAng (signed angular offset from midAng
// wrapped to [-pi, pi]), and the two precomputed capsule endpoints epPlus/epMinus.
func sdTaperedArc(p vec2, vLen, dAng, radius, halfSpan, peakHalfW, tipHalfW float64, epPlus, epMinus vec2) float64 {
	if halfSpan <= 0 {
		return p.sub(epPlus).len() - tipHalfW
	}
	absAng := math.Abs(dAng)
	if absAng <= halfSpan {
		t := absAng / halfSpan
		hw := peakHalfW + (tipHalfW-peakHalfW)*(t*t)
		return math.Abs(vLen-radius) - hw
	}
	ep := epPlus
	if dAng < 0 {
		ep = epMinus
	}
	return p.sub(ep).len() - tipHalfW
}
