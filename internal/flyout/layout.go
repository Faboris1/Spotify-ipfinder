package flyout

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

// HitTarget pairs an interactive ControlID with its hit bounds.
type HitTarget struct {
	ID   ControlID
	Rect Rect
}

// ServerRowLayout holds column bounds for a single Servers tracklist row.
type ServerRowLayout struct {
	Index      int
	Server     ServerItem
	Visual     Rect
	ColIndex   Rect
	ColInfo    Rect
	ColDomains Rect
	ColPing    Rect
}

// Layout holds all computed logical rectangles for one flyout frame.
type Layout struct {
	Window       Rect
	StatusEmblem Rect
	BrandTitle   Rect
	VersionPill  Rect
	LangPill     Rect
	CloseBtn     Rect

	TabRects      [3]Rect
	TabIndicatorX float32
	TabIndicatorW float32

	HeroCard          Rect
	SparklineBox      Rect
	UpdateCard        Rect
	UpdateApplyBtn    Rect
	PendingCard       Rect
	PendingApplyBtn   Rect
	PrimaryCTA        Rect
	QuickCheckBtn     Rect
	RestartSpotifyBtn Rect
	ActivityCard      Rect
	ActivityOpenLog   Rect
	ActivityRows      [3]Rect
	ActivityRowCount  int

	ServersHeader    Rect
	ServersRescanBtn Rect
	ServersRescanHit Rect
	ServersViewport  Rect
	ServersRows      []ServerRowLayout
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
	UtilDock        Rect
	UtilFolderBtn   Rect
	UtilLogBtn      Rect
	UtilUpdateBtn   Rect
	UtilQuitBtn     Rect

	Hits []HitTarget
}

// ComputeLayout builds the exact 400x548 logical geometry for the given state.
func ComputeLayout(snap Snapshot, tab Tab, scrollY float32) Layout {
	var l Layout
	computeLayoutInto(&l, snap, tab, scrollY)
	return l
}

func computeLayoutInto(dst *Layout, snap Snapshot, tab Tab, scrollY float32) {
	hits := dst.Hits[:0]
	if cap(hits) < 20 {
		hits = make([]HitTarget, 0, 20)
	}
	rows := dst.ServersRows[:0]
	*dst = Layout{Hits: hits, ServersRows: rows}
	layoutChrome(dst, tab)
	switch tab {
	case TabOverview:
		layoutOverview(dst, snap)
	case TabServers:
		layoutServers(dst, snap, scrollY)
	case TabSettings:
		layoutSettings(dst, snap)
	}
}

func layoutChrome(l *Layout, tab Tab) {
	l.Window = Rect{0, 0, LogicalWidth, LogicalHeight}
	l.StatusEmblem = Rect{16, 14, 28, 28}
	l.BrandTitle = Rect{52, 14, 190, 28}

	l.VersionPill = Rect{248, 16, 52, 24}
	versionHit := Rect{246, 10, 56, 36}
	l.LangPill = Rect{308, 16, 38, 24}
	langHit := Rect{306, 10, 42, 36}
	l.CloseBtn = Rect{356, 14, 28, 28}
	closeHit := Rect{352, 10, 36, 36}

	l.TabRects[0] = Rect{16, HeaderHeight, 123, TabBarHeight}
	l.TabRects[1] = Rect{139, HeaderHeight, 122, TabBarHeight}
	l.TabRects[2] = Rect{261, HeaderHeight, 123, TabBarHeight}

	activeIdx := int(tab)
	if activeIdx < 0 || activeIdx > 2 {
		activeIdx = 0
	}
	activeRect := l.TabRects[activeIdx]
	const indW = float32(68)
	l.TabIndicatorX = activeRect.X + (activeRect.W-indW)/2
	l.TabIndicatorW = indW

	l.Hits = append(l.Hits,
		HitTarget{ID: ControlVersionPill, Rect: versionHit},
		HitTarget{ID: ControlLangPill, Rect: langHit},
		HitTarget{ID: ControlClose, Rect: closeHit},
		HitTarget{ID: ControlTabOverview, Rect: l.TabRects[0]},
		HitTarget{ID: ControlTabServers, Rect: l.TabRects[1]},
		HitTarget{ID: ControlTabSettings, Rect: l.TabRects[2]},
	)
}

