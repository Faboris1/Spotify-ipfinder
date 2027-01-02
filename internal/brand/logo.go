package brand

import (
	"math"
)

// Status selects the semantic color palette for the Refined Signal Disc logo.
type Status int

const (
	StatusOK Status = iota
	StatusScan
	StatusAmber
	StatusRed
	StatusGray
)

// ScanFrameCount is the number of discrete scan pulse animation frames.
const ScanFrameCount = 6

type statusPalette struct {
	bright    linColor
	hiLight   linColor
	bgTop     linColor
	cTopLeft  linColor
	cMid      linColor
	cBotRight linColor
	cBevel    linColor
	glyphDark linColor
}

var (
	waveOrigin  = vec2{-0.35, 0.37}
	waveRadii   = [3]float64{0.425, 0.695, 0.965}
	wavePeakW   = [3]float64{0.084, 0.086, 0.088}
	waveTipW    = [3]float64{0.064, 0.066, 0.068}
	waveEPPlus  [3]vec2
	waveEPMinus [3]vec2
	whiteLin    = hexLin(0xFFFFFF, 1)
)

const (
	discOuterR    = 0.91
	waveMidAng    = -math.Pi / 4.0
	waveHalfSpan  = 0.635 // ~73 deg total sweep
	waveDotR      = 0.172
	waveCoreR     = 0.072
	maxRenderSize = 4096
)

func init() {
	cp, sp := math.Cos(waveMidAng+waveHalfSpan), math.Sin(waveMidAng+waveHalfSpan)
	cm, sm := math.Cos(waveMidAng-waveHalfSpan), math.Sin(waveMidAng-waveHalfSpan)
	for i := 0; i < 3; i++ {
		r := waveRadii[i]
		waveEPPlus[i] = vec2{waveOrigin.x + r*cp, waveOrigin.y + r*sp}
		waveEPMinus[i] = vec2{waveOrigin.x + r*cm, waveOrigin.y + r*sm}
	}
}

var statusPalettes = [5]statusPalette{
	StatusOK: {
		bright:    hexLin(0x2CF074, 1),
		hiLight:   hexLin(0x9CFFC0, 1),
		bgTop:     hexLin(0x16261C, 1),
		cTopLeft:  hexLin(0x26E86B, 1),
		cMid:      hexLin(0x1DB954, 1),
		cBotRight: hexLin(0x107E36, 1),
		cBevel:    hexLin(0x073818, 1),
		glyphDark: hexLin(0x0C140F, 1),
	},
	StatusScan: {
		bright:    hexLin(0x52FF91, 1),
		hiLight:   hexLin(0xCEFFDF, 1),
		bgTop:     hexLin(0x1A3223, 1),
		cTopLeft:  hexLin(0x4CFF8A, 1),
		cMid:      hexLin(0x1ED760, 1),
		cBotRight: hexLin(0x118D3C, 1),
		cBevel:    hexLin(0x083E1B, 1),
		glyphDark: hexLin(0x0A120D, 1),
	},
	StatusAmber: {
		bright:    hexLin(0xFFBE3D, 1),
		hiLight:   hexLin(0xFFE7A8, 1),
		bgTop:     hexLin(0x2E2212, 1),
		cTopLeft:  hexLin(0xFFC845, 1),
		cMid:      hexLin(0xF59E0B, 1),
		cBotRight: hexLin(0xA65804, 1),
		cBevel:    hexLin(0x4D2702, 1),
		glyphDark: hexLin(0x181108, 1),
	},
	StatusRed: {
		bright:    hexLin(0xFF8390, 1),
		hiLight:   hexLin(0xFFD0D5, 1),
		bgTop:     hexLin(0x2E1619, 1),
		cTopLeft:  hexLin(0xFF8592, 1),
		cMid:      hexLin(0xF15E6C, 1),
		cBotRight: hexLin(0x9E2634, 1),
		cBevel:    hexLin(0x4B0F17, 1),
		glyphDark: hexLin(0x190A0C, 1),
	},
	StatusGray: {
		bright:    hexLin(0xA8B0B7, 1),
		hiLight:   hexLin(0xDEE3E8, 1),
		bgTop:     hexLin(0x202326, 1),
		cTopLeft:  hexLin(0x9FA7AD, 1),
		cMid:      hexLin(0x7A8288, 1),
		cBotRight: hexLin(0x4B5157, 1),
		cBevel:    hexLin(0x24272A, 1),
		glyphDark: hexLin(0x121416, 1),
	},
}

