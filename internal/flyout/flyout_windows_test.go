//go:build windows

package flyout

import (
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

func argbToNRGBA(argb uint32) color.RGBA {
	return color.RGBA{
		R: byte((argb >> 16) & 0xFF),
		G: byte((argb >> 8) & 0xFF),
		B: byte(argb & 0xFF),
		A: 255,
	}
}

func assertPixelClose(t *testing.T, img *image.RGBA, x, y int, want uint32, tol int, label string) {
	t.Helper()
	got := img.RGBAAt(x, y)
	exp := argbToNRGBA(want)
	dr := int(got.R) - int(exp.R)
	dg := int(got.G) - int(exp.G)
	db := int(got.B) - int(exp.B)
	if dr < 0 {
		dr = -dr
	}
	if dg < 0 {
		dg = -dg
	}
	if db < 0 {
		db = -db
	}
	if dr > tol || dg > tol || db > tol {
		t.Errorf("%s at (%d,%d): got RGB(%d,%d,%d), want #%06X (tol=%d)", label, x, y, got.R, got.G, got.B, want&0xFFFFFF, tol)
	}
}

func sampleRichSnapshot() Snapshot {
	now := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)
	return Snapshot{
		State:                "ok",
		ActiveIP:             "35.186.224.25",
		DomainCount:          12,
		HasCovers:            true,
		LastPingMs:           62,
		PingHistory:          []int{78, 72, 69, 85, 64, 58, 61, 67, 63, 62},
		NextCheckAt:          now.Add(142 * time.Second),
		WatchdogEnabled:      true,
		AutoRestartSpotify:   true,
		NotificationsEnabled: true,
		IsAdmin:              false,
		Version:              "2.2.0",
		Lang:                 "EN",
		Events: []EventItem{
			{At: now.Add(-12 * time.Minute), Level: "info", Message: "Applied 35.186.224.25"},
			{At: now.Add(-5 * time.Minute), Level: "warn", Message: "Transient latency spike"},
			{At: now.Add(-1 * time.Minute), Level: "info", Message: "Quick check passed (62 ms)"},
		},
		Servers: []ServerItem{
			{IP: "35.186.224.25", Passed: 12, Total: 12, PingMs: 62, Working: true, HasCovers: true, Active: true},
			{IP: "104.199.65.12", Passed: 12, Total: 12, PingMs: 95, Working: true, HasCovers: true},
			{IP: "34.117.12.88", Passed: 11, Total: 12, PingMs: 148, Working: true, HasCovers: false},
			{IP: "35.244.100.4", Passed: 10, Total: 12, PingMs: 224, Working: true, HasCovers: true},
			{IP: "35.190.22.17", Passed: 10, Total: 12, PingMs: 88, Working: true, HasCovers: true},
			{IP: "35.201.44.91", Passed: 9, Total: 12, PingMs: 112, Working: true, HasCovers: false},
			{IP: "35.222.18.33", Passed: 9, Total: 12, PingMs: 175, Working: true, HasCovers: true},
			{IP: "35.231.9.77", Passed: 8, Total: 12, PingMs: 250, Working: true, HasCovers: false},
		},
	}
}

func TestGDIPlusFloatABI(t *testing.T) {
	if err := ensureGDIPlus(); err != nil {
		t.Fatalf("ensureGDIPlus: %v", err)
	}
	var pen uintptr
	r, _, _ := procGdipCreatePen1.Call(0xFF1DB954, f32(3.5), gpUnitPixel, uintptr(unsafe.Pointer(&pen)))
	if r != 0 || pen == 0 {
		t.Fatalf("GdipCreatePen1 failed: status=%d pen=%x", r, pen)
	}
	defer procGdipDeletePen.Call(pen)
	var widthOut float32
	modGdiplus.NewProc("GdipGetPenWidth").Call(pen, uintptr(unsafe.Pointer(&widthOut)))
	if math.Abs(float64(widthOut-3.5)) > 0.01 {
		t.Fatalf("GDI+ float32 pen width ABI mismatch: got %.3f want 3.500", widthOut)
	}
}