func layoutOverview(l *Layout, snap Snapshot) {
	hasUpdate := HasUpdateBanner(snap)
	var quickHit, restartHit Rect
	switch {
	case hasUpdate && snap.HasPending:
		quickHit, restartHit = layoutOverviewBothBanners(l)
	case hasUpdate:
		quickHit, restartHit = layoutOverviewSingleBanner(l, true)
	case snap.HasPending:
		quickHit, restartHit = layoutOverviewSingleBanner(l, false)
	default:
		quickHit, restartHit = layoutOverviewNormal(l)
	}
	l.Hits = append(l.Hits,
		HitTarget{ID: ControlPrimaryCTA, Rect: l.PrimaryCTA},
		HitTarget{ID: ControlQuickCheck, Rect: quickHit},
		HitTarget{ID: ControlRestartSpotify, Rect: restartHit},
		HitTarget{ID: ControlOpenLog, Rect: l.ActivityOpenLog},
	)
}

func layoutOverviewNormal(l *Layout) (quickHit, restartHit Rect) {
	l.HeroCard = Rect{OuterMargin, 108, ContentWidth, 150}
	l.SparklineBox = Rect{32, 202, 336, 44}
	l.PrimaryCTA = Rect{OuterMargin, 270, ContentWidth, 42}
	l.QuickCheckBtn = Rect{OuterMargin, 322, 180, 36}
	quickHit = Rect{OuterMargin, 320, 180, 40}
	l.RestartSpotifyBtn = Rect{204, 322, 180, 36}
	restartHit = Rect{204, 320, 180, 40}
	l.ActivityCard = Rect{OuterMargin, 370, ContentWidth, 162}
	l.ActivityOpenLog = Rect{296, 374, 76, 24}
	l.ActivityRowCount = 3
	l.ActivityRows[0] = Rect{28, 406, 344, 36}
	l.ActivityRows[1] = Rect{28, 444, 344, 36}
	l.ActivityRows[2] = Rect{28, 482, 344, 36}
	return quickHit, restartHit
}

func layoutOverviewSingleBanner(l *Layout, isUpdate bool) (quickHit, restartHit Rect) {
	l.HeroCard = Rect{OuterMargin, 106, ContentWidth, 126}
	l.SparklineBox = Rect{32, 194, 336, 28}
	if isUpdate {
		l.UpdateCard = Rect{OuterMargin, 240, ContentWidth, 56}
		l.UpdateApplyBtn = Rect{238, 252, 134, 32}
		l.Hits = append(l.Hits, HitTarget{ID: ControlUpdateApply, Rect: l.UpdateApplyBtn})
	} else {
		l.PendingCard = Rect{OuterMargin, 240, ContentWidth, 56}
		l.PendingApplyBtn = Rect{260, 252, 112, 32}
		l.Hits = append(l.Hits, HitTarget{ID: ControlPendingApply, Rect: l.PendingApplyBtn})
	}
	l.PrimaryCTA = Rect{OuterMargin, 304, ContentWidth, 42}
	l.QuickCheckBtn = Rect{OuterMargin, 354, 180, 36}
	quickHit = Rect{OuterMargin, 352, 180, 40}
	l.RestartSpotifyBtn = Rect{204, 354, 180, 36}
	restartHit = Rect{204, 352, 180, 40}
	l.ActivityCard = Rect{OuterMargin, 398, ContentWidth, 134}
	l.ActivityOpenLog = Rect{296, 402, 76, 24}
	l.ActivityRowCount = 2
	l.ActivityRows[0] = Rect{28, 436, 344, 38}
	l.ActivityRows[1] = Rect{28, 478, 344, 38}
	return quickHit, restartHit
}