func paletteForStatus(status Status) statusPalette {
	if status < StatusOK || status > StatusGray {
		return statusPalettes[StatusGray]
	}
	return statusPalettes[status]
}

type scanWeights struct {
	active bool
	wave   [3]float64
	core   float64
}

func makeScanWeights(scanPhase float64) scanWeights {
	if !(scanPhase >= 0) || math.IsInf(scanPhase, 0) {
		return scanWeights{}
	}
	phase := scanPhase - math.Floor(scanPhase)
	var w scanWeights
	w.active = true
	for i := 0; i < 3; i++ {
		w.wave[i] = 0.5 + 0.5*math.Cos(2.0*math.Pi*(phase-float64(i)/3.0))
	}
	w.core = 0.5 + 0.5*math.Cos(2.0*math.Pi*phase)
	return w
}

type renderConfig struct {
	size      int
	pal       statusPalette
	sw        scanWeights
	aa        float64
	invSize   float64
	maxDistSq float64
}

func newRenderConfig(size int, status Status, scanPhase float64) renderConfig {
	aa := 0.28 / float64(size)
	invSize := 2.0 / float64(size)
	maxDist := discOuterR + aa + 0.5*math.Sqrt2*invSize
	return renderConfig{
		size:      size,
		pal:       paletteForStatus(status),
		sw:        makeScanWeights(scanPhase),
		aa:        aa,
		invSize:   invSize,
		maxDistSq: maxDist * maxDist,
	}
}

func (rc renderConfig) samplePixel(px, py int) linColor {
	cx := (float64(px)+0.5)*rc.invSize - 1.0
	cy := (float64(py)+0.5)*rc.invSize - 1.0
	if cx*cx+cy*cy > rc.maxDistSq {
		return linColor{}
	}
	return samplePixel4x4(px, py, rc)
}

func (rc renderConfig) renderRows(emit func(idx int, acc linColor)) {
	for py := 0; py < rc.size; py++ {
		row := py * rc.size
		for px := 0; px < rc.size; px++ {
			emit(row+px, rc.samplePixel(px, py))
		}
	}
}

// RenderStraightBGRA renders the Variant 1 Refined Signal Disc into dst as packed
// little-endian 0xAARRGGBB (B, G, R, A byte order in memory) straight (non-premultiplied)
// sRGB, matching Win32 CreateIconIndirect / DrawIconEx expectations for 32bpp icons.
// When scanPhase < 0, the static icon is rendered.
func RenderStraightBGRA(dst []uint32, size int, status Status, scanPhase float64) {
	if size <= 0 || size > maxRenderSize || len(dst) < size*size {
		return
	}
	rc := newRenderConfig(size, status, scanPhase)
	rc.renderRows(func(idx int, acc linColor) {
		dst[idx] = packStraightBGRA(acc)
	})
}

// RenderPremulBGRABytes renders the icon into a newly allocated size*size*4 byte
// buffer in B, G, R, A premultiplied sRGB order.
func RenderPremulBGRABytes(size int, status Status, scanPhase float64) []byte {
	if size <= 0 || size > maxRenderSize {
		return nil
	}
	rc := newRenderConfig(size, status, scanPhase)
	out := make([]byte, size*size*4)
	rc.renderRows(func(idx int, acc linColor) {
		if acc.a <= 1e-6 {
			return
		}
		v := packPremulBGRA(acc)
		j := idx * 4
		out[j] = byte(v)
		out[j+1] = byte(v >> 8)
		out[j+2] = byte(v >> 16)
		out[j+3] = byte(v >> 24)
	})
	return out
}

