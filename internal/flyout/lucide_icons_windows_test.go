//go:build windows

package flyout

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"
)

func (d *dibBuffer) clearZero() {
	total := d.width * d.height * 4
	raw := unsafe.Slice((*byte)(d.bits), total)
	clear(raw)
}

func (d *dibBuffer) bgraAt(x, y int) (b, g, r, a byte) {
	off := (y*d.width + x) * 4
	raw := unsafe.Slice((*byte)(d.bits), d.width*d.height*4)
	return raw[off+0], raw[off+1], raw[off+2], raw[off+3]
}

func renderLucideTestDIB(t *testing.T, canvasSize int, draw func(gp *gpGraphics)) *dibBuffer {
	t.Helper()
	buf, err := newDIBBuffer(canvasSize, canvasSize)
	if err != nil {
		t.Fatalf("newDIBBuffer(%d): %v", canvasSize, err)
	}
	t.Cleanup(buf.close)
	buf.clearZero()

	gp, err := newGPGraphics(buf.hdcMem, 1.0)
	if err != nil {
		t.Fatalf("newGPGraphics: %v", err)
	}
	defer gp.close()

	draw(gp)
	return buf
}

func TestParseSVGPathAllCommands(t *testing.T) {
	tests := []struct {
		name      string
		d         string
		wantKinds []svgCmdKind
		wantEnd   [2]float64
		checkEnd  bool
	}{
		{
			name:      "empty",
			d:         "   \t\r\n  ",
			wantKinds: nil,
		},
		{
			name:      "move_line_implicit_and_close",
			d:         "M2,3 5 6 L8 9 l2-1 H15 h-2 V12 v3 Z",
			wantKinds: []svgCmdKind{svgCmdMove, svgCmdLine, svgCmdLine, svgCmdLine, svgCmdLine, svgCmdLine, svgCmdLine, svgCmdLine, svgCmdClose},
			wantEnd:   [2]float64{2, 3},
			checkEnd:  true,
		},
		{
			name:      "relative_move_implicit_rel_line",
			d:         "m4 5 2 3-1 2z",
			wantKinds: []svgCmdKind{svgCmdMove, svgCmdLine, svgCmdLine, svgCmdClose},
			wantEnd:   [2]float64{4, 5},
			checkEnd:  true,
		},
		{
			name:      "cubic_and_smooth_cubic_reflection",
			d:         "M0 0 C1 2 3 4 5 6 c1 0 2 1 3 2 S10 12 12 10 s2-2 4 0",
			wantKinds: []svgCmdKind{svgCmdMove, svgCmdCubic, svgCmdCubic, svgCmdCubic, svgCmdCubic},
			wantEnd:   [2]float64{16, 10},
			checkEnd:  true,
		},
		{
			name:      "smooth_cubic_without_prev_cubic",
			d:         "M2 2 S6 8 10 4",
			wantKinds: []svgCmdKind{svgCmdMove, svgCmdCubic},
			wantEnd:   [2]float64{10, 4},
			checkEnd:  true,
		},
		{
			name:      "quad_and_smooth_quad_reflection",
			d:         "M0 0 Q2 4 4 0 q2-4 4 0 T12 0 t4 0",
			wantKinds: []svgCmdKind{svgCmdMove, svgCmdCubic, svgCmdCubic, svgCmdCubic, svgCmdCubic},
			wantEnd:   [2]float64{16, 0},
			checkEnd:  true,
		},
		{
			name:      "smooth_quad_without_prev_quad",
			d:         "M1 1 T5 5",
			wantKinds: []svgCmdKind{svgCmdMove, svgCmdCubic},
			wantEnd:   [2]float64{5, 5},
			checkEnd:  true,
		},
		{
			name:      "arcs_all_flags_compact_and_rotated",
			d:         "M10 2A8 4 45 0118 10a2 2 0 10-4 0A5 5 0 1110 2a1 1 0 001 1",
			wantKinds: nil, // variable cubic count; verified below
		},
		{
			name:      "arc_scaled_radii_and_negative_radii",
			d:         "M0 0 A-1 -1 0 0 1 10 0",
			wantKinds: []svgCmdKind{svgCmdMove, svgCmdCubic, svgCmdCubic},
			wantEnd:   [2]float64{10, 0},
			checkEnd:  true,
		},
		{
			name:      "arc_zero_radius_fallback_line",
			d:         "M2 2 A0 5 0 0 1 8 6",
			wantKinds: []svgCmdKind{svgCmdMove, svgCmdLine},
			wantEnd:   [2]float64{8, 6},
			checkEnd:  true,
		},
		{
			name:      "arc_coincident_endpoints_omitted",
			d:         "M5 5 A3 3 0 1 1 5 5",
			wantKinds: []svgCmdKind{svgCmdMove},
			wantEnd:   [2]float64{5, 5},
			checkEnd:  true,
		},
		{
			name:      "scientific_and_leading_dot_numbers",
			d:         "M+1e1-.5L.25E+1 2.5e-1",
			wantKinds: []svgCmdKind{svgCmdMove, svgCmdLine},
			wantEnd:   [2]float64{2.5, 0.25},
			checkEnd:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmds, err := parseSVGPath(tc.d)
			if err != nil {
				t.Fatalf("parseSVGPath(%q) error: %v", tc.d, err)
			}
			if tc.wantKinds != nil {
				if len(cmds) != len(tc.wantKinds) {
					t.Fatalf("got %d cmds, want %d", len(cmds), len(tc.wantKinds))
				}
				for i, wk := range tc.wantKinds {
					if cmds[i].kind != wk {
						t.Errorf("cmd[%d].kind = %v, want %v", i, cmds[i].kind, wk)
					}
				}
			} else if tc.name == "arcs_all_flags_compact_and_rotated" && len(cmds) < 5 {
				t.Fatalf("expected >=5 arc cubic cmds, got %d", len(cmds))
			}
			if tc.checkEnd && len(cmds) > 0 {
				last := cmds[len(cmds)-1]
				var got [2]float64
				switch last.kind {
				case svgCmdMove, svgCmdLine:
					got = last.pts[0]
				case svgCmdCubic:
					got = last.pts[2]
				case svgCmdClose:
					got = cmds[0].pts[0]
				}
				if math.Hypot(got[0]-tc.wantEnd[0], got[1]-tc.wantEnd[1]) > 1e-6 {
					t.Errorf("end point = %v, want %v", got, tc.wantEnd)
				}
			}
		})
	}
}

