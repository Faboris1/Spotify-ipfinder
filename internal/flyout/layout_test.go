package flyout

import (
	"math"
	"testing"
)

func rectsOverlap(a, b Rect) bool {
	return a.X < b.X+b.W && a.X+a.W > b.X && a.Y < b.Y+b.H && a.Y+a.H > b.Y
}

func assertLayoutInvariants(t *testing.T, name string, l Layout) {
	t.Helper()
	if l.Window.W != LogicalWidth || l.Window.H != LogicalHeight {
		t.Fatalf("%s: window size = %vx%v, want 372x512", name, l.Window.W, l.Window.H)
	}
	for i, ht := range l.Hits {
		if ht.Rect.X < 0 || ht.Rect.Y < 0 || ht.Rect.X+ht.Rect.W > LogicalWidth || ht.Rect.Y+ht.Rect.H > LogicalHeight {
			t.Errorf("%s: hit %d (id=%d) out of bounds: %+v", name, i, ht.ID, ht.Rect)
		}
		if ht.Rect.W < 24 || ht.Rect.H < 24 {
			t.Errorf("%s: hit %d (id=%d) below 24x24 minimum: %+v", name, i, ht.ID, ht.Rect)
		}
		for j := i + 1; j < len(l.Hits); j++ {
			if rectsOverlap(ht.Rect, l.Hits[j].Rect) {
				t.Errorf("%s: overlapping hits %d (id=%d %+v) and %d (id=%d %+v)",
					name, i, ht.ID, ht.Rect, j, l.Hits[j].ID, l.Hits[j].Rect)
			}
		}
	}
}

func TestAllTabLayoutsAndInvariants(t *testing.T) {
	cases := []struct {
		name    string
		tab     Tab
		snap    Snapshot
		scrollY float32
	}{
		{"overview-normal", TabOverview, Snapshot{HasPending: false}, 0},
		{"overview-pending", TabOverview, Snapshot{HasPending: true}, 0},
		{"servers-empty", TabServers, Snapshot{}, 0},
		{"servers-7", TabServers, Snapshot{Servers: makeServers(7)}, 0},
		{"servers-12-top", TabServers, Snapshot{Servers: makeServers(12)}, 0},
		{"servers-12-mid", TabServers, Snapshot{Servers: makeServers(12)}, 96},
		{"servers-12-end", TabServers, Snapshot{Servers: makeServers(12)}, 999},
		{"settings-user", TabSettings, Snapshot{IsAdmin: false}, 0},
		{"settings-admin", TabSettings, Snapshot{IsAdmin: true}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := ComputeLayout(tc.snap, tc.tab, tc.scrollY)
			assertLayoutInvariants(t, tc.name, l)
		})
	}

	// Verify exact 512px geometry anchors.
	ov := ComputeLayout(Snapshot{}, TabOverview, 0)
	if ov.ActivityCard.Y+ov.ActivityCard.H != 496 || ov.ActivityRowCount != 3 {
		t.Fatalf("overview normal activity mismatch: %+v", ov.ActivityCard)
	}
	ovp := ComputeLayout(Snapshot{HasPending: true}, TabOverview, 0)
	if ovp.PendingCard.H != 60 || ovp.ActivityCard.Y+ovp.ActivityCard.H != 496 || ovp.ActivityRowCount != 2 {
		t.Fatalf("overview pending mismatch: pending=%+v activity=%+v", ovp.PendingCard, ovp.ActivityCard)
	}

	// Verify scrollbar visibility threshold (> 7 rows).
	s7 := ComputeLayout(Snapshot{Servers: makeServers(7)}, TabServers, 0)
	if s7.ScrollbarVisible || s7.MaxScrollY != 0 {
		t.Fatalf("7 rows must not show scrollbar")
	}
	s12 := ComputeLayout(Snapshot{Servers: makeServers(12)}, TabServers, 100)
	if !s12.ScrollbarVisible || s12.MaxScrollY != 12*48-ServerListHeight {
		t.Fatalf("12 rows scrollbar mismatch: vis=%v max=%v", s12.ScrollbarVisible, s12.MaxScrollY)
	}
	// HitTest must resolve a visible server row and reject outside viewport.
	if ht, ok := s12.HitTest(100, ServerListTop+10); !ok || ht.ID < ControlServerRowBase {
		t.Fatalf("expected hit on scrolled server row, got (%+v, %v)", ht, ok)
	}
	if _, ok := s12.HitTest(1, 511); ok {
		t.Fatalf("expected miss in bottom margin")
	}
}