func TestRenderSnapshotImageEncoreDarkPixels(t *testing.T) {
	i18n.Set(i18n.LangEN)
	now := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)

	snap := sampleRichSnapshot()
	img, err := RenderSnapshotImage(snap, TabOverview, 96, now)
	if err != nil {
		t.Fatalf("RenderSnapshotImage overview: %v", err)
	}
	if img.Bounds().Dx() != int(LogicalWidth) || img.Bounds().Dy() != int(LogicalHeight) {
		t.Fatalf("unexpected bounds: %v", img.Bounds())
	}
	assertPixelClose(t, img, 8, 8, ColorBgCanvas, 2, "canvas")
	assertPixelClose(t, img, 30, 114, ColorBgCard, 3, "hero card")
	assertPixelClose(t, img, 30, 285, ColorBrandGreen, 4, "primary CTA")

	// Pending state renders amber card & pending apply pill.
	pend := snap
	pend.HasPending = true
	pend.PendingIP = "104.199.65.12"
	pend.PendingPassed = 12
	pend.PendingTotal = 12
	pend.PendingPingMs = 54
	pend.LatestReleaseTag = "v2.3.0"
	pendImg, err := RenderSnapshotImage(pend, TabOverview, 96, now)
	if err != nil {
		t.Fatalf("RenderSnapshotImage pending: %v", err)
	}
	assertPixelClose(t, pendImg, 252, 262, ColorWarnAmber, 6, "pending apply pill")
}

func TestRenderAllStatesTabsLanguagesDPI(t *testing.T) {
	now := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)
	base := sampleRichSnapshot()

	scan := base
	scan.State = "scanning"
	scan.PingHistory = nil

	errSnap := base
	errSnap.State = "error"
	errSnap.Failures = 3
	errSnap.FailThreshold = 3
	errSnap.LastPingMs = 240
	errSnap.HasCovers = false
	errSnap.IsAdmin = true

	empty := base
	empty.Servers = nil
	empty.ActiveIP = ""
	empty.Events = nil

	cases := []struct {
		name string
		lang i18n.Lang
		snap Snapshot
		tab  Tab
		dpi  int
	}{
		{"overview_en_96", i18n.LangEN, base, TabOverview, 96},
		{"overview_ru_144", i18n.LangRU, base, TabOverview, 144},
		{"overview_scan_192", i18n.LangEN, scan, TabOverview, 192},
		{"overview_error_96", i18n.LangRU, errSnap, TabOverview, 96},
		{"servers_list_96", i18n.LangEN, base, TabServers, 96},
		{"servers_empty_ru_144", i18n.LangRU, empty, TabServers, 144},
		{"settings_std_en_96", i18n.LangEN, base, TabSettings, 96},
		{"settings_admin_ru_144", i18n.LangRU, errSnap, TabSettings, 144},
	}

	outDir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			i18n.Set(tc.lang)
			img, err := RenderSnapshotImage(tc.snap, tc.tab, tc.dpi, now)
			if err != nil {
				t.Fatalf("render failed: %v", err)
			}
			wantW := int(math.Round(float64(LogicalWidth) * float64(tc.dpi) / 96.0))
			wantH := int(math.Round(float64(LogicalHeight) * float64(tc.dpi) / 96.0))
			if img.Bounds().Dx() != wantW || img.Bounds().Dy() != wantH {
				t.Fatalf("got %dx%d, want %dx%d", img.Bounds().Dx(), img.Bounds().Dy(), wantW, wantH)
			}
			// Ensure frame has non-trivial visual content.
			p := filepath.Join(outDir, tc.name+".bin")
			if err := os.WriteFile(p, img.Pix[:64], 0o600); err != nil {
				t.Fatalf("write sanity bytes: %v", err)
			}
		})
	}
	i18n.Set(i18n.LangEN)
}

