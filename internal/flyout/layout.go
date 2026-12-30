package flyout

import "math"

// Point represents a 2D logical coordinate.
type Point struct {
	X, Y float32
}

// CubicSegment represents a cubic Bezier segment from P0 to P1.
type CubicSegment struct {
	P0, C1, C2, P1 Point
}

// Rect represents a rectangle in logical pixels.
type Rect struct {
	X, Y, W, H float32
}

// Contains reports whether (x, y) lies inside the rectangle [X, X+W) x [Y, Y+H).
func (r Rect) Contains(x, y float32) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// Scale multiplies all rectangle coordinates by s.
func (r Rect) Scale(s float64) Rect {
	sf := float32(s)
	return Rect{X: r.X * sf, Y: r.Y * sf, W: r.W * sf, H: r.H * sf}
}

// Inset shrinks the rectangle symmetrically by dx horizontally and dy vertically.
func (r Rect) Inset(dx, dy float32) Rect {
	w := r.W - 2*dx
	h := r.H - 2*dy
	if w < 0 {
		w = 0
	}
	if h < 0 {
		h = 0
	}
	return Rect{X: r.X + dx, Y: r.Y + dy, W: w, H: h}
}

// HitTarget pairs an interactive ControlID with its hit and visual bounds.
type HitTarget struct {
	ID          ControlID
	Rect        Rect
	VisualRect  Rect
	ServerIndex int
}

// ServerRowLayout holds column bounds for a single Servers tracklist row.
type ServerRowLayout struct {
	Index      int
	Server     ServerItem
	Hit        Rect
	Visual     Rect
	ColIndex   Rect
	ColInfo    Rect
	ColDomains Rect
	ColPing    Rect
}

// Layout holds all computed logical rectangles for one flyout frame.
type Layout struct {
	Window       Rect
	Header       Rect
	StatusEmblem Rect
	BrandTitle   Rect
	VersionPill  Rect
	VersionHit   Rect
	LangPill     Rect
	LangHit      Rect
	CloseBtn     Rect
	CloseHit     Rect

	TabBar           Rect
	TabRects         [3]Rect
	TabIndicatorRect Rect
	TabIndicatorX    float32
	TabIndicatorW    float32

	HeroCard          Rect
	SparklineBox      Rect
	PendingCard       Rect
	PendingApplyBtn   Rect
	PrimaryCTA        Rect
	QuickCheckBtn     Rect
	QuickCheckHit     Rect
	RestartSpotifyBtn Rect
	RestartSpotifyHit Rect
	ActivityCard      Rect
	ActivityOpenLog   Rect
	ActivityRows      [3]Rect
	ActivityRowCount  int

	ServersHeader    Rect
	ServersViewport  Rect
	ServersRows      []ServerRowLayout
	ScrollbarTrack   Rect
	ScrollbarThumb   Rect
	ScrollbarVisible bool
	MaxScrollY       float32
	ServersEmptyCTA  Rect

	TogglesCard     Rect
	ToggleRows      [SettingsToggleCount]Rect
	ToggleSwitches  [SettingsToggleCount]Rect
	SystemCard      Rect
	RemoveHostsBtn  Rect
	RestoreHostsBtn Rect
	ElevateBtn      Rect
	UtilFolderBtn   Rect
	UtilLogBtn      Rect
	UtilUpdateBtn   Rect
	UtilQuitBtn     Rect

	Hits []HitTarget
}

// ComputeLayout builds the exact 372x512 logical geometry for the given state.
func ComputeLayout(snap Snapshot, tab Tab, scrollY float32) Layout {
	var l Layout
	layoutChrome(&l, tab)
	switch tab {
	case TabOverview:
		layoutOverview(&l, snap)
	case TabServers:
		layoutServers(&l, snap, scrollY)
	case TabSettings:
		layoutSettings(&l, snap)
	}
	return l
}