func TestParseSVGPathMalformedErrors(t *testing.T) {
	badPaths := []struct {
		name string
		d    string
	}{
		{"leading_number", "10 20"},
		{"unknown_cmd", "X1 2"},
		{"truncated_move", "M10"},
		{"truncated_line", "M0 0 L5"},
		{"truncated_h", "M0 0 H"},
		{"truncated_v", "M0 0 V"},
		{"truncated_cubic_p1", "M0 0 C1"},
		{"truncated_cubic_p2", "M0 0 C1 2 3"},
		{"truncated_cubic_end", "M0 0 C1 2 3 4 5"},
		{"truncated_smooth_cubic", "M0 0 S1 2 3"},
		{"truncated_quad_ctrl", "M0 0 Q1"},
		{"truncated_quad_end", "M0 0 Q1 2 3"},
		{"truncated_smooth_quad", "M0 0 T1"},
		{"truncated_arc_radii", "M0 0 A5"},
		{"truncated_arc_rot", "M0 0 A5 5"},
		{"truncated_arc_flag1", "M0 0 A5 5 0"},
		{"truncated_arc_flag2", "M0 0 A5 5 0 1"},
		{"invalid_arc_flag", "M0 0 A5 5 0 2 1 10 10"},
		{"truncated_arc_end", "M0 0 A5 5 0 0 1 10"},
		{"lone_dot", "M. 1"},
		{"bad_exponent", "M1e 2"},
		{"bad_exponent_sign", "M1e+ 2"},
		{"stray_number_after_close", "M0 0 L5 5 Z 10 10"},
	}

	for _, tc := range badPaths {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseSVGPath(tc.d); err == nil {
				t.Errorf("parseSVGPath(%q): expected error, got nil", tc.d)
			}
		})
	}

	// Verify unsupported command guard directly.
	var st svgPathState
	sc := svgScanner{s: ""}
	if _, err := st.step(&sc, 'X'); err == nil {
		t.Error("expected error for unsupported command 'X'")
	}
	if ang := vecAngle(0, 0, 1, 0); ang != 0 {
		t.Errorf("vecAngle zero vector = %v, want 0", ang)
	}
}