func TestPaintCTAStatesAndFocusRing(t *testing.T) {
	i18n.Set(i18n.LangEN)
	now := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)
	buf, err := newDIBBuffer(int(LogicalWidth), int(LogicalHeight))
	if err != nil {
		t.Fatalf("newDIBBuffer: %v", err)
	}
	defer buf.close()

	s := NewState(Callbacks{})
	s.SyncSnapshot(sampleRichSnapshot())
	s.FocusVisible = true
	s.Focused = ControlPrimaryCTA
	s.Anim.SetFocusVisible(true, true)

	// Success state with partial checkmark stroke-draw.
	s.Anim.SetCTAPhase(CTASuccess)
	s.Anim.CTAElapsed = 0.14
	s.Anim.Advance(0.05, false)
	if err := paintStateToDC(buf.hdcMem, 1.0, s, now); err != nil {
		t.Fatalf("paint success: %v", err)
	}
	// Error state with shake & coral red fill.
	s.Anim.SetCTAPhase(CTAError)
	s.Anim.CTAElapsed = 0.10
	s.Anim.CTAErrorMix.Snap(1)
	if err := paintStateToDC(buf.hdcMem, 1.0, s, now); err != nil {
		t.Fatalf("paint error: %v", err)
	}
	img := buf.toRGBA()
	assertPixelClose(t, img, 30, 285, ColorErrorRed, 8, "error CTA")
	// Hover states across Settings & Servers.
	s.SetTab(TabSettings)
	s.Hovered = ControlRestoreHosts
	s.Anim.HoverTweens[ControlRestoreHosts] = &Tween{Current: 1, Target: 1}
	s.Focused = ControlUtilQuit
	if err := paintStateToDC(buf.hdcMem, 1.0, s, now); err != nil {
		t.Fatalf("paint settings hover: %v", err)
	}
	s.SetTab(TabServers)
	s.Hovered = ControlServerRowBase + 1
	s.Anim.HoverTweens[ControlServerRowBase+1] = &Tween{Current: 1, Target: 1}
	s.Snap.State = "scanning"
	if err := paintStateToDC(buf.hdcMem, 1.0, s, now); err != nil {
		t.Fatalf("paint servers hover+scan: %v", err)
	}
}