func TestRectHelpers(t *testing.T) {
	r := Rect{10, 20, 100, 50}
	if !r.Contains(10, 20) || r.Contains(110, 20) || r.Contains(10, 70) {
		t.Fatalf("Rect.Contains boundary mismatch")
	}
	sc := r.Scale(1.5)
	if sc.X != 15 || sc.Y != 30 || sc.W != 150 || sc.H != 75 {
		t.Fatalf("Rect.Scale mismatch: %+v", sc)
	}
	in := r.Inset(5, 10)
	if in.X != 15 || in.Y != 30 || in.W != 90 || in.H != 30 {
		t.Fatalf("Rect.Inset mismatch: %+v", in)
	}
	if z := r.Inset(999, 999); z.W != 0 || z.H != 0 {
		t.Fatalf("Rect.Inset should clamp negative sizes to 0")
	}
}

func TestSparklineAndCatmullRom(t *testing.T) {
	box := Rect{32, 196, 308, 40}
	if pts := SparklinePoints(nil, box, 18); pts != nil {
		t.Fatalf("expected nil for empty samples")
	}
	if pts := SparklinePoints([]int{0, -5}, box, 18); pts != nil {
		t.Fatalf("expected nil for non-positive samples")
	}
	if pts := SparklinePoints([]int{42}, box, 18); len(pts) != 1 || pts[0].X != box.X+box.W/2 {
		t.Fatalf("unexpected single-sample point: %+v", pts)
	}
	flat := SparklinePoints([]int{50, 50, 50}, box, 18)
	if len(flat) != 3 || flat[0].Y != flat[1].Y {
		t.Fatalf("unexpected flat samples: %+v", flat)
	}
	many := make([]int, 25)
	for i := range many {
		many[i] = 20 + i*5
	}
	pts := SparklinePoints(many, box, 0)
	if len(pts) != MaxSparklineSamples {
		t.Fatalf("expected cap %d, got %d", MaxSparklineSamples, len(pts))
	}
	if pts[0].Y <= pts[len(pts)-1].Y {
		t.Fatalf("higher ping must render higher (smaller Y): first=%v last=%v", pts[0].Y, pts[len(pts)-1].Y)
	}

	if segs := CatmullRomToCubic(pts[:1]); segs != nil {
		t.Fatalf("expected nil for <2 points")
	}
	segs := CatmullRomToCubic(pts)
	if len(segs) != len(pts)-1 {
		t.Fatalf("expected %d segments, got %d", len(pts)-1, len(segs))
	}
	for i, seg := range segs {
		if seg.P0 != pts[i] || seg.P1 != pts[i+1] {
			t.Fatalf("segment %d endpoints mismatch", i)
		}
	}
}

func TestComputeAnchorRectAllEdgesAndMultiMonitor(t *testing.T) {
	wa := Rect{0, 0, 1920, 1040}
	w, h, m := float32(372), float32(512), float32(12)

	// Bottom taskbar.
	x, y, dy := ComputeAnchorRect(wa, 1700, 1038, w, h, m)
	if x != 1514 || y != 516 || dy != 10 {
		t.Fatalf("bottom = (%d, %d, %v), want (1514, 516, 10)", x, y, dy)
	}
	// Bottom corner clamping.
	x, _, _ = ComputeAnchorRect(wa, 1918, 1038, w, h, m)
	if x != int32(wa.W-w-m) {
		t.Fatalf("bottom right clamp x=%d, want %v", x, wa.W-w-m)
	}
	// Top taskbar.
	_, y, dy = ComputeAnchorRect(wa, 1500, 2, w, h, m)
	if y != 12 || dy != -10 {
		t.Fatalf("top = (y=%d, dy=%v), want (12, -10)", y, dy)
	}
	// Left taskbar.
	x, _, dy = ComputeAnchorRect(wa, 2, 900, w, h, m)
	if x != 12 || dy != 10 {
		t.Fatalf("left = (x=%d, dy=%v), want (12, 10)", x, dy)
	}
	// Right taskbar.
	x, y, dy = ComputeAnchorRect(wa, 1918, 900, w, h, m)
	if x != int32(wa.W-w-m) || y != int32(wa.H-h-m) || dy != 10 {
		t.Fatalf("right = (%d, %d, %v)", x, y, dy)
	}
	// Negative coordinates on secondary monitor left of primary.
	negWA := Rect{-1920, -200, 1920, 1040}
	x, y, _ = ComputeAnchorRect(negWA, -1900, 835, w, h, m)
	if float32(x) < negWA.X+m || float32(x)+w > negWA.X+negWA.W-m {
		t.Fatalf("negative monitor X clamp failed: x=%d", x)
	}
	if math.Abs(float64(y)-(float64(negWA.Y+negWA.H-h-m))) > 1 {
		t.Fatalf("negative monitor Y mismatch: y=%d", y)
	}
	// Oversized window fallback clamps to workArea start.
	x, y, _ = ComputeAnchorRect(Rect{10, 20, 200, 200}, 100, 100, 372, 512, 12)
	if x != 10 || y != 20 {
		t.Fatalf("oversized fallback = (%d, %d), want (10, 20)", x, y)
	}
}