func samplePixel4x4(px, py int, rc renderConfig) linColor {
	const ss = 4
	const invN = 1.0 / float64(ss*ss)
	var acc linColor
	for sy := 0; sy < ss; sy++ {
		ny := (float64(py)+(float64(sy)+0.5)/float64(ss))*rc.invSize - 1.0
		for sx := 0; sx < ss; sx++ {
			nx := (float64(px)+(float64(sx)+0.5)/float64(ss))*rc.invSize - 1.0
			s := shadeRefinedSignalDisc(nx, ny, rc.aa, rc.pal, rc.sw)
			acc.r += s.r
			acc.g += s.g
			acc.b += s.b
			acc.a += s.a
		}
	}
	acc.r *= invN
	acc.g *= invN
	acc.b *= invN
	acc.a *= invN
	return acc
}

func packPremulBGRA(acc linColor) uint32 {
	if acc.a <= 1e-6 {
		return 0
	}
	a := clamp01(acc.a)
	sr := linToSrgb(acc.r / a)
	sg := linToSrgb(acc.g / a)
	sb := linToSrgb(acc.b / a)
	au := uint32(math.Round(a * 255.0))
	ru := minU32(uint32(math.Round(sr*a*255.0)), au)
	gu := minU32(uint32(math.Round(sg*a*255.0)), au)
	bu := minU32(uint32(math.Round(sb*a*255.0)), au)
	return (au << 24) | (ru << 16) | (gu << 8) | bu
}

func packStraightBGRA(acc linColor) uint32 {
	if acc.a <= 1e-6 {
		return 0
	}
	a := clamp01(acc.a)
	au := uint32(math.Round(a * 255.0))
	ru := uint32(math.Round(linToSrgb(acc.r/a) * 255.0))
	gu := uint32(math.Round(linToSrgb(acc.g/a) * 255.0))
	bu := uint32(math.Round(linToSrgb(acc.b/a) * 255.0))
	return (au << 24) | (ru << 16) | (gu << 8) | bu
}

func minU32(a, b uint32) uint32 {
	if a < b {
		return a
	}
	return b
}

func shadeRefinedSignalDisc(x, y, aa float64, pal statusPalette, sw scanWeights) linColor {
	dist := math.Sqrt(x*x + y*y)
	outerCov := sdfCov(dist-discOuterR, aa)
	if outerCov <= 0 {
		return linColor{}
	}
	bg := shadeDiscBase(x, y, dist, aa, pal)
	bg = shadeWavesAndCore(bg, vec2{x, y}, aa, pal, sw)
	bg.r *= outerCov
	bg.g *= outerCov
	bg.b *= outerCov
	bg.a *= outerCov
	return bg
}

func shadeDiscBase(x, y, dist, aa float64, pal statusPalette) linColor {
	dt := clamp01((x + y + 1.48) / 2.96)
	var bg linColor
	if dt < 0.48 {
		bg = lerpLin(pal.cTopLeft, pal.cMid, dt/0.48)
	} else {
		bg = lerpLin(pal.cMid, pal.cBotRight, (dt-0.48)/0.52)
	}

	hlX, hlY := x+0.34, y+0.44
	bg = over(bg, linColor{r: 1, g: 1, b: 1, a: math.Exp(-(hlX*hlX+hlY*hlY)*2.8) * 0.22}, 1.0)

	if y < 0.08 {
		topFactor := clamp01((-y + 0.08) / discOuterR)
		rim := sdfCov(math.Max(dist-discOuterR+0.002, -(dist-discOuterR+0.036)), aa)
		bg = over(bg, linColor{r: 1, g: 1, b: 1, a: rim * topFactor * 0.40}, 1.0)
	}

	if y > -0.10 {
		botFactor := clamp01((y + 0.10) / discOuterR)
		bevel := smoothstep(discOuterR-0.11, discOuterR, dist) * botFactor * 0.68
		bg = over(bg, linColor{r: pal.cBevel.r, g: pal.cBevel.g, b: pal.cBevel.b, a: bevel}, 1.0)
	}

	edgeLine := smoothstep(discOuterR-0.022, discOuterR, dist) * 0.26
	return over(bg, linColor{r: pal.cBevel.r, g: pal.cBevel.g, b: pal.cBevel.b, a: edgeLine}, 1.0)
}

