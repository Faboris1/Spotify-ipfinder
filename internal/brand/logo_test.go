package brand

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func renderNRGBA(size int, status Status, scanPhase float64) *image.NRGBA {
	if size <= 0 || size > maxRenderSize {
		return nil
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	rc := newRenderConfig(size, status, scanPhase)
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			img.SetNRGBA(px, py, toNRGBA(rc.samplePixel(px, py)))
		}
	}
	return img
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

var testSizes = []int{16, 20, 24, 28, 32, 42, 64}

func TestSafetyBounds(t *testing.T) {
	dst := make([]uint32, 16*16)
	for i := range dst {
		dst[i] = 0xDEADBEEF
	}
	RenderStraightBGRA(dst, 0, StatusOK, -1)
	RenderStraightBGRA(dst, -8, StatusOK, -1)
	RenderStraightBGRA(dst, maxRenderSize+1, StatusOK, -1)
	RenderStraightBGRA(dst[:10], 16, StatusOK, -1)
	for i, v := range dst {
		if v != 0xDEADBEEF {
			t.Fatalf("dst[%d] mutated on invalid input: got %#x", i, v)
		}
	}
	if b := RenderPremulBGRABytes(0, StatusOK, -1); b != nil {
		t.Fatalf("expected nil bytes for size 0, got len %d", len(b))
	}
	if b := RenderPremulBGRABytes(-4, StatusOK, -1); b != nil {
		t.Fatalf("expected nil bytes for negative size, got len %d", len(b))
	}
	if b := RenderPremulBGRABytes(maxRenderSize+1, StatusOK, -1); b != nil {
		t.Fatalf("expected nil bytes for oversized input, got len %d", len(b))
	}
	if img := renderNRGBA(0, StatusOK, -1); img != nil {
		t.Fatalf("expected nil image for size 0")
	}
	if img := renderNRGBA(-4, StatusOK, -1); img != nil {
		t.Fatalf("expected nil image for negative size")
	}
}

func TestCornersPremulAndBytesMatch(t *testing.T) {
	for _, size := range testSizes {
		raw := RenderPremulBGRABytes(size, StatusOK, -1)
		if len(raw) != size*size*4 {
			t.Fatalf("size %d: expected %d bytes, got %d", size, size*size*4, len(raw))
		}
		if raw[0] != 0 || raw[1] != 0 || raw[2] != 0 || raw[3] != 0 {
			t.Fatalf("size %d: corner (0,0) expected 0, got %v", size, raw[:4])
		}
		for i := 0; i < len(raw); i += 4 {
			b, g, r, a := raw[i], raw[i+1], raw[i+2], raw[i+3]
			if r > a || g > a || b > a {
				t.Fatalf("size %d idx %d: premul violated A=%d R=%d G=%d B=%d", size, i/4, a, r, g, b)
			}
		}
	}
}

func TestRenderStraightBGRA(t *testing.T) {
	dst := make([]uint32, 16*16)
	for i := range dst {
		dst[i] = 0xDEADBEEF
	}
	RenderStraightBGRA(dst, 0, StatusOK, -1)
	RenderStraightBGRA(dst, -8, StatusOK, -1)
	RenderStraightBGRA(dst[:10], 16, StatusOK, -1)
	for i, v := range dst {
		if v != 0xDEADBEEF {
			t.Fatalf("dst[%d] mutated on invalid input: got %#x", i, v)
		}
	}

	for _, size := range []int{16, 24, 32} {
		px := make([]uint32, size*size)
		RenderStraightBGRA(px, size, StatusOK, -1)
		img := renderNRGBA(size, StatusOK, -1)
		if px[0] != 0 {
			t.Fatalf("size %d: corner (0,0) expected 0, got %#08x", size, px[0])
		}
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				want := img.NRGBAAt(x, y)
				got := px[y*size+x]
				ga, gr, gg, gb := uint8(got>>24), uint8(got>>16), uint8(got>>8), uint8(got)
				if ga != want.A || gr != want.R || gg != want.G || gb != want.B {
					t.Fatalf("size %d (%d,%d): got ARGB(%d,%d,%d,%d), want NRGBA(%d,%d,%d,%d)",
						size, x, y, ga, gr, gg, gb, want.A, want.R, want.G, want.B)
				}
			}
		}
	}
}

func TestRenderNRGBA(t *testing.T) {
	const size = 32
	img := renderNRGBA(size, StatusOK, -1)
	if img == nil {
		t.Fatal("expected non-nil NRGBA image")
	}
	if b := img.Bounds(); b.Dx() != size || b.Dy() != size {
		t.Fatalf("unexpected bounds: %v", b)
	}
	if c := img.NRGBAAt(0, 0); c.A != 0 {
		t.Fatalf("expected transparent corner, got %+v", c)
	}
	if c := img.NRGBAAt(size/2, size/2); c.A != 255 {
		t.Fatalf("expected opaque center, got %+v", c)
	}
	if c := img.NRGBAAt(size/2, 4); c.A != 255 {
		t.Fatalf("expected opaque upper disc, got %+v", c)
	}
}