func layoutChrome(l *Layout, tab Tab) {
	l.Window = Rect{0, 0, LogicalWidth, LogicalHeight}
	l.Header = Rect{0, 0, LogicalWidth, HeaderHeight}
	l.StatusEmblem = Rect{16, 14, 28, 28}
	l.BrandTitle = Rect{52, 19, 166, 18}

	l.VersionPill = Rect{226, 16, 50, 24}
	l.VersionHit = Rect{224, 10, 54, 36}
	l.LangPill = Rect{284, 16, 36, 24}
	l.LangHit = Rect{282, 10, 40, 36}
	l.CloseBtn = Rect{328, 14, 28, 28}
	l.CloseHit = Rect{324, 10, 36, 36}

	l.TabBar = Rect{0, HeaderHeight, LogicalWidth, TabBarHeight}
	l.TabRects[0] = Rect{16, HeaderHeight, 113, TabBarHeight}
	l.TabRects[1] = Rect{129, HeaderHeight, 114, TabBarHeight}
	l.TabRects[2] = Rect{243, HeaderHeight, 113, TabBarHeight}

	activeIdx := int(tab)
	if activeIdx < 0 || activeIdx > 2 {
		activeIdx = 0
	}
	activeRect := l.TabRects[activeIdx]
	indW := float32(68)
	if indW < TabIndicatorMinW {
		indW = TabIndicatorMinW
	}
	indX := activeRect.X + (activeRect.W-indW)/2
	l.TabIndicatorX = indX
	l.TabIndicatorW = indW
	l.TabIndicatorRect = Rect{indX, PersistentChromeHeight - TabIndicatorHeight, indW, TabIndicatorHeight}

	l.Hits = append(l.Hits,
		HitTarget{ID: ControlVersionPill, Rect: l.VersionHit, VisualRect: l.VersionPill, ServerIndex: -1},
		HitTarget{ID: ControlLangPill, Rect: l.LangHit, VisualRect: l.LangPill, ServerIndex: -1},
		HitTarget{ID: ControlClose, Rect: l.CloseHit, VisualRect: l.CloseBtn, ServerIndex: -1},
		HitTarget{ID: ControlTabOverview, Rect: l.TabRects[0], VisualRect: l.TabRects[0], ServerIndex: -1},
		HitTarget{ID: ControlTabServers, Rect: l.TabRects[1], VisualRect: l.TabRects[1], ServerIndex: -1},
		HitTarget{ID: ControlTabSettings, Rect: l.TabRects[2], VisualRect: l.TabRects[2], ServerIndex: -1},
	)
}

func layoutOverview(l *Layout, snap Snapshot) {
	if snap.HasPending {
		l.HeroCard = Rect{OuterMargin, 108, ContentWidth, 116}
		l.SparklineBox = Rect{32, 188, 308, 24}
		l.PendingCard = Rect{OuterMargin, 232, ContentWidth, 60}
		l.PendingApplyBtn = Rect{240, 246, 104, 32}
		l.PrimaryCTA = Rect{OuterMargin, 300, ContentWidth, 42}
		l.QuickCheckBtn = Rect{OuterMargin, 350, 166, 36}
		l.QuickCheckHit = Rect{OuterMargin, 348, 166, 40}
		l.RestartSpotifyBtn = Rect{190, 350, 166, 36}
		l.RestartSpotifyHit = Rect{190, 348, 166, 40}
		l.ActivityCard = Rect{OuterMargin, 394, ContentWidth, 102}
		l.ActivityOpenLog = Rect{280, 398, 68, 24}
		l.ActivityRowCount = 2
		l.ActivityRows[0] = Rect{28, 426, 316, 32}
		l.ActivityRows[1] = Rect{28, 458, 316, 32}
		l.Hits = append(l.Hits, HitTarget{ID: ControlPendingApply, Rect: l.PendingApplyBtn, VisualRect: l.PendingApplyBtn, ServerIndex: -1})
	} else {
		l.HeroCard = Rect{OuterMargin, 108, ContentWidth, 144}
		l.SparklineBox = Rect{32, 196, 308, 40}
		l.PrimaryCTA = Rect{OuterMargin, 264, ContentWidth, 42}
		l.QuickCheckBtn = Rect{OuterMargin, 314, 166, 36}
		l.QuickCheckHit = Rect{OuterMargin, 312, 166, 40}
		l.RestartSpotifyBtn = Rect{190, 314, 166, 36}
		l.RestartSpotifyHit = Rect{190, 312, 166, 40}
		l.ActivityCard = Rect{OuterMargin, 362, ContentWidth, 134}
		l.ActivityOpenLog = Rect{280, 366, 68, 24}
		l.ActivityRowCount = 3
		l.ActivityRows[0] = Rect{28, 394, 316, 32}
		l.ActivityRows[1] = Rect{28, 426, 316, 32}
		l.ActivityRows[2] = Rect{28, 458, 316, 32}
	}
	l.Hits = append(l.Hits,
		HitTarget{ID: ControlPrimaryCTA, Rect: l.PrimaryCTA, VisualRect: l.PrimaryCTA, ServerIndex: -1},
		HitTarget{ID: ControlQuickCheck, Rect: l.QuickCheckHit, VisualRect: l.QuickCheckBtn, ServerIndex: -1},
		HitTarget{ID: ControlRestartSpotify, Rect: l.RestartSpotifyHit, VisualRect: l.RestartSpotifyBtn, ServerIndex: -1},
		HitTarget{ID: ControlOpenLog, Rect: l.ActivityOpenLog, VisualRect: l.ActivityOpenLog, ServerIndex: -1},
	)
}