func wrapWaveAngle(v vec2) float64 {
	dAng := math.Atan2(v.y, v.x) - waveMidAng
	if dAng > math.Pi {
		dAng -= 2.0 * math.Pi
	} else if dAng < -math.Pi {
		dAng += 2.0 * math.Pi
	}
	return dAng
}

func waveDistances(p vec2) (vLen, dDot float64, arcs [3]float64, dMin float64) {
	v := p.sub(waveOrigin)
	vLen = v.len()
	dAng := wrapWaveAngle(v)
	dDot = vLen - waveDotR
	dMin = dDot
	for i := 0; i < 3; i++ {
		da := sdTaperedArc(p, vLen, dAng, waveRadii[i], waveHalfSpan, wavePeakW[i], waveTipW[i], waveEPPlus[i], waveEPMinus[i])
		arcs[i] = da
		if da < dMin {
			dMin = da
		}
	}
	return vLen, dDot, arcs, dMin
}

func waveMinDist(p vec2) float64 {
	v := p.sub(waveOrigin)
	vLen := v.len()
	dAng := wrapWaveAngle(v)
	dMin := vLen - waveDotR
	for i := 0; i < 3; i++ {
		if da := sdTaperedArc(p, vLen, dAng, waveRadii[i], waveHalfSpan, wavePeakW[i], waveTipW[i], waveEPPlus[i], waveEPMinus[i]); da < dMin {
			dMin = da
		}
	}
	return dMin
}

func shadeWavesAndCore(bg linColor, p vec2, aa float64, pal statusPalette, sw scanWeights) linColor {
	dOrigin, dDot, arcs, dWaves := waveDistances(p)
	if dWaves > -0.02 && dWaves < 0.045 {
		if dLip := waveMinDist(vec2{p.x, p.y - 0.022}); dLip < 0.02 {
			bg = over(bg, linColor{r: 1, g: 1, b: 1, a: sdfCov(dLip, aa) * 0.24}, 1.0)
		}
	}

	obs := lerpLin(pal.bgTop, pal.glyphDark, clamp01((p.y+0.8)/1.6))
	obs.a = 1.0
	if dc := sdfCov(dDot, aa); dc > 0 {
		bg = over(bg, obs, dc)
	}

	for i := 0; i < 3; i++ {
		cov := sdfCov(arcs[i], aa)
		if cov <= 0 {
			continue
		}
		waveCol := obs
		if sw.active {
			waveCol = lerpLin(pal.glyphDark, pal.cTopLeft, sw.wave[i]*0.38)
			waveCol.a = 1.0
		}
		bg = over(bg, waveCol, cov)
	}

	return shadeOriginCore(bg, dOrigin, aa, pal, sw)
}

func shadeOriginCore(bg linColor, dOrigin, aa float64, pal statusPalette, sw scanWeights) linColor {
	cc := sdfCov(dOrigin-waveCoreR, aa)
	if cc <= 0 {
		return bg
	}
	cr := clamp01(dOrigin / waveCoreR)
	coreCol := lerpLin(pal.hiLight, pal.bright, cr*0.75)
	if sw.active {
		scanCore := lerpLin(whiteLin, pal.hiLight, cr*0.65)
		coreCol = lerpLin(coreCol, scanCore, sw.core*0.85)
	}
	coreCol.a = 1.0
	return over(bg, coreCol, cc)
}