func TestAllStatusesDistinctAndUnknownFallback(t *testing.T) {
	statuses := []Status{StatusOK, StatusScan, StatusAmber, StatusRed, StatusGray}
	rendered := make([][]byte, len(statuses))
	for i, s := range statuses {
		rendered[i] = RenderPremulBGRABytes(32, s, -1)
		for j := 0; j < i; j++ {
			if bytes.Equal(rendered[i], rendered[j]) {
				t.Fatalf("status %d and status %d produced identical buffers", j, i)
			}
		}
	}
	gray := rendered[len(statuses)-1]
	if unk := RenderPremulBGRABytes(32, Status(999), -1); !bytes.Equal(gray, unk) {
		t.Fatal("unknown status did not fall back to StatusGray")
	}
	if neg := RenderPremulBGRABytes(32, Status(-1), -1); !bytes.Equal(gray, neg) {
		t.Fatal("negative status did not fall back to StatusGray")
	}
}

func TestScanFramesDistinctAndStaticPhase(t *testing.T) {
	frames := make([][]byte, ScanFrameCount)
	for i := 0; i < ScanFrameCount; i++ {
		phase := float64(i) / float64(ScanFrameCount)
		frames[i] = RenderPremulBGRABytes(32, StatusScan, phase)
		for j := 0; j < i; j++ {
			if bytes.Equal(frames[i], frames[j]) {
				t.Fatalf("scan frame %d and %d produced identical buffers", j, i)
			}
		}
	}
	// Wrapping check: phase 1.0 == phase 0.0, phase 1.5 == phase 0.5.
	wrapped := RenderPremulBGRABytes(32, StatusScan, 1.0)
	if !bytes.Equal(frames[0], wrapped) {
		t.Fatal("expected phase 1.0 to wrap to phase 0.0")
	}
	// Any negative or non-finite phase renders identical static output.
	staticA := RenderPremulBGRABytes(32, StatusScan, -1)
	staticB := RenderPremulBGRABytes(32, StatusScan, -0.25)
	staticNaN := RenderPremulBGRABytes(32, StatusScan, math.NaN())
	staticPInf := RenderPremulBGRABytes(32, StatusScan, math.Inf(1))
	staticNInf := RenderPremulBGRABytes(32, StatusScan, math.Inf(-1))
	if !bytes.Equal(staticA, staticB) {
		t.Fatal("expected all negative scanPhase values to produce identical static output")
	}
	if !bytes.Equal(staticA, staticNaN) || !bytes.Equal(staticA, staticPInf) || !bytes.Equal(staticA, staticNInf) {
		t.Fatal("expected NaN/Inf scanPhase values to produce static output")
	}
	if slices.Equal(staticA, frames[0]) {
		t.Fatal("expected animated scan frame 0 to differ from static StatusScan")
	}
}

func TestSDFHelpersEdgeCases(t *testing.T) {
	if got := srgbToLin(0.02); got <= 0 || got >= 0.02 {
		t.Fatalf("unexpected srgbToLin(0.02): %v", got)
	}
	if got := linToSrgb(-0.1); got != 0 {
		t.Fatalf("expected linToSrgb(-0.1)=0, got %v", got)
	}
	if got := linToSrgb(1.5); got != 1 {
		t.Fatalf("expected linToSrgb(1.5)=1, got %v", got)
	}
	if got := linToSrgb(0.001); got <= 0.001 {
		t.Fatalf("unexpected linToSrgb(0.001): %v", got)
	}
	if got := clamp01(-2); got != 0 {
		t.Fatalf("expected clamp01(-2)=0, got %v", got)
	}
	if got := clamp01(2); got != 1 {
		t.Fatalf("expected clamp01(2)=1, got %v", got)
	}
	if got := clamp01(math.NaN()); got != 0 {
		t.Fatalf("expected clamp01(NaN)=0, got %v", got)
	}
	ep := vec2{1, 0}
	if got := sdTaperedArc(vec2{1.2, 0}, 1.2, 0, 1, 0, 0.1, 0.05, ep, ep); math.Abs(got-0.15) > 1e-12 {
		t.Fatalf("expected sdTaperedArc with halfSpan=0 to use endpoint distance 0.15, got %v", got)
	}
	if got := smoothstep(0.5, 0.5, 0.2); got != 0 {
		t.Fatalf("expected smoothstep(0.5,0.5,0.2)=0, got %v", got)
	}
	if got := smoothstep(0.5, 0.5, 0.8); got != 1 {
		t.Fatalf("expected smoothstep(0.5,0.5,0.8)=1, got %v", got)
	}
	dst := linColor{r: 0.2, g: 0.3, b: 0.4, a: 1}
	if got := over(dst, linColor{r: 1, g: 1, b: 1, a: 1}, 0); got != dst {
		t.Fatalf("expected over with cov 0 to keep dst, got %+v", got)
	}
}

func TestSourceHygiene(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(".", name))
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", name, err)
		}
		if bytes.IndexByte(data, '\r') >= 0 {
			t.Fatalf("%s contains CR byte", name)
		}
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		lines := bytes.Count(data, []byte{'\n'})
		if lines >= 800 {
			t.Fatalf("%s has %d lines (limit < 800)", name, lines)
		}
		file, err := parser.ParseFile(fset, name, data, 0)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			span := fset.Position(fn.Body.Rbrace).Line - fset.Position(fn.Body.Lbrace).Line + 1
			if span > 50 {
				t.Fatalf("%s:%s is %d lines (limit <= 50)", name, fn.Name.Name, span)
			}
		}
	}
}