func TestCompileSVGPrimitivesAndHelpers(t *testing.T) {
	if got := circleToSVGCommands(svgCircle{12, 12, 0}); got != nil {
		t.Fatalf("zero radius circle = %v, want nil", got)
	}
	if got := rectToSVGCommands(svgRect{0, 0, 0, 10, 0, 0}); got != nil {
		t.Fatalf("zero width rect = %v, want nil", got)
	}
	if got := polyToSVGCommands(svgPoly{pts: [][2]float64{{1, 1}}}); got != nil {
		t.Fatalf("single point poly = %v, want nil", got)
	}

	spec := svgIconSpec{
		name:    "composite",
		paths:   []string{"M2 2 L6 6"},
		circles: []svgCircle{{12, 12, 4}},
		lines:   []svgLine{{2, 20, 22, 20}},
		rects: []svgRect{
			{2, 2, 8, 8, 0, 0},
			{10, 2, 8, 8, 2, 0},
			{2, 10, 8, 8, 0, 10}, // ry clamped to h/2
		},
		polys: []svgPoly{
			{pts: [][2]float64{{1, 1}, {5, 1}, {5, 5}}, closed: false},
			{pts: [][2]float64{{12, 12}, {16, 12}, {14, 16}}, closed: true},
		},
	}
	cmds, err := compileSVGIcon(spec)
	if err != nil {
		t.Fatalf("compileSVGIcon: %v", err)
	}
	if len(cmds) < 30 {
		t.Fatalf("expected >=30 compiled commands, got %d", len(cmds))
	}

	// Render composite primitives cleanly onto an offscreen DIB.
	buf := renderLucideTestDIB(t, 48, func(gp *gpGraphics) {
		drawSVGCommands(gp, cmds, 24, 24, 36, 0xFFFFFFFF)
	})
	lit := 0
	for y := 0; y < buf.height; y++ {
		for x := 0; x < buf.width; x++ {
			_, _, _, a := buf.bgraAt(x, y)
			if a > 0 {
				lit++
			}
		}
	}
	if lit == 0 {
		t.Fatal("expected non-zero rendered pixels for composite primitives")
	}

	// Verify compile error propagation.
	if _, err := compileSVGIcon(svgIconSpec{name: "bad", paths: []string{"M1"}}); err == nil {
		t.Fatal("expected error from malformed path in compileSVGIcon")
	}
}

func TestLucideIconCacheZeroAllocAndGuards(t *testing.T) {
	if got := lucideIconCommands(-1); got != nil {
		t.Fatalf("lucideIconCommands(-1) = %v, want nil", got)
	}
	if got := lucideIconCommands(lucideIconCount); got != nil {
		t.Fatalf("lucideIconCommands(count) = %v, want nil", got)
	}

	for id := lucideIconID(0); id < lucideIconCount; id++ {
		c1 := lucideIconCommands(id)
		c2 := lucideIconCommands(id)
		if len(c1) == 0 {
			t.Fatalf("icon %d (%s) compiled empty commands", id, lucideIconSpecs[id].name)
		}
		if &c1[0] != &c2[0] {
			t.Fatalf("icon %d (%s) cache returned distinct slice backing", id, lucideIconSpecs[id].name)
		}
	}

	allocs := testing.AllocsPerRun(100, func() {
		for id := lucideIconID(0); id < lucideIconCount; id++ {
			_ = lucideIconCommands(id)
		}
	})
	if allocs != 0 {
		t.Fatalf("lucideIconCommands allocated %.1f times per run, want 0", allocs)
	}

	// Safe guards on nil graphics, empty commands, and non-positive size.
	drawSVGCommands(nil, lucideIconCommands(lucideSearch), 12, 12, 14, 0xFFFFFFFF)
	drawLucideIcon(nil, lucideIconCount, 12, 12, 14, 0xFFFFFFFF)
	renderLucideTestDIB(t, 24, func(gp *gpGraphics) {
		drawSVGCommands(gp, nil, 12, 12, 14, 0xFFFFFFFF)
		drawSVGCommands(gp, lucideIconCommands(lucideSearch), 12, 12, 0, 0xFFFFFFFF)
	})

	if got := lucideStrokeWidth(12); got != lucideMinStrokePx {
		t.Errorf("lucideStrokeWidth(12) = %v, want %v", got, lucideMinStrokePx)
	}
	if got := lucideStrokeWidth(48); math.Abs(float64(got-4.0)) > 1e-5 {
		t.Errorf("lucideStrokeWidth(48) = %v, want 4.0", got)
	}
}