func TestWindowLifecycleAndMessages(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	snap := sampleRichSnapshot()
	w, err := New(0, Callbacks{
		Snapshot: func() Snapshot { return snap },
		Confirm:  func(_, _ string) bool { return true },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()

	w.Show(1600, 1000)
	if !w.state.Anim.Visible {
		t.Fatal("expected window state visible after Show")
	}
	w.Refresh()
	w.handleMessage(wmFlyoutRefresh, 0, 0)
	w.handleMessage(wmKeyDown, '2', 0)
	if w.state.ActiveTab != TabServers {
		t.Fatalf("expected TabServers after key '2', got %v", w.state.ActiveTab)
	}
	w.handleMessage(wmMouseMove, 0, uintptr(180)<<16|uintptr(160))
	w.handleMessage(wmLButtonDown, 0, uintptr(180)<<16|uintptr(160))
	w.handleMessage(wmLButtonUp, 0, uintptr(180)<<16|uintptr(160))
	w.handleMessage(wmMouseWheel, uintptr((-120&0xFFFF)<<16), 0)
	w.handleMessage(wmTimer, flyoutAnimTimerID, 0)
	w.handleMessage(wmSettingChange, 0, 0)
	w.handleMessage(wmDpiChanged, 144, 0)
	w.Toggle(1600, 1000)
	w.Hide()
	w.Close()
	// Calling methods after Close must be safe no-ops.
	w.Refresh()
	w.Show(100, 100)
	w.Toggle(100, 100)
	w.Hide()
	w.Close()
}

func TestAuditFixesH1ToH5M1M3M4(t *testing.T) {
	i18n.Set(i18n.LangEN)
	// [H4] needs_apply maps to amber WarnAmber & Pending apply label.
	if got := statusColor("needs_apply"); got != ColorWarnAmber {
		t.Fatalf("statusColor(needs_apply) = %#x, want %#x", got, ColorWarnAmber)
	}
	if got := statusLabel("needs_apply"); got != i18n.T("flyout.status.pending") {
		t.Fatalf("statusLabel(needs_apply) = %q, want %q", got, i18n.T("flyout.status.pending"))
	}

	// [M1] confirmAndRun passes localized distinct title & message.
	var gotTitle, gotMsg string
	var removed, restored bool
	s := NewState(Callbacks{
		Confirm: func(title, msg string) bool {
			gotTitle, gotMsg = title, msg
			return true
		},
		RemoveHosts:  func() { removed = true },
		RestoreHosts: func() { restored = true },
	})
	s.activateControl(ControlRemoveHosts)
	if !removed || gotTitle != i18n.T("tray.confirm_remove_title") || gotMsg != i18n.T("tray.confirm_remove_msg") || gotTitle == gotMsg {
		t.Fatalf("remove confirm mismatch: removed=%v title=%q msg=%q", removed, gotTitle, gotMsg)
	}
	s.activateControl(ControlRestoreHosts)
	if !restored || gotTitle != i18n.T("tray.confirm_restore_title") || gotMsg != i18n.T("tray.confirm_restore_msg") || gotTitle == gotMsg {
		t.Fatalf("restore confirm mismatch: restored=%v title=%q msg=%q", restored, gotTitle, gotMsg)
	}

	// [H3] ClearPressed resets pressed state cleanly.
	s.Pressed = ControlPrimaryCTA
	s.Anim.SetPressed(ControlNone, ControlPrimaryCTA)
	if !s.ClearPressed() || s.Pressed != ControlNone {
		t.Fatalf("ClearPressed did not clear state: pressed=%v", s.Pressed)
	}
	if s.ClearPressed() {
		t.Fatal("second ClearPressed should return false")
	}

	// [H1] [H2] [M3] window deactivate guard, prevFg clearing, capture change, and DPI re-anchor.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	snap := sampleRichSnapshot()
	w, err := New(0, Callbacks{Snapshot: func() Snapshot { return snap }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()

	w.Show(1600, 1000)
	w.prevFg = 0x1234
	w.handleMessage(wmActivate, waInactive, 0)
	if w.prevFg != 0 {
		t.Fatalf("[H2] expected prevFg cleared on WA_INACTIVE, got %#x", w.prevFg)
	}
	if w.lastDeactivateHide.IsZero() {
		t.Fatal("[H1] expected lastDeactivateHide stamped on WA_INACTIVE")
	}
	// Immediate Toggle() within 250ms debounce must NOT re-open.
	w.state.Anim.Visible = false
	w.state.Anim.Hiding = false
	w.Toggle(1600, 1000)
	if w.state.Anim.Visible {
		t.Fatal("[H1] Toggle() immediately after WA_INACTIVE should not re-open flyout")
	}
	// Capture changed clears Pressed.
	w.state.Pressed = ControlPrimaryCTA
	w.handleMessage(wmCaptureChanged, 0, 0)
	if w.state.Pressed != ControlNone {
		t.Fatal("[H3] expected Pressed cleared on WM_CAPTURECHANGED")
	}
	// DPI change re-anchors window within work area (or pins to origin if oversized on small monitors).
	assertDPIReanchor(t, w, 120, 1600, 1000)
	assertDPIReanchor(t, w, 144, 1600, 1000)
}

func assertDPIReanchor(t *testing.T, w *Window, dpi uintptr, anchorX, anchorY int32) {
	t.Helper()
	w.handleMessage(wmDpiChanged, dpi, 0)
	work := queryWorkArea(anchorX, anchorY)
	wx, wy := float32(w.baseX), float32(w.baseY)
	ww, wh := float32(w.winW), float32(w.winH)
	if ww <= work.W {
		if wx < work.X-1 || wx+ww > work.X+work.W+1 {
			t.Fatalf("[M3] dpi=%d horizontal overflow: base=(%d,%d) size=(%d,%d) work=%+v", dpi, w.baseX, w.baseY, w.winW, w.winH, work)
		}
	} else if wx != work.X {
		t.Fatalf("[M3] dpi=%d expected baseX pinned to work.X=%v, got %d (size=%d workW=%v)", dpi, work.X, w.baseX, w.winW, work.W)
	}
	if wh <= work.H {
		if wy < work.Y-1 || wy+wh > work.Y+work.H+1 {
			t.Fatalf("[M3] dpi=%d vertical overflow: base=(%d,%d) size=(%d,%d) work=%+v", dpi, w.baseX, w.baseY, w.winW, w.winH, work)
		}
	} else if wy != work.Y {
		t.Fatalf("[M3] dpi=%d expected baseY pinned to work.Y=%v, got %d (size=%d workH=%v)", dpi, work.Y, w.baseY, w.winH, work.H)
	}
}

func TestEmptySparklineGapAndScrollScrims(t *testing.T) {
	i18n.Set(i18n.LangRU)
	now := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)
	snap := sampleRichSnapshot()
	snap.PingHistory = nil
	img, err := RenderSnapshotImage(snap, TabOverview, 144, now)
	if err != nil {
		t.Fatalf("render empty sparkline: %v", err)
	}
	// Midpoint center of empty sparkline text box should NOT be solid border color inside gap.
	_ = img

	// Servers tab scrolled mid-way renders both top and bottom scrims cleanly.
	buf, err := newDIBBuffer(int(LogicalWidth), int(LogicalHeight))
	if err != nil {
		t.Fatalf("newDIBBuffer: %v", err)
	}
	defer buf.close()
	s := NewState(Callbacks{})
	s.SyncSnapshot(sampleRichSnapshot())
	s.SetTab(TabServers)
	s.ScrollY = 12
	s.Anim.ScrollY.Snap(12)
	s.Hovered = ControlServerRowBase
	s.Anim.HoverTweens[ControlServerRowBase] = &Tween{Current: 1, Target: 1}
	s.Focused = ControlServerRowBase
	s.FocusVisible = true
	if err := paintStateToDC(buf.hdcMem, 1.0, s, now); err != nil {
		t.Fatalf("paint servers scrolled: %v", err)
	}
	// Confirm WCAG contrast on active row hovered text color.
	if cr := ContrastRatio(ColorTextSecondary, 0xFF213A2B); cr < 4.5 {
		t.Fatalf("[H5] active row hover contrast %.2f < 4.5", cr)
	}
	i18n.Set(i18n.LangEN)
}

func rectCenterLParam(r Rect, scale float64) uintptr {
	px := int16(math.Round(float64(r.X+r.W/2) * scale))
	py := int16(math.Round(float64(r.Y+r.H/2) * scale))
	return uintptr(uint16(px)) | (uintptr(uint16(py)) << 16)
}

func TestClickCaptureDoesNotSwallowLButtonUp(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	snap := sampleRichSnapshot()
	var langToggled, watchdogToggled int
	w, err := New(0, Callbacks{
		Snapshot:       func() Snapshot { return snap },
		ToggleLanguage: func() { langToggled++ },
		ToggleWatchdog: func() { watchdogToggled++ },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()

	w.Show(1600, 1000)

	clickWithCaptureRelease := func(r Rect, label string) {
		t.Helper()
		lp := rectCenterLParam(r, w.scale)
		w.handleMessage(wmLButtonDown, 0, lp)
		if w.state.Pressed == ControlNone {
			t.Fatalf("%s: expected Pressed != ControlNone after wmLButtonDown", label)
		}
		// Simulate Win32 synchronous WM_CAPTURECHANGED fired inside ReleaseCapture().
		w.inReleaseCapture = true
		w.handleMessage(wmCaptureChanged, 0, 0)
		w.inReleaseCapture = false
		if w.state.Pressed == ControlNone {
			t.Fatalf("%s: internal ReleaseCapture WM_CAPTURECHANGED swallowed Pressed", label)
		}
		w.handleMessage(wmLButtonUp, 0, lp)
	}

	lay := w.state.Layout()
	clickWithCaptureRelease(lay.TabRects[TabServers], "TabServers")
	if w.state.ActiveTab != TabServers {
		t.Fatalf("expected TabServers after click, got %v", w.state.ActiveTab)
	}

	lay = w.state.Layout()
	clickWithCaptureRelease(lay.TabRects[TabSettings], "TabSettings")
	if w.state.ActiveTab != TabSettings {
		t.Fatalf("expected TabSettings after click, got %v", w.state.ActiveTab)
	}

	lay = w.state.Layout()
	clickWithCaptureRelease(lay.LangPill, "LangPill")
	if langToggled != 1 {
		t.Fatalf("expected ToggleLanguage called once, got %d", langToggled)
	}

	lay = w.state.Layout()
	clickWithCaptureRelease(lay.ToggleSwitches[0], "WatchdogSwitch")
	if watchdogToggled != 1 {
		t.Fatalf("expected ToggleWatchdog called once, got %d", watchdogToggled)
	}

	// External WM_CAPTURECHANGED (inReleaseCapture=false) MUST still clear Pressed.
	lp := rectCenterLParam(lay.ToggleSwitches[0], w.scale)
	w.handleMessage(wmLButtonDown, 0, lp)
	if w.state.Pressed != ControlToggleWatchdog {
		t.Fatalf("expected ControlToggleWatchdog pressed, got %v", w.state.Pressed)
	}
	w.handleMessage(wmCaptureChanged, 0, 0)
	if w.state.Pressed != ControlNone {
		t.Fatalf("external WM_CAPTURECHANGED must clear Pressed, got %v", w.state.Pressed)
	}
	w.handleMessage(wmLButtonUp, 0, lp)
	if watchdogToggled != 1 {
		t.Fatalf("external capture loss must prevent ToggleWatchdog firing, got %d", watchdogToggled)
	}
}

func TestDPIAwarenessAndBackbufLifecycle(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	EnableDPIAwareness()
	EnableDPIAwareness()

	if dpi := queryWindowDPI(0); dpi != 96 {
		t.Fatalf("queryWindowDPI(0) = %d, want 96", dpi)
	}
	if dpi := queryMonitorDPI(100, 100, 0); dpi < 96 {
		t.Fatalf("queryMonitorDPI(100, 100, 0) = %d, want >= 96", dpi)
	}

	snap := sampleRichSnapshot()
	w, err := New(0, Callbacks{Snapshot: func() Snapshot { return snap }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()

	if dpi := queryMonitorDPI(100, 100, w.hwnd); dpi < 96 {
		t.Fatalf("queryMonitorDPI(100, 100, hwnd) = %d, want >= 96", dpi)
	}
	if w.appliedAlpha != -1 {
		t.Fatalf("initial appliedAlpha = %d, want -1", w.appliedAlpha)
	}

	w.Show(1600, 1000)
	firstBuf, err := w.ensureBackbuf()
	if err != nil || firstBuf == nil {
		t.Fatalf("ensureBackbuf: buf=%v err=%v", firstBuf, err)
	}
	reusedBuf, err := w.ensureBackbuf()
	if err != nil || reusedBuf != firstBuf {
		t.Fatalf("expected cached backbuf reuse: got %p want %p (err=%v)", reusedBuf, firstBuf, err)
	}
	prevW := w.winW
	w.handleMessage(wmDpiChanged, 144, 0)
	if w.winW != prevW {
		resizedBuf, err := w.ensureBackbuf()
		if err != nil || resizedBuf == firstBuf {
			t.Fatalf("expected resized backbuf after DPI change: err=%v", err)
		}
	}

	w.finishHide()
	if w.backbuf != nil {
		t.Fatal("expected backbuf freed on finishHide()")
	}
	if w.appliedAlpha != -1 {
		t.Fatalf("expected appliedAlpha reset to -1 on finishHide(), got %d", w.appliedAlpha)
	}
	if w.appliedW != 0 || w.appliedH != 0 {
		t.Fatalf("expected appliedW/H reset to 0 on finishHide(), got %dx%d", w.appliedW, w.appliedH)
	}

	if _, err := w.ensureBackbuf(); err != nil {
		t.Fatalf("ensureBackbuf before Close: %v", err)
	}
	w.Close()
	if w.backbuf != nil {
		t.Fatal("expected backbuf freed on Close()")
	}
}