func layoutServers(l *Layout, snap Snapshot, scrollY float32) {
	l.ServersHeader = Rect{OuterMargin, PersistentChromeHeight, ContentWidth, ServerHeaderHeight}
	l.ServersViewport = Rect{OuterMargin, ServerListTop, ContentWidth, ServerListHeight}
	l.ScrollbarTrack = Rect{ScrollbarX, ServerListTop, ScrollbarWidth, ServerListHeight}

	working := WorkingServers(snap)
	if len(working) == 0 {
		l.ServersEmptyCTA = Rect{96, 340, 180, 38}
		l.Hits = append(l.Hits, HitTarget{ID: ControlServersEmptyCTA, Rect: l.ServersEmptyCTA, VisualRect: l.ServersEmptyCTA, ServerIndex: -1})
		return
	}

	totalH := float32(len(working)) * ServerRowHeight
	if totalH > ServerListHeight {
		l.MaxScrollY = totalH - ServerListHeight
	}
	if scrollY < 0 {
		scrollY = 0
	} else if scrollY > l.MaxScrollY {
		scrollY = l.MaxScrollY
	}

	if len(working) > ServerMaxNoScroll {
		computeScrollbar(l, totalH, scrollY)
	}

	l.ServersRows = make([]ServerRowLayout, 0, len(working))
	for i, srv := range working {
		ry := ServerListTop + float32(i)*ServerRowHeight - scrollY
		row := buildServerRow(i, srv, ry)
		l.ServersRows = append(l.ServersRows, row)
		if ry+ServerRowPillHeight <= ServerListTop || ry >= ServerListBottom {
			continue
		}
		l.Hits = append(l.Hits, HitTarget{
			ID:          ControlServerRowBase + ControlID(i),
			Rect:        clipVertical(row.Visual, ServerListTop, ServerListBottom),
			VisualRect:  row.Visual,
			ServerIndex: i,
		})
	}
}

func buildServerRow(idx int, srv ServerItem, ry float32) ServerRowLayout {
	vis := Rect{OuterMargin, ry, ContentWidth, ServerRowPillHeight}
	return ServerRowLayout{
		Index:      idx,
		Server:     srv,
		Hit:        vis,
		Visual:     vis,
		ColIndex:   Rect{16, ry, 36, ServerRowPillHeight},
		ColInfo:    Rect{52, ry, 172, ServerRowPillHeight},
		ColDomains: Rect{224, ry, 56, ServerRowPillHeight},
		ColPing:    Rect{280, ry, 66, ServerRowPillHeight},
	}
}

func computeScrollbar(l *Layout, totalH, scrollY float32) {
	l.ScrollbarVisible = true
	thumbH := ServerListHeight * (ServerListHeight / totalH)
	if thumbH < ScrollbarMinThumb {
		thumbH = ScrollbarMinThumb
	}
	ratio := float32(0)
	if l.MaxScrollY > 0 {
		ratio = scrollY / l.MaxScrollY
	}
	thumbY := ServerListTop + ratio*(ServerListHeight-thumbH)
	l.ScrollbarThumb = Rect{ScrollbarX, thumbY, ScrollbarWidth, thumbH}
}

func clipVertical(r Rect, top, bottom float32) Rect {
	y0 := r.Y
	y1 := r.Y + r.H
	if y0 < top {
		y0 = top
	}
	if y1 > bottom {
		y1 = bottom
	}
	return Rect{X: r.X, Y: y0, W: r.W, H: y1 - y0}
}