func TestLucideIconsRenderHollowAt14And48(t *testing.T) {
	type iconCase struct {
		name        string
		draw        func(gp *gpGraphics, cx, cy, size float32, argb uint32)
		hollowPts48 [][2]int // pixels in 64x64 DIB (icon 48px centered at 32,32) that MUST be transparent
		litPts48    [][2]int // pixels in 64x64 DIB that MUST be lit
	}

	icons := []iconCase{
		{
			name:        "search",
			draw:        drawIconScanRadar,
			hollowPts48: [][2]int{{30, 30}},
		},
		{
			name: "activity",
			draw: drawIconPulseBolt,
		},
		{
			name:        "refresh-cw",
			draw:        drawIconRefresh,
			hollowPts48: [][2]int{{32, 32}},
		},
		{
			name: "cloud-download",
			draw: func(gp *gpGraphics, cx, cy, size float32, argb uint32) {
				drawIconUpdateArrow(gp, cx, cy, size, argb, false)
			},
			hollowPts48: [][2]int{{28, 26}},
		},
		{
			name: "shield-check",
			draw: func(gp *gpGraphics, cx, cy, size float32, argb uint32) {
				drawIconShield(gp, cx, cy, size, argb, true)
			},
			hollowPts48: [][2]int{{32, 20}, {32, 42}},
		},
		{
			name: "shield",
			draw: func(gp *gpGraphics, cx, cy, size float32, argb uint32) {
				drawIconShield(gp, cx, cy, size, argb, false)
			},
			hollowPts48: [][2]int{{32, 32}},
		},
		{
			name:        "trash-2",
			draw:        drawIconTrash,
			hollowPts48: [][2]int{{23, 36}, {41, 36}},
		},
		{
			name:        "rotate-ccw",
			draw:        drawIconUndoRestore,
			hollowPts48: [][2]int{{32, 32}},
		},
		{
			name:        "folder",
			draw:        drawIconFolder,
			hollowPts48: [][2]int{{32, 34}},
		},
		{
			name:        "file-text",
			draw:        drawIconFileLog,
			hollowPts48: [][2]int{{26, 19}},
		},
		{
			name:        "power",
			draw:        drawIconPowerQuit,
			hollowPts48: [][2]int{{32, 40}},
		},
		{
			name:        "circle-check",
			draw:        drawIconCheckCircle,
			hollowPts48: [][2]int{{30, 20}},
		},
		{
			name:        "circle-minus",
			draw:        drawIconMinusCircle,
			hollowPts48: [][2]int{{32, 22}, {32, 42}},
		},
		{
			name:        "circle-x",
			draw:        drawIconErrorCross,
			hollowPts48: [][2]int{{32, 20}, {32, 44}},
		},
		{
			name:        "triangle-alert",
			draw:        drawIconAlertTriangle,
			hollowPts48: [][2]int{{25, 42}, {39, 42}},
			litPts48:    [][2]int{{32, 42}}, // Lucide "M12 17h.01" dot preserved
		},
		{
			name:        "crown",
			draw:        drawIconCrownStar,
			hollowPts48: [][2]int{{32, 34}},
		},
		{
			name:        "play",
			draw:        drawIconPlayTriangle,
			hollowPts48: [][2]int{{28, 32}},
		},
		{
			name:        "radio",
			draw:        drawIconSignalEmpty,
			hollowPts48: [][2]int{{32, 32}, {32, 16}},
		},
		{
			name:        "arrow-up-right",
			draw:        drawIconExternalArrow,
			hollowPts48: [][2]int{{22, 34}, {36, 42}},
		},
		{
			name:        "x",
			draw:        drawIconClose,
			hollowPts48: [][2]int{{32, 18}, {32, 46}},
		},
	}

	if len(icons) != int(lucideIconCount) {
		t.Fatalf("test icon table has %d entries, want %d", len(icons), lucideIconCount)
	}

	sizes := []struct {
		label  string
		canvas int
		icon   float32
	}{
		{"14px", 24, 14},
		{"48px", 64, 48},
	}

	for _, ic := range icons {
		for _, sz := range sizes {
			t.Run(ic.name+"_"+sz.label, func(t *testing.T) {
				center := float32(sz.canvas) / 2.0
				buf := renderLucideTestDIB(t, sz.canvas, func(gp *gpGraphics) {
					ic.draw(gp, center, center, sz.icon, 0xFFFFFFFF)
				})

				// Outer corners must remain completely transparent.
				corners := [][2]int{
					{0, 0},
					{sz.canvas - 1, 0},
					{0, sz.canvas - 1},
					{sz.canvas - 1, sz.canvas - 1},
				}
				for _, pt := range corners {
					b, g, r, a := buf.bgraAt(pt[0], pt[1])
					if a != 0 || r != 0 || g != 0 || b != 0 {
						t.Errorf("corner (%d,%d) not transparent: BGRA=(%d,%d,%d,%d)", pt[0], pt[1], b, g, r, a)
					}
				}

				// Count lit stroke pixels and confirm hollow outline coverage.
				lit := 0
				for y := 0; y < sz.canvas; y++ {
					for x := 0; x < sz.canvas; x++ {
						_, _, r, a := buf.bgraAt(x, y)
						if a > 16 || r > 16 {
							lit++
						}
					}
				}
				if lit == 0 {
					t.Fatalf("%s at %s produced zero stroke pixels", ic.name, sz.label)
				}
				if sz.icon == 48 {
					cov := 100.0 * float64(lit) / float64(sz.canvas*sz.canvas)
					if cov < 2.0 || cov > 48.0 {
						t.Errorf("%s at 48px coverage = %.1f%%, want 2%%..48%% hollow stroke", ic.name, cov)
					}
					for _, hp := range ic.hollowPts48 {
						b, g, r, a := buf.bgraAt(hp[0], hp[1])
						if a != 0 || r != 0 || g != 0 || b != 0 {
							t.Errorf("%s interior (%d,%d) is not hollow: BGRA=(%d,%d,%d,%d)", ic.name, hp[0], hp[1], b, g, r, a)
						}
					}
					for _, lp := range ic.litPts48 {
						_, _, r, a := buf.bgraAt(lp[0], lp[1])
						if a < 64 && r < 64 {
							t.Errorf("%s expected lit pixel at (%d,%d), got R=%d A=%d", ic.name, lp[0], lp[1], r, a)
						}
					}
				}
			})
		}
	}
}