func layoutOverviewBothBanners(l *Layout) (quickHit, restartHit Rect) {
	l.HeroCard = Rect{OuterMargin, 104, ContentWidth, 112}
	l.SparklineBox = Rect{32, 188, 336, 18}
	l.UpdateCard = Rect{OuterMargin, 222, ContentWidth, 50}
	l.UpdateApplyBtn = Rect{238, 231, 134, 32}
	l.PendingCard = Rect{OuterMargin, 278, ContentWidth, 52}
	l.PendingApplyBtn = Rect{260, 288, 112, 32}
	l.PrimaryCTA = Rect{OuterMargin, 336, ContentWidth, 40}
	l.QuickCheckBtn = Rect{OuterMargin, 382, 180, 34}
	quickHit = Rect{OuterMargin, 381, 180, 36}
	l.RestartSpotifyBtn = Rect{204, 382, 180, 34}
	restartHit = Rect{204, 381, 180, 36}
	l.ActivityCard = Rect{OuterMargin, 422, ContentWidth, 110}
	l.ActivityOpenLog = Rect{296, 426, 76, 24}
	l.ActivityRowCount = 2
	l.ActivityRows[0] = Rect{28, 456, 344, 30}
	l.ActivityRows[1] = Rect{28, 490, 344, 30}
	l.Hits = append(l.Hits,
		HitTarget{ID: ControlUpdateApply, Rect: l.UpdateApplyBtn},
		HitTarget{ID: ControlPendingApply, Rect: l.PendingApplyBtn},
	)
	return quickHit, restartHit
}

func layoutServers(l *Layout, snap Snapshot, scrollY float32) {
	l.ServersHeader = Rect{OuterMargin, PersistentChromeHeight, ContentWidth, ServerHeaderHeight}
	l.ServersViewport = Rect{OuterMargin, ServerListTop, ContentWidth, ServerListHeight}

	workingCount := countWorkingServers(snap)
	if workingCount == 0 {
		l.ServersEmptyCTA = Rect{106, 356, 188, 38}
		l.Hits = append(l.Hits, HitTarget{ID: ControlServersEmptyCTA, Rect: l.ServersEmptyCTA})
		return
	}

	l.ServersRescanBtn = Rect{366, 102, 24, 24}
	l.ServersRescanHit = Rect{362, 98, 32, 32}
	l.Hits = append(l.Hits, HitTarget{ID: ControlServersRescan, Rect: l.ServersRescanHit})

	totalH := float32(workingCount) * ServerRowHeight
	if totalH > ServerListHeight {
		l.MaxScrollY = totalH - ServerListHeight
	}
	if scrollY < 0 {
		scrollY = 0
	} else if scrollY > l.MaxScrollY {
		scrollY = l.MaxScrollY
	}
	if workingCount > ServerMaxNoScroll {
		computeScrollbar(l, totalH, scrollY)
	}
	appendVisibleServerRows(l, snap.Servers, workingCount, scrollY)
}

func appendVisibleServerRows(l *Layout, servers []ServerItem, workingCount int, scrollY float32) {
	if cap(l.ServersRows) < workingCount {
		l.ServersRows = make([]ServerRowLayout, 0, workingCount)
	}
	idx := 0
	for _, srv := range servers {
		if !srv.Working {
			continue
		}
		ry := ServerListTop + float32(idx)*ServerRowHeight - scrollY
		row := buildServerRow(idx, srv, ry)
		l.ServersRows = append(l.ServersRows, row)
		if ry+ServerRowPillHeight > ServerListTop && ry < ServerListBottom {
			if clipped := clipVertical(row.Visual, ServerListTop, ServerListBottom); clipped.H >= 24 {
				l.Hits = append(l.Hits, HitTarget{
					ID:   ControlServerRowBase + ControlID(idx),
					Rect: clipped,
				})
			}
		}
		idx++
	}
}