func layoutSettings(l *Layout, snap Snapshot) {
	l.TogglesCard = Rect{OuterMargin, 108, ContentWidth, 208}
	toggleIDs := [SettingsToggleCount]ControlID{
		ControlToggleWatchdog, ControlTogglePause, ControlToggleAutoRestart,
		ControlToggleNotifications, ControlToggleAutostart,
	}
	for i := 0; i < SettingsToggleCount; i++ {
		ry := 108 + SettingsCardPadV + float32(i)*SettingsRowHeight
		rowRect := Rect{OuterMargin + 4, ry, ContentWidth - 8, SettingsRowHeight}
		swRect := Rect{304, ry + (SettingsRowHeight-SwitchHeight)/2, SwitchWidth, SwitchHeight}
		l.ToggleRows[i] = rowRect
		l.ToggleSwitches[i] = swRect
		l.Hits = append(l.Hits, HitTarget{ID: toggleIDs[i], Rect: rowRect, VisualRect: rowRect, ServerIndex: -1})
	}

	l.SystemCard = Rect{OuterMargin, 328, ContentWidth, 116}
	l.RemoveHostsBtn = Rect{28, 362, 154, 34}
	l.RestoreHostsBtn = Rect{190, 362, 154, 34}
	l.ElevateBtn = Rect{28, 402, 316, 34}
	l.Hits = append(l.Hits,
		HitTarget{ID: ControlRemoveHosts, Rect: l.RemoveHostsBtn, VisualRect: l.RemoveHostsBtn, ServerIndex: -1},
		HitTarget{ID: ControlRestoreHosts, Rect: l.RestoreHostsBtn, VisualRect: l.RestoreHostsBtn, ServerIndex: -1},
	)
	if !snap.IsAdmin {
		l.Hits = append(l.Hits, HitTarget{ID: ControlElevate, Rect: l.ElevateBtn, VisualRect: l.ElevateBtn, ServerIndex: -1})
	}

	l.UtilFolderBtn = Rect{16, 456, 80, 40}
	l.UtilLogBtn = Rect{102, 456, 76, 40}
	l.UtilUpdateBtn = Rect{184, 456, 94, 40}
	l.UtilQuitBtn = Rect{284, 456, 72, 40}
	l.Hits = append(l.Hits,
		HitTarget{ID: ControlUtilFolder, Rect: l.UtilFolderBtn, VisualRect: l.UtilFolderBtn, ServerIndex: -1},
		HitTarget{ID: ControlUtilLog, Rect: l.UtilLogBtn, VisualRect: l.UtilLogBtn, ServerIndex: -1},
		HitTarget{ID: ControlUtilUpdate, Rect: l.UtilUpdateBtn, VisualRect: l.UtilUpdateBtn, ServerIndex: -1},
		HitTarget{ID: ControlUtilQuit, Rect: l.UtilQuitBtn, VisualRect: l.UtilQuitBtn, ServerIndex: -1},
	)
}

// HitTest returns the interactive target containing logical point (x, y).
func (l Layout) HitTest(x, y float32) (HitTarget, bool) {
	for i := len(l.Hits) - 1; i >= 0; i-- {
		ht := l.Hits[i]
		if ht.Rect.Contains(x, y) {
			return ht, true
		}
	}
	return HitTarget{ServerIndex: -1}, false
}

// SparklinePoints maps the last <=maxSamples positive samples into box with 2px Y inset.
func SparklinePoints(samples []int, box Rect, maxSamples int) []Point {
	if maxSamples <= 0 {
		maxSamples = MaxSparklineSamples
	}
	pos := make([]int, 0, len(samples))
	for _, v := range samples {
		if v > 0 {
			pos = append(pos, v)
		}
	}
	if len(pos) == 0 {
		return nil
	}
	if len(pos) > maxSamples {
		pos = pos[len(pos)-maxSamples:]
	}
	padY := float32(2)
	if box.H <= 4 {
		padY = 0
	}
	inner := box.Inset(0, padY)
	if len(pos) == 1 {
		return []Point{{X: inner.X + inner.W/2, Y: inner.Y + inner.H/2}}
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
	pts := make([]Point, len(pos))
	denom := float32(len(pos) - 1)
	for i, v := range pos {
		x := inner.X + (float32(i)/denom)*inner.W
		var y float32
		if span == 0 {
			y = inner.Y + inner.H/2
		} else {
			norm := float32(v-minV) / span
			y = inner.Y + inner.H - norm*inner.H
		}
		pts[i] = Point{X: x, Y: y}
	}
	return pts
}

// CatmullRomToCubic converts polyline points into smooth cubic Bezier segments.
func CatmullRomToCubic(pts []Point) []CubicSegment {
	n := len(pts)
	if n < 2 {
		return nil
	}
	segs := make([]CubicSegment, 0, n-1)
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
		segs = append(segs, CubicSegment{P0: p1, C1: c1, C2: c2, P1: p2})
	}
	return segs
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

	minEdge := minFloat4(dBottom, dTop, dLeft, dRight)
	switch {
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

func minFloat4(a, b, c, d float32) float32 {
	m := a
	if b < m {
		m = b
	}
	if c < m {
		m = c
	}
	if d < m {
		m = d
	}
	return m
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
