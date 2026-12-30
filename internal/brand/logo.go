package brand

import (
	"image"
	"image/color"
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
	accent    linColor
	bright    linColor
	hiLight   linColor
	deep      linColor
	bgTop     linColor
	cTopLeft  linColor
	cMid      linColor
	cBotRight linColor
	cBevel    linColor
	glyphDark linColor
}

var (
	waveOrigin = vec2{-0.35, 0.37}
	waveRadii  = [3]float64{0.425, 0.695, 0.965}
	wavePeakW  = [3]float64{0.084, 0.086, 0.088}
	waveTipW   = [3]float64{0.064, 0.066, 0.068}
	whiteLin   = hexLin(0xFFFFFF, 1)
)

const (
	discOuterR   = 0.91
	waveMidAng   = -math.Pi / 4.0
	waveHalfSpan = 0.635 // ~73 deg total sweep
	waveDotR     = 0.172
	waveCoreR    = 0.072
)

var statusPalettes = [5]statusPalette{
	StatusOK: {
		accent:    hexLin(0x1DB954, 1),
		bright:    hexLin(0x2CF074, 1),
		hiLight:   hexLin(0x9CFFC0, 1),
		deep:      hexLin(0x118539, 1),
		bgTop:     hexLin(0x16261C, 1),
		cTopLeft:  hexLin(0x26E86B, 1),
		cMid:      hexLin(0x1DB954, 1),
		cBotRight: hexLin(0x107E36, 1),
		cBevel:    hexLin(0x073818, 1),
		glyphDark: hexLin(0x0C140F, 1),
	},
	StatusScan: {
		accent:    hexLin(0x1ED760, 1),
		bright:    hexLin(0x52FF91, 1),
		hiLight:   hexLin(0xCEFFDF, 1),
		deep:      hexLin(0x139B43, 1),
		bgTop:     hexLin(0x1A3223, 1),
		cTopLeft:  hexLin(0x4CFF8A, 1),
		cMid:      hexLin(0x1ED760, 1),
		cBotRight: hexLin(0x118D3C, 1),
		cBevel:    hexLin(0x083E1B, 1),
		glyphDark: hexLin(0x0A120D, 1),
	},
	StatusAmber: {
		accent:    hexLin(0xF59E0B, 1),
		bright:    hexLin(0xFFBE3D, 1),
		hiLight:   hexLin(0xFFE7A8, 1),
		deep:      hexLin(0xB46606, 1),
		bgTop:     hexLin(0x2E2212, 1),
		cTopLeft:  hexLin(0xFFC845, 1),
		cMid:      hexLin(0xF59E0B, 1),
		cBotRight: hexLin(0xA65804, 1),
		cBevel:    hexLin(0x4D2702, 1),
		glyphDark: hexLin(0x181108, 1),
	},
	StatusRed: {
		accent:    hexLin(0xF15E6C, 1),
		bright:    hexLin(0xFF8390, 1),
		hiLight:   hexLin(0xFFD0D5, 1),
		deep:      hexLin(0xAF2B39, 1),
		bgTop:     hexLin(0x2E1619, 1),
		cTopLeft:  hexLin(0xFF8592, 1),
		cMid:      hexLin(0xF15E6C, 1),
		cBotRight: hexLin(0x9E2634, 1),
		cBevel:    hexLin(0x4B0F17, 1),
		glyphDark: hexLin(0x190A0C, 1),
	},
	StatusGray: {
		accent:    hexLin(0x7A8288, 1),
		bright:    hexLin(0xA8B0B7, 1),
		hiLight:   hexLin(0xDEE3E8, 1),
		deep:      hexLin(0x4B5257, 1),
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

// RenderPremulBGRA renders the Variant 1 Refined Signal Disc into dst as packed
// little-endian 0xAARRGGBB (B, G, R, A byte order in memory) premultiplied sRGB.
// When scanPhase < 0, the static icon is rendered.
func RenderPremulBGRA(dst []uint32, size int, status Status, scanPhase float64) {
	if size <= 0 || len(dst) < size*size {
		return
	}
	pal := paletteForStatus(status)
	aa := 0.28 / float64(size)
	for py := 0; py < size; py++ {
		row := py * size
		for px := 0; px < size; px++ {
			dst[row+px] = packPremulBGRA(samplePixel4x4(px, py, size, aa, pal, scanPhase))
		}
	}
}

// RenderStraightBGRA renders the Variant 1 Refined Signal Disc into dst as packed
// little-endian 0xAARRGGBB (B, G, R, A byte order in memory) straight (non-premultiplied)
// sRGB, matching Win32 CreateIconIndirect / DrawIconEx expectations for 32bpp icons.
// When scanPhase < 0, the static icon is rendered.
func RenderStraightBGRA(dst []uint32, size int, status Status, scanPhase float64) {
	if size <= 0 || len(dst) < size*size {
		return
	}
	pal := paletteForStatus(status)
	aa := 0.28 / float64(size)
	for py := 0; py < size; py++ {
		row := py * size
		for px := 0; px < size; px++ {
			dst[row+px] = packStraightBGRA(samplePixel4x4(px, py, size, aa, pal, scanPhase))
		}
	}
}

// RenderPremulBGRABytes renders the icon into a newly allocated size*size*4 byte
// buffer in B, G, R, A premultiplied sRGB order matching RenderPremulBGRA.
func RenderPremulBGRABytes(size int, status Status, scanPhase float64) []byte {
	if size <= 0 {
		return nil
	}
	pixels := make([]uint32, size*size)
	RenderPremulBGRA(pixels, size, status, scanPhase)
	out := make([]byte, len(pixels)*4)
	for i, v := range pixels {
		j := i * 4
		out[j] = byte(v)
		out[j+1] = byte(v >> 8)
		out[j+2] = byte(v >> 16)
		out[j+3] = byte(v >> 24)
	}
	return out
}

// RenderNRGBA renders the icon into a straight-alpha image.NRGBA.
func RenderNRGBA(size int, status Status, scanPhase float64) *image.NRGBA {
	if size <= 0 {
		return nil
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	pal := paletteForStatus(status)
	aa := 0.28 / float64(size)
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			img.SetNRGBA(px, py, toNRGBA(samplePixel4x4(px, py, size, aa, pal, scanPhase)))
		}
	}
	return img
}

func samplePixel4x4(px, py, size int, aa float64, pal statusPalette, scanPhase float64) linColor {
	const ss = 4
	const invN = 1.0 / float64(ss*ss)
	var acc linColor
	invSize := 2.0 / float64(size)
	for sy := 0; sy < ss; sy++ {
		ny := (float64(py)+(float64(sy)+0.5)/float64(ss))*invSize - 1.0
		for sx := 0; sx < ss; sx++ {
			nx := (float64(px)+(float64(sx)+0.5)/float64(ss))*invSize - 1.0
			s := shadeRefinedSignalDisc(nx, ny, aa, pal, scanPhase)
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

func toNRGBA(c linColor) color.NRGBA {
	if c.a <= 1e-6 {
		return color.NRGBA{}
	}
	a := clamp01(c.a)
	return color.NRGBA{
		R: uint8(math.Round(linToSrgb(c.r/a) * 255.0)),
		G: uint8(math.Round(linToSrgb(c.g/a) * 255.0)),
		B: uint8(math.Round(linToSrgb(c.b/a) * 255.0)),
		A: uint8(math.Round(a * 255.0)),
	}
}

func minU32(a, b uint32) uint32 {
	if a < b {
		return a
	}
	return b
}

func shadeRefinedSignalDisc(x, y, aa float64, pal statusPalette, scanPhase float64) linColor {
	dist := math.Hypot(x, y)
	outerCov := sdfCov(dist-discOuterR, aa)
	if outerCov <= 0 {
		return linColor{}
	}
	bg := shadeDiscBase(x, y, dist, aa, pal)
	bg = shadeWavesAndCore(bg, vec2{x, y}, aa, pal, scanPhase)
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

	hlR := math.Hypot(x+0.34, y+0.44)
	bg = over(bg, linColor{r: 1, g: 1, b: 1, a: math.Exp(-hlR*hlR*2.8) * 0.22}, 1.0)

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

func waveMinDist(p vec2) float64 {
	d := p.sub(waveOrigin).len() - waveDotR
	for i := 0; i < 3; i++ {
		if da := sdTaperedArc(p, waveOrigin, waveRadii[i], waveMidAng, waveHalfSpan, wavePeakW[i], waveTipW[i]); da < d {
			d = da
		}
	}
	return d
}

func shadeWavesAndCore(bg linColor, p vec2, aa float64, pal statusPalette, scanPhase float64) linColor {
	dDot := p.sub(waveOrigin).len() - waveDotR
	dWaves := waveMinDist(p)
	dLip := waveMinDist(vec2{p.x, p.y - 0.022})
	if dLip < 0.02 && dWaves > -0.02 {
		bg = over(bg, linColor{r: 1, g: 1, b: 1, a: sdfCov(dLip, aa) * 0.24}, 1.0)
	}

	obs := lerpLin(pal.bgTop, pal.glyphDark, clamp01((p.y+0.8)/1.6))
	obs.a = 1.0
	if dc := sdfCov(dDot, aa); dc > 0 {
		bg = over(bg, obs, dc)
	}

	hasScan := scanPhase >= 0
	var phase float64
	if hasScan {
		phase = scanPhase - math.Floor(scanPhase)
	}
	for i := 0; i < 3; i++ {
		da := sdTaperedArc(p, waveOrigin, waveRadii[i], waveMidAng, waveHalfSpan, wavePeakW[i], waveTipW[i])
		cov := sdfCov(da, aa)
		if cov <= 0 {
			continue
		}
		waveCol := obs
		if hasScan {
			mix := 0.5 + 0.5*math.Cos(2.0*math.Pi*(phase-float64(i)/3.0))
			waveCol = lerpLin(pal.glyphDark, pal.cTopLeft, mix*0.38)
			waveCol.a = 1.0
		}
		bg = over(bg, waveCol, cov)
	}

	return shadeOriginCore(bg, p, aa, pal, hasScan, phase)
}

func shadeOriginCore(bg linColor, p vec2, aa float64, pal statusPalette, hasScan bool, phase float64) linColor {
	dOrigin := p.sub(waveOrigin).len()
	cc := sdfCov(dOrigin-waveCoreR, aa)
	if cc <= 0 {
		return bg
	}
	cr := clamp01(dOrigin / waveCoreR)
	coreCol := lerpLin(pal.hiLight, pal.bright, cr*0.75)
	if hasScan {
		pulse := 0.5 + 0.5*math.Cos(2.0*math.Pi*phase)
		scanCore := lerpLin(whiteLin, pal.hiLight, cr*0.65)
		coreCol = lerpLin(coreCol, scanCore, pulse*0.85)
	}
	coreCol.a = 1.0
	return over(bg, coreCol, cc)
}