func TestUpdateArrowHaloedAmberBadge(t *testing.T) {
	noBadge := renderLucideTestDIB(t, 64, func(gp *gpGraphics) {
		drawIconUpdateArrow(gp, 32, 32, 48, 0xFFFFFFFF, false)
	})
	withBadge := renderLucideTestDIB(t, 64, func(gp *gpGraphics) {
		drawIconUpdateArrow(gp, 32, 32, 48, 0xFFFFFFFF, true)
	})

	// Badge center in 64x64 DIB for 48px icon: (8 + 20.5*2, 8 + 4.0*2) = (49, 16).
	_, _, nr, na := noBadge.bgraAt(49, 16)
	if na != 0 || nr != 0 {
		t.Fatalf("expected transparent badge spot without update, got R=%d A=%d", nr, na)
	}
	b, g, r, a := withBadge.bgraAt(49, 16)
	if a < 200 || r < 220 || g < 140 || b > 60 {
		t.Fatalf("expected ColorWarnAmber dot at (49,16), got BGRA=(%d,%d,%d,%d)", b, g, r, a)
	}
}

func TestLucideLicenseFileCleanLF(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("icons", "LICENSE-Lucide.txt"))
	if err != nil {
		t.Fatalf("read LICENSE-Lucide.txt: %v", err)
	}
	if bytes.Contains(raw, []byte{'\r'}) {
		t.Fatal("LICENSE-Lucide.txt contains CR bytes; expected pure LF")
	}
	text := string(raw)
	if !strings.Contains(text, "ISC License") || !strings.Contains(text, "Lucide Icons") {
		t.Fatal("LICENSE-Lucide.txt missing expected ISC/Lucide header")
	}
}

func TestLucideRadioLayersZeroAllocAndIntact(t *testing.T) {
	if len(lucideIconSpecs[lucideRadio].paths) != 4 || len(lucideIconSpecs[lucideRadio].circles) != 1 {
		t.Fatalf("lucideIconSpecs[lucideRadio] modified unexpectedly: %+v", lucideIconSpecs[lucideRadio])
	}
	l1 := lucideRadioLayerCommands()
	l2 := lucideRadioLayerCommands()
	for i := 0; i < 3; i++ {
		if len(l1[i]) == 0 {
			t.Fatalf("radio layer %d compiled empty", i)
		}
		if &l1[i][0] != &l2[i][0] {
			t.Fatalf("radio layer %d cache returned distinct slice backing", i)
		}
	}
	allocs := testing.AllocsPerRun(100, func() {
		_ = lucideRadioLayerCommands()
	})
	if allocs != 0 {
		t.Fatalf("lucideRadioLayerCommands allocated %.1f times per run, want 0", allocs)
	}
	// Verify animated scanning radar renders without filling the interior dot gap.
	buf := renderLucideTestDIB(t, 64, func(gp *gpGraphics) {
		drawIconSignalScanning(gp, 32, 32, 48, 0.25, false)
	})
	_, _, _, a := buf.bgraAt(32, 32)
	if a != 0 {
		t.Fatalf("scanning radar center (32,32) must stay hollow, got alpha=%d", a)
	}
	drawIconSignalScanning(nil, 32, 32, 48, 0.25, false)
}