func buildServerRow(idx int, srv ServerItem, ry float32) ServerRowLayout {
	vis := Rect{OuterMargin, ry, ContentWidth, ServerRowPillHeight}
	return ServerRowLayout{
		Index:      idx,
		Server:     srv,
		Visual:     vis,
		ColIndex:   Rect{16, ry, 36, ServerRowPillHeight},
		ColInfo:    Rect{52, ry, 200, ServerRowPillHeight},
		ColDomains: Rect{252, ry, 58, ServerRowPillHeight},
		ColPing:    Rect{310, ry, 74, ServerRowPillHeight},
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

var settingsToggleIDs = [SettingsToggleCount]ControlID{
	ControlToggleWatchdog, ControlTogglePause, ControlToggleAutoRestart,
	ControlToggleNotifications, ControlToggleAutostart, ControlToggleAutoUpdate,
}

func layoutSettings(l *Layout, snap Snapshot) {
	l.TogglesCard = Rect{OuterMargin, 106, ContentWidth, 236}
	for i := 0; i < SettingsToggleCount; i++ {
		ry := 106 + SettingsCardPadV + float32(i)*SettingsRowHeight
		rowRect := Rect{OuterMargin + 4, ry, ContentWidth - 8, SettingsRowHeight}
		swRect := Rect{332, ry + (SettingsRowHeight-SwitchHeight)/2, SwitchWidth, SwitchHeight}
		l.ToggleRows[i] = rowRect
		l.ToggleSwitches[i] = swRect
		l.Hits = append(l.Hits, HitTarget{ID: settingsToggleIDs[i], Rect: rowRect})
	}
	layoutSettingsSystem(l, snap)
	layoutSettingsUtil(l)
}

func layoutSettingsSystem(l *Layout, snap Snapshot) {
	l.SystemCard = Rect{OuterMargin, SystemCardY, ContentWidth, SystemCardH}
	rightEdge := l.SystemCard.X + l.SystemCard.W - 16
	row1Y := SystemCardY + SettingsCardPadV
	chip1Y := row1Y + (SystemRowHeight-SystemChipHeight)/2
	l.RestoreHostsBtn = Rect{rightEdge - SystemRestoreChipW, chip1Y, SystemRestoreChipW, SystemChipHeight}
	l.RemoveHostsBtn = Rect{l.RestoreHostsBtn.X - SystemChipGap - SystemRemoveChipW, chip1Y, SystemRemoveChipW, SystemChipHeight}
	row2Y := row1Y + SystemRowHeight
	chip2Y := row2Y + (SystemRowHeight-SystemChipHeight)/2
	l.ElevateBtn = Rect{rightEdge - SystemElevChipW, chip2Y, SystemElevChipW, SystemChipHeight}
	l.Hits = append(l.Hits,
		HitTarget{ID: ControlRemoveHosts, Rect: l.RemoveHostsBtn},
		HitTarget{ID: ControlRestoreHosts, Rect: l.RestoreHostsBtn},
	)
	if !snap.IsAdmin {
		l.Hits = append(l.Hits, HitTarget{ID: ControlElevate, Rect: l.ElevateBtn})
	}
}

func layoutSettingsUtil(l *Layout) {
	l.UtilDock = Rect{OuterMargin, UtilBarY, UtilFolderW + UtilLogW + UtilUpdateW, UtilBarHeight}
	l.UtilFolderBtn = Rect{OuterMargin, UtilBarY, UtilFolderW, UtilBarHeight}
	l.UtilLogBtn = Rect{l.UtilFolderBtn.X + UtilFolderW, UtilBarY, UtilLogW, UtilBarHeight}
	l.UtilUpdateBtn = Rect{l.UtilLogBtn.X + UtilLogW, UtilBarY, UtilUpdateW, UtilBarHeight}
	l.UtilQuitBtn = Rect{l.UtilDock.X + l.UtilDock.W + UtilDockGap, UtilBarY, UtilQuitW, UtilBarHeight}
	l.Hits = append(l.Hits,
		HitTarget{ID: ControlUtilFolder, Rect: l.UtilFolderBtn},
		HitTarget{ID: ControlUtilLog, Rect: l.UtilLogBtn},
		HitTarget{ID: ControlUtilUpdate, Rect: l.UtilUpdateBtn},
		HitTarget{ID: ControlUtilQuit, Rect: l.UtilQuitBtn},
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
	return HitTarget{}, false
}
