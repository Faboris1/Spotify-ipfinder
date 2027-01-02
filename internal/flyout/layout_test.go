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
		t.Fatalf("%s: window size = %vx%v, want 400x548", name, l.Window.W, l.Window.H)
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
		{"overview-normal", TabOverview, Snapshot{}, 0},
		{"overview-update", TabOverview, Snapshot{LatestReleaseTag: "v2.4.0"}, 0},
		{"overview-pending", TabOverview, Snapshot{HasPending: true}, 0},
		{"overview-both", TabOverview, Snapshot{LatestReleaseTag: "v2.4.0", HasPending: true}, 0},
		{"overview-updating-state", TabOverview, Snapshot{UpdateState: "downloading"}, 0},
		{"servers-empty", TabServers, Snapshot{}, 0},
		{"servers-8", TabServers, Snapshot{Servers: makeServers(8)}, 0},
		{"servers-14-top", TabServers, Snapshot{Servers: makeServers(14)}, 0},
		{"servers-14-mid", TabServers, Snapshot{Servers: makeServers(14)}, 96},
		{"servers-14-end", TabServers, Snapshot{Servers: makeServers(14)}, 999},
		{"settings-user", TabSettings, Snapshot{IsAdmin: false}, 0},
		{"settings-admin", TabSettings, Snapshot{IsAdmin: true}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := ComputeLayout(tc.snap, tc.tab, tc.scrollY)
			assertLayoutInvariants(t, tc.name, l)
		})
	}

	// Verify exact 548px bottom anchors across ALL Overview modes (bottom pad = 16px).
	ov := ComputeLayout(Snapshot{}, TabOverview, 0)
	if ov.BrandTitle != (Rect{52, 14, 190, 28}) || ov.BrandTitle.X+ov.BrandTitle.W >= ov.VersionPill.X {
		t.Fatalf("brand title mismatch: brand=%+v version=%+v", ov.BrandTitle, ov.VersionPill)
	}
	if ov.ActivityCard.Y+ov.ActivityCard.H != 532 || ov.ActivityRowCount != 3 || ov.HeroCard.H != 150 {
		t.Fatalf("overview normal mismatch: hero=%+v activity=%+v rows=%d", ov.HeroCard, ov.ActivityCard, ov.ActivityRowCount)
	}
	ovu := ComputeLayout(Snapshot{LatestReleaseTag: "v2.4.0"}, TabOverview, 0)
	if ovu.UpdateCard.H != 56 || ovu.UpdateApplyBtn.W != 134 || ovu.ActivityCard.Y+ovu.ActivityCard.H != 532 || ovu.ActivityRowCount != 2 {
		t.Fatalf("overview update mismatch: update=%+v btn=%+v activity=%+v", ovu.UpdateCard, ovu.UpdateApplyBtn, ovu.ActivityCard)
	}
	ovp := ComputeLayout(Snapshot{HasPending: true}, TabOverview, 0)
	if ovp.PendingCard.H != 56 || ovp.PendingApplyBtn.W != 112 || ovp.ActivityCard.Y+ovp.ActivityCard.H != 532 || ovp.ActivityRowCount != 2 {
		t.Fatalf("overview pending mismatch: pending=%+v btn=%+v activity=%+v", ovp.PendingCard, ovp.PendingApplyBtn, ovp.ActivityCard)
	}
	ovb := ComputeLayout(Snapshot{LatestReleaseTag: "v2.4.0", HasPending: true}, TabOverview, 0)
	if ovb.UpdateCard.H != 50 || ovb.PendingCard.H != 52 || ovb.ActivityCard.Y+ovb.ActivityCard.H != 532 || ovb.ActivityRowCount != 2 {
		t.Fatalf("overview both mismatch: update=%+v pending=%+v activity=%+v", ovb.UpdateCard, ovb.PendingCard, ovb.ActivityCard)
	}

	// Verify Settings 6-toggle exact 548px geometry + B2 System card + Concept C dock & Quit pill.
	st := ComputeLayout(Snapshot{IsAdmin: false}, TabSettings, 0)
	if SettingsToggleCount != 6 || st.TogglesCard.H != 236 || st.SystemCard != (Rect{16, 358, 368, 120}) {
		t.Fatalf("settings mismatch: toggles=%+v system=%+v", st.TogglesCard, st.SystemCard)
	}
	if st.SystemCard.Y-(st.TogglesCard.Y+st.TogglesCard.H) != 16 || UtilBarY-(st.SystemCard.Y+st.SystemCard.H) != 16 {
		t.Fatalf("settings system card vertical gaps must be 16px: toggles=%+v system=%+v utilY=%v", st.TogglesCard, st.SystemCard, UtilBarY)
	}
	if st.RemoveHostsBtn != (Rect{156, 376, 92, 28}) || st.RestoreHostsBtn != (Rect{254, 376, 114, 28}) || st.ElevateBtn != (Rect{264, 432, 104, 28}) {
		t.Fatalf("settings B2 chip rects mismatch: remove=%+v restore=%+v elevate=%+v", st.RemoveHostsBtn, st.RestoreHostsBtn, st.ElevateBtn)
	}
	if _, ok := st.HitTest(st.ElevateBtn.X+10, st.ElevateBtn.Y+10); !ok {
		t.Fatalf("expected ControlElevate hit when !IsAdmin")
	}
	stAdmin := ComputeLayout(Snapshot{IsAdmin: true}, TabSettings, 0)
	for _, ht := range stAdmin.Hits {
		if ht.ID == ControlElevate {
			t.Fatalf("ControlElevate must NOT be in Hits when IsAdmin=true")
		}
	}
	if ht, ok := stAdmin.HitTest(stAdmin.RemoveHostsBtn.X+10, stAdmin.RemoveHostsBtn.Y+10); !ok || ht.ID != ControlRemoveHosts {
		t.Fatalf("expected ControlRemoveHosts hit when IsAdmin=true, got (%+v, %v)", ht, ok)
	}
	if ht, ok := stAdmin.HitTest(stAdmin.RestoreHostsBtn.X+10, stAdmin.RestoreHostsBtn.Y+10); !ok || ht.ID != ControlRestoreHosts {
		t.Fatalf("expected ControlRestoreHosts hit when IsAdmin=true, got (%+v, %v)", ht, ok)
	}
	wantDock := Rect{16, 494, 276, 38}
	wantFolder := Rect{16, 494, 82, 38}
	wantLog := Rect{98, 494, 92, 38}
	wantUpdate := Rect{190, 494, 102, 38}
	wantQuit := Rect{300, 494, 84, 38}
	if st.UtilDock != wantDock {
		t.Fatalf("settings UtilDock = %+v, want %+v", st.UtilDock, wantDock)
	}
	if st.UtilFolderBtn != wantFolder || st.UtilLogBtn != wantLog || st.UtilUpdateBtn != wantUpdate || st.UtilQuitBtn != wantQuit {
		t.Fatalf("settings util buttons mismatch: folder=%+v log=%+v update=%+v quit=%+v",
			st.UtilFolderBtn, st.UtilLogBtn, st.UtilUpdateBtn, st.UtilQuitBtn)
	}
	if st.UtilFolderBtn.X+st.UtilFolderBtn.W != st.UtilLogBtn.X ||
		st.UtilLogBtn.X+st.UtilLogBtn.W != st.UtilUpdateBtn.X ||
		st.UtilUpdateBtn.X+st.UtilUpdateBtn.W != st.UtilDock.X+st.UtilDock.W {
		t.Fatalf("settings dock segments must be seamlessly adjacent inside UtilDock")
	}
	if st.UtilQuitBtn.X-(st.UtilDock.X+st.UtilDock.W) != 8 {
		t.Fatalf("settings dock-to-quit gap = %v, want 8", st.UtilQuitBtn.X-(st.UtilDock.X+st.UtilDock.W))
	}
	if st.UtilDock.Y+st.UtilDock.H != 532 || st.UtilQuitBtn.Y+st.UtilQuitBtn.H != 532 || st.UtilQuitBtn.X+st.UtilQuitBtn.W != 384 {
		t.Fatalf("settings util bar edge mismatch: dock=%+v quit=%+v", st.UtilDock, st.UtilQuitBtn)
	}

	// Verify scrollbar visibility threshold (> 8 rows) and rescan button placement.
	sEmpty := ComputeLayout(Snapshot{}, TabServers, 0)
	if sEmpty.ServersRescanBtn != (Rect{}) || sEmpty.ServersRescanHit != (Rect{}) {
		t.Fatalf("empty servers must not expose rescan button: btn=%+v hit=%+v", sEmpty.ServersRescanBtn, sEmpty.ServersRescanHit)
	}
	s8 := ComputeLayout(Snapshot{Servers: makeServers(8)}, TabServers, 0)
	if s8.ScrollbarVisible || s8.MaxScrollY != 0 {
		t.Fatalf("8 rows must not show scrollbar")
	}
	if s8.ServersRescanBtn != (Rect{366, 102, 24, 24}) || s8.ServersRescanHit != (Rect{362, 98, 32, 32}) {
		t.Fatalf("rescan button geometry mismatch: btn=%+v hit=%+v", s8.ServersRescanBtn, s8.ServersRescanHit)
	}
	iconRightEdge := s8.ServersRescanBtn.X + s8.ServersRescanBtn.W/2 + 6
	if iconRightEdge != LogicalWidth-OuterMargin {
		t.Fatalf("rescan 12px icon right edge = %v, want %v (16px from right border)", iconRightEdge, LogicalWidth-OuterMargin)
	}
	if s8.ServersRescanHit.W < 24 || s8.ServersRescanHit.H < 24 {
		t.Fatalf("rescan hit target below 24x24: %+v", s8.ServersRescanHit)
	}
	if s8.ServersRescanHit.Y < PersistentChromeHeight || s8.ServersRescanHit.Y+s8.ServersRescanHit.H > ServerListTop {
		t.Fatalf("rescan hit target overlaps tab bar or viewport: %+v", s8.ServersRescanHit)
	}
	if s8.ServersRescanHit.X+s8.ServersRescanHit.W > LogicalWidth {
		t.Fatalf("rescan hit target overflows window right edge: %+v", s8.ServersRescanHit)
	}
	if ht, ok := s8.HitTest(378, 114); !ok || ht.ID != ControlServersRescan {
		t.Fatalf("expected HitTest on ControlServersRescan, got (%+v, %v)", ht, ok)
	}
	s14 := ComputeLayout(Snapshot{Servers: makeServers(14)}, TabServers, 100)
	if !s14.ScrollbarVisible || s14.MaxScrollY != 14*48-ServerListHeight {
		t.Fatalf("14 rows scrollbar mismatch: vis=%v max=%v", s14.ScrollbarVisible, s14.MaxScrollY)
	}
	// HitTest must resolve a visible server row and reject outside viewport.
	if ht, ok := s14.HitTest(100, ServerListTop+10); !ok || ht.ID < ControlServerRowBase {
		t.Fatalf("expected hit on scrolled server row, got (%+v, %v)", ht, ok)
	}
	if _, ok := s14.HitTest(1, 547); ok {
		t.Fatalf("expected miss in bottom margin")
	}
}

func TestRectHelpers(t *testing.T) {
	r := Rect{10, 20, 100, 50}
	if !r.Contains(10, 20) || r.Contains(110, 20) || r.Contains(10, 70) {
		t.Fatalf("Rect.Contains boundary mismatch")
	}
	sc := Rect{X: r.X * 1.5, Y: r.Y * 1.5, W: r.W * 1.5, H: r.H * 1.5}
	if sc.X != 15 || sc.Y != 30 || sc.W != 150 || sc.H != 75 {
		t.Fatalf("Rect scale mismatch: %+v", sc)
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
	box := Rect{32, 202, 336, 44}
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
	w, h, m := float32(400), float32(548), float32(12)

	// Bottom taskbar.
	x, y, dy := ComputeAnchorRect(wa, 1700, 1038, w, h, m)
	if x != 1500 || y != 480 || dy != 10 {
		t.Fatalf("bottom = (%d, %d, %v), want (1500, 480, 10)", x, y, dy)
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
	x, y, _ = ComputeAnchorRect(Rect{10, 20, 200, 200}, 100, 100, 400, 548, 12)
	if x != 10 || y != 20 {
		t.Fatalf("oversized fallback = (%d, %d), want (10, 20)", x, y)
	}
}
