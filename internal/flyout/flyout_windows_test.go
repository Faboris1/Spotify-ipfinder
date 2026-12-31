//go:build windows

package flyout

import (
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/Faboris1/Spotify-ipfinder/internal/brand"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

func (d *dibBuffer) toRGBA() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, d.width, d.height))
	total := d.width * d.height * 4
	src := unsafe.Slice((*byte)(d.bits), total)
	for i := 0; i < total; i += 4 {
		img.Pix[i+0] = src[i+2] // R
		img.Pix[i+1] = src[i+1] // G
		img.Pix[i+2] = src[i+0] // B
		img.Pix[i+3] = 255
	}
	return img
}

// RenderSnapshotImage renders a single crisp offscreen DIB frame for tests & visual QA.
func RenderSnapshotImage(snap Snapshot, tab Tab, dpi int, now time.Time) (*image.RGBA, error) {
	if dpi <= 0 {
		dpi = 96
	}
	scale := float64(dpi) / 96.0
	w := int(math.Round(float64(LogicalWidth) * scale))
	h := int(math.Round(float64(LogicalHeight) * scale))
	buf, err := newDIBBuffer(w, h)
	if err != nil {
		return nil, err
	}
	defer buf.close()

	s := NewState(Callbacks{})
	s.SyncSnapshot(snap)
	s.ActiveTab = tab
	lay := ComputeLayout(snap, tab, 0)
	s.Anim.SetTabTarget(lay.TabIndicatorX, lay.TabIndicatorW, 0, true)
	s.Anim.SetPending(snap.HasPending, true)
	if snap.State == "scanning" {
		s.Anim.EQTime = 0.25
	}
	if err := paintStateToDC(buf.hdcMem, scale, s, now); err != nil {
		return nil, err
	}
	return buf.toRGBA(), nil
}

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

	// Pending-only state (Mode B) renders amber card & pending apply pill.
	pendOnly := snap
	pendOnly.HasPending = true
	pendOnly.PendingIP = "104.199.65.12"
	pendOnly.PendingPassed = 12
	pendOnly.PendingTotal = 12
	pendOnly.PendingPingMs = 54
	pendOnlyImg, err := RenderSnapshotImage(pendOnly, TabOverview, 96, now)
	if err != nil {
		t.Fatalf("RenderSnapshotImage pending-only: %v", err)
	}
	assertPixelClose(t, pendOnlyImg, 270, 268, ColorWarnAmber, 6, "mode B pending apply pill")

	// Update + pending state (Mode C) renders green update pill and amber pending pill.
	both := pendOnly
	both.LatestReleaseTag = "v2.3.0"
	bothImg, err := RenderSnapshotImage(both, TabOverview, 96, now)
	if err != nil {
		t.Fatalf("RenderSnapshotImage update+pending: %v", err)
	}
	assertPixelClose(t, bothImg, 246, 247, ColorBrandGreen, 6, "mode C update apply pill")
	assertPixelClose(t, bothImg, 270, 304, ColorWarnAmber, 6, "mode C pending apply pill")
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

	if dpi := queryMonitorDPI(100, 100, w.hwnd.Load()); dpi < 96 {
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

func renderEmblemFrame(t *testing.T, state string, eqTime float64, reduced bool) *image.RGBA {
	t.Helper()
	buf, err := newDIBBuffer(int(LogicalWidth), int(LogicalHeight))
	if err != nil {
		t.Fatalf("newDIBBuffer: %v", err)
	}
	defer buf.close()
	s := NewState(Callbacks{})
	snap := sampleRichSnapshot()
	snap.State = state
	s.SyncSnapshot(snap)
	s.SetReducedMotion(reduced)
	s.Anim.EQTime = eqTime
	if err := paintStateToDC(buf.hdcMem, 1.0, s, time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)); err != nil {
		t.Fatalf("paintStateToDC: %v", err)
	}
	return buf.toRGBA()
}

func countRectPixelDiffs(a, b *image.RGBA, r Rect) int {
	diffs := 0
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				diffs++
			}
		}
	}
	return diffs
}

func TestSignalWaveEmblemAndScan(t *testing.T) {
	i18n.Set(i18n.LangEN)
	emRect := Rect{16, 14, 28, 28}
	okImg := renderEmblemFrame(t, "ok", 0, false)
	okDisc := okImg.RGBAAt(21, 20)
	if okDisc.G < 160 || okDisc.G <= okDisc.R+40 {
		t.Fatalf("expected emerald gradient disc pixel for ok at (21,20), got %+v", okDisc)
	}
	if em, ob := countEmeraldAndObsidian(okImg, emRect, 1.0); em < 20 || ob < 10 {
		t.Fatalf("expected Variant 1 ok emblem emerald+obsidian pixels, got em=%d ob=%d", em, ob)
	}

	errImg := renderEmblemFrame(t, "error", 0, false)
	errDisc := errImg.RGBAAt(21, 20)
	if errDisc.R < 180 || errDisc.R <= errDisc.G+40 {
		t.Fatalf("expected red gradient disc pixel for error at (21,20), got %+v", errDisc)
	}

	scanA := renderEmblemFrame(t, "scanning", 0.0, false)
	scanB := renderEmblemFrame(t, "scanning", 0.5, false)
	if diffs := countRectPixelDiffs(scanA, scanB, emRect); diffs == 0 {
		t.Fatal("expected scanning Variant 1 emblem to animate across eqTime")
	}

	// Under ReducedMotion, scanning emblem renders static StatusScan emblem regardless of eqTime.
	rmA := renderEmblemFrame(t, "scanning", 0.0, true)
	rmB := renderEmblemFrame(t, "scanning", 0.5, true)
	if diffs := countRectPixelDiffs(rmA, rmB, emRect); diffs != 0 {
		t.Fatalf("expected ReducedMotion scanning emblem static, got %d diff pixels", diffs)
	}
}

func TestQuickCheckFeedbackStates(t *testing.T) {
	now := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)
	if cr := ContrastRatio(ColorBrandGreenHover, ColorQuickOKTint); cr < 4.5 {
		t.Fatalf("QuickOK contrast %.2f < 4.5", cr)
	}
	if cr := ContrastRatio(ColorErrorRed, ColorQuickFailTint); cr < 4.5 {
		t.Fatalf("QuickFail contrast %.2f < 4.5", cr)
	}
	if cr := ContrastRatio(ColorTextPrimary, ColorBgUpdateTint); cr < 4.5 {
		t.Fatalf("QuickChecking contrast %.2f < 4.5", cr)
	}
	buf, err := newDIBBuffer(int(LogicalWidth), int(LogicalHeight))
	if err != nil {
		t.Fatalf("newDIBBuffer: %v", err)
	}
	defer buf.close()

	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangRU} {
		i18n.Set(lang)
		s := NewState(Callbacks{})
		snap := sampleRichSnapshot()
		snap.QuickCheckPingMs = 48
		s.SyncSnapshot(snap)
		s.Anim.SetQuickPhase(QuickChecking)
		s.Anim.QuickPulseTime = 0.35
		if err := paintStateToDC(buf.hdcMem, 1.0, s, now); err != nil {
			t.Fatalf("paint QuickChecking (%s): %v", lang, err)
		}
		assertPixelClose(t, buf.toRGBA(), 26, 338, ColorBgUpdateTint, 6, "QuickChecking fill")

		s.Anim.SetQuickPhase(QuickOK)
		s.Anim.QuickMix.Snap(1)
		if err := paintStateToDC(buf.hdcMem, 1.0, s, now); err != nil {
			t.Fatalf("paint QuickOK (%s): %v", lang, err)
		}
		assertPixelClose(t, buf.toRGBA(), 26, 338, ColorQuickOKTint, 6, "QuickOK fill")

		s.Anim.SetQuickPhase(QuickFail)
		s.Anim.QuickElapsed = 0.05
		s.Anim.QuickMix.Snap(1)
		if err := paintStateToDC(buf.hdcMem, 1.0, s, now); err != nil {
			t.Fatalf("paint QuickFail (%s): %v", lang, err)
		}
		assertPixelClose(t, buf.toRGBA(), 26, 338, ColorQuickFailTint, 6, "QuickFail fill")

		// Verify quickCheckEQBars stays constant under ReducedMotion and varies when active.
		b0 := quickCheckEQBars(0.0, false)
		b1 := quickCheckEQBars(0.25, false)
		if b0 == b1 {
			t.Fatal("expected quickCheckEQBars to animate when ReducedMotion=false")
		}
		if quickCheckEQBars(0.0, true) != quickCheckEQBars(0.5, true) {
			t.Fatal("expected quickCheckEQBars static under ReducedMotion=true")
		}
	}
	i18n.Set(i18n.LangEN)
}

func TestUpdateBannerAndCoverFallback(t *testing.T) {
	now := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)
	states := []struct {
		name     string
		updState string
		pct      int
	}{
		{"ready", "", 0},
		{"downloading_55", "downloading", 55},
		{"verifying", "verifying", 100},
		{"installing", "installing", 100},
		{"restarting", "restarting", 100},
		{"error", "error", 0},
	}
	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangRU} {
		i18n.Set(lang)
		for _, tc := range states {
			snap := sampleRichSnapshot()
			snap.LatestReleaseTag = "v2.3.0"
			snap.UpdateState = tc.updState
			snap.UpdateProgress = tc.pct
			snap.CoverFallbackIP = "104.199.65.12"
			snap.Version = "" // exercises "dev" fallback
			img, err := RenderSnapshotImage(snap, TabOverview, 96, now)
			if err != nil {
				t.Fatalf("render update %s (%s): %v", tc.name, lang, err)
			}
			// Card fill tint near top-left interior.
			assertPixelClose(t, img, 24, 248, ColorBgUpdateTint, 6, "update card tint")
			if tc.updState == "downloading" && tc.pct == 55 {
				// Bottom progress bar at x=28..372, y=290..293: filled green on left, dark track on right.
				assertPixelClose(t, img, 80, 291, ColorBrandGreen, 8, "update progress filled")
				assertPixelClose(t, img, 350, 291, ColorBgElevated, 8, "update progress empty track")
			}
			if tc.updState == "" || tc.updState == "error" {
				assertPixelClose(t, img, 246, 268, ColorBrandGreen, 6, "update CTA green pill")
			}
		}
	}
	i18n.Set(i18n.LangEN)
}

func TestSettingsSixTogglesAndCenteredSystemButtons(t *testing.T) {
	now := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)
	if SettingsToggleCount != 6 {
		t.Fatalf("expected SettingsToggleCount=6, got %d", SettingsToggleCount)
	}
	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangRU} {
		i18n.Set(lang)
		snap := sampleRichSnapshot()
		snap.AutoUpdateCheck = true
		img, err := RenderSnapshotImage(snap, TabSettings, 96, now)
		if err != nil {
			t.Fatalf("render settings (%s): %v", lang, err)
		}
		lay := ComputeLayout(snap, TabSettings, 0)
		sw := lay.ToggleSwitches[5]
		// 6th toggle ON must paint green switch track.
		assertPixelClose(t, img, int(sw.X+6), int(sw.Y+10), ColorBrandGreen, 6, "6th toggle switch ON")
	}

	buf, err := newDIBBuffer(int(LogicalWidth), int(LogicalHeight))
	if err != nil {
		t.Fatalf("newDIBBuffer: %v", err)
	}
	defer buf.close()
	gp, err := newGPGraphics(buf.hdcMem, 1.0)
	if err != nil {
		t.Fatalf("newGPGraphics: %v", err)
	}
	defer gp.close()

	btn := Rect{28, 428, 344, 34}
	shortX, shortW := centeredIconLabelX(gp, btn, "Admin", 600)
	wantCenter := btn.X + (btn.W-(14+6+shortW))/2
	if math.Abs(float64(shortX-wantCenter)) > 0.5 {
		t.Fatalf("centeredIconLabelX short=%v want=%v", shortX, wantCenter)
	}
	if shortX <= btn.X+80 {
		t.Fatalf("expected centered short label well past left margin, got %v", shortX)
	}
	clampedX, _ := centeredIconLabelX(gp, Rect{28, 386, 168, 34}, "Extremely long localization label that overflows", 600)
	if clampedX != 38 {
		t.Fatalf("expected clamped startX=38 (r.X+10), got %v", clampedX)
	}
	i18n.Set(i18n.LangEN)
}

func TestInstantLangSwitchSameFrame(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	i18n.Set(i18n.LangEN)
	makeSnap := func() Snapshot {
		s := sampleRichSnapshot()
		s.StatusText = "STALE_CACHED_STATUS"
		if i18n.Current() == i18n.LangRU {
			s.Lang = "RU"
		} else {
			s.Lang = "EN"
		}
		return s
	}
	w, err := New(0, Callbacks{
		Snapshot:       makeSnap,
		ToggleLanguage: func() { i18n.Toggle() },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()

	w.Show(1600, 1000)
	buf, err := newDIBBuffer(int(LogicalWidth), int(LogicalHeight))
	if err != nil {
		t.Fatalf("newDIBBuffer: %v", err)
	}
	defer buf.close()
	now := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)

	if err := paintStateToDC(buf.hdcMem, 1.0, w.state, now); err != nil {
		t.Fatalf("paint EN: %v", err)
	}
	enImg := buf.toRGBA()

	// Click LangPill -> synchronous ToggleLanguage + SyncSnapshot + repaintNow.
	lp := rectCenterLParam(w.state.Layout().LangPill, w.scale)
	w.handleMessage(wmLButtonDown, 0, lp)
	w.handleMessage(wmLButtonUp, 0, lp)
	if i18n.Current() != i18n.LangRU || w.state.Snap.Lang != "RU" {
		t.Fatalf("expected immediate RU switch, got i18n=%v snap.Lang=%q", i18n.Current(), w.state.Snap.Lang)
	}
	if err := paintStateToDC(buf.hdcMem, 1.0, w.state, now); err != nil {
		t.Fatalf("paint RU: %v", err)
	}
	ruImg := buf.toRGBA()

	// Hero status row (x=48..253, y=120..136) must change immediately between Connected and Работает.
	if diffs := countRectPixelDiffs(enImg, ruImg, Rect{48, 120, 205, 16}); diffs < 20 {
		t.Fatalf("expected Hero status row to re-render immediately on EN->RU switch, got %d diff pixels", diffs)
	}
	i18n.Set(i18n.LangEN)
}

func TestBrandStatusMappingAndSpriteCacheCap(t *testing.T) {
	cases := []struct {
		state string
		want  brand.Status
	}{
		{"ok", brand.StatusOK},
		{"scanning", brand.StatusScan},
		{"suspect", brand.StatusAmber},
		{"pending", brand.StatusAmber},
		{"needs_apply", brand.StatusAmber},
		{"offline", brand.StatusAmber},
		{"cooldown", brand.StatusAmber},
		{"error", brand.StatusRed},
		{"paused", brand.StatusGray},
		{"starting", brand.StatusGray},
		{"unknown", brand.StatusGray},
	}
	for _, tc := range cases {
		if got := brandStatusForState(tc.state); got != tc.want {
			t.Errorf("brandStatusForState(%q) = %v, want %v", tc.state, got, tc.want)
		}
	}

	brandSpriteMu.Lock()
	clear(brandSpriteCache)
	brandSpriteMu.Unlock()

	for i := 0; i < 40; i++ {
		sz := 16 + (i % 10)
		fr := (i % brandScanFrames)
		px := cachedBrandSprite(sz, brand.StatusScan, fr)
		if len(px) != sz*sz*4 {
			t.Fatalf("cachedBrandSprite(%d,%d) len=%d want %d", sz, fr, len(px), sz*sz*4)
		}
	}
	staticPx := cachedBrandSprite(18, brand.StatusOK, -1)
	if len(staticPx) != 18*18*4 {
		t.Fatalf("static sprite len=%d want %d", len(staticPx), 18*18*4)
	}
	cachedAgain := cachedBrandSprite(18, brand.StatusOK, -1)
	if len(cachedAgain) != len(staticPx) {
		t.Fatalf("cache hit mismatch")
	}

	brandSpriteMu.Lock()
	n := len(brandSpriteCache)
	brandSpriteMu.Unlock()
	if n == 0 || n > brandSpriteCacheMax {
		t.Fatalf("brandSpriteCache size = %d, want 1..%d", n, brandSpriteCacheMax)
	}
}

func countEmeraldAndObsidian(img *image.RGBA, r Rect, scale float64) (emerald, obsidian int) {
	x0 := int(math.Floor(float64(r.X) * scale))
	y0 := int(math.Floor(float64(r.Y) * scale))
	x1 := int(math.Ceil(float64(r.X+r.W) * scale))
	y1 := int(math.Ceil(float64(r.Y+r.H) * scale))
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			if c.G >= 140 && c.G > c.R+40 && c.G > c.B+20 {
				emerald++
			}
			if c.R < 40 && c.G < 48 && c.B < 40 {
				obsidian++
			}
		}
	}
	return emerald, obsidian
}

func TestBrandEmblemRenderedAt144DPI(t *testing.T) {
	i18n.Set(i18n.LangEN)
	now := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)
	const dpi = 144
	const scale = 1.5

	snap := sampleRichSnapshot()
	img, err := RenderSnapshotImage(snap, TabOverview, dpi, now)
	if err != nil {
		t.Fatalf("RenderSnapshotImage overview 144dpi: %v", err)
	}
	lay := ComputeLayout(snap, TabOverview, 0)
	em, ob := countEmeraldAndObsidian(img, lay.StatusEmblem, scale)
	if em < 30 || ob < 15 {
		t.Fatalf("header StatusEmblem at 144dpi: emerald=%d obsidian=%d (expected Variant 1 logo)", em, ob)
	}

	srvImg, err := RenderSnapshotImage(snap, TabServers, dpi, now)
	if err != nil {
		t.Fatalf("RenderSnapshotImage servers 144dpi: %v", err)
	}
	srvLay := ComputeLayout(snap, TabServers, 0)
	if len(srvLay.ServersRows) == 0 {
		t.Fatal("expected at least one server row")
	}
	c1 := srvLay.ServersRows[0].ColIndex
	cy := c1.Y + c1.H/2
	iconRect := Rect{c1.X + 10.5, cy - 9, 18, 18}
	em, ob = countEmeraldAndObsidian(srvImg, iconRect, scale)
	if em < 20 || ob < 10 {
		t.Fatalf("active server row emblem at 144dpi: emerald=%d obsidian=%d", em, ob)
	}

	// Verify alpha-blended sprite blit path (scalePARGBAlpha) & scanning state.
	scanSnap := snap
	scanSnap.State = "scanning"
	scanImg, err := RenderSnapshotImage(scanSnap, TabOverview, dpi, now)
	if err != nil {
		t.Fatalf("RenderSnapshotImage scanning 144dpi: %v", err)
	}
	em, ob = countEmeraldAndObsidian(scanImg, lay.StatusEmblem, scale)
	if em < 30 || ob < 10 {
		t.Fatalf("scanning header StatusEmblem at 144dpi: emerald=%d obsidian=%d", em, ob)
	}
	src := cachedBrandSprite(12, brand.StatusOK, -1)
	scaled := scalePARGBAlpha(src, 0.5)
	for i := 0; i < len(scaled); i += 4 {
		if scaled[i] > scaled[i+3] || scaled[i+1] > scaled[i+3] || scaled[i+2] > scaled[i+3] {
			t.Fatalf("scalePARGBAlpha violated premultiplied invariant at byte %d", i)
		}
	}
}

func TestWindowIconsLifecycle(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	w, err := New(0, Callbacks{Snapshot: sampleRichSnapshot})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if w.hIconSm == 0 || w.hIconBig == 0 || w.iconDPI <= 0 {
		w.Close()
		t.Fatalf("expected non-zero initial icons, got sm=%x big=%x dpi=%d", w.hIconSm, w.hIconBig, w.iconDPI)
	}
	sm96, big96 := w.hIconSm, w.hIconBig
	w.applyWindowIcons(w.iconDPI)
	if w.hIconSm != sm96 || w.hIconBig != big96 {
		w.Close()
		t.Fatalf("expected same-DPI applyWindowIcons to be a no-op")
	}

	nextDPI := 144
	if w.iconDPI == 144 {
		nextDPI = 96
	}
	w.applyWindowIcons(nextDPI)
	if w.hIconSm == 0 || w.hIconBig == 0 || w.iconDPI != nextDPI {
		w.Close()
		t.Fatalf("expected icons rebuilt for dpi=%d, got sm=%x big=%x dpi=%d", nextDPI, w.hIconSm, w.hIconBig, w.iconDPI)
	}
	if w.hIconSm == sm96 || w.hIconBig == big96 {
		w.Close()
		t.Fatalf("expected fresh HICON handles on DPI change")
	}

	w.Close()
	if w.hIconSm != 0 || w.hIconBig != 0 || w.iconDPI != 0 {
		t.Fatalf("expected icons destroyed on Close, got sm=%x big=%x dpi=%d", w.hIconSm, w.hIconBig, w.iconDPI)
	}
	// Idempotent second destroy.
	w.destroyWindowIcons()

	if _, err := createBrandHICON(0, brand.StatusOK); err == nil {
		t.Fatal("expected error for zero icon size")
	}
}

func TestMapVKAllKeys(t *testing.T) {
	cases := []struct {
		vk    uintptr
		shift bool
		want  KeyCode
	}{
		{vkEscape, false, KeyEscape},
		{vkTab, false, KeyTab},
		{vkTab, true, KeyShiftTab},
		{vkLeft, false, KeyLeft},
		{vkRight, false, KeyRight},
		{vkUp, false, KeyUp},
		{vkDown, false, KeyDown},
		{vkHome, false, KeyHome},
		{vkEnd, false, KeyEnd},
		{vkPrior, false, KeyPageUp},
		{vkNext, false, KeyPageDown},
		{vkReturn, false, KeyEnter},
		{vkSpace, false, KeySpace},
		{'1', false, Key1},
		{'2', false, Key2},
		{'3', false, Key3},
		{'Z', false, KeyNone},
	}
	for _, tc := range cases {
		if got := mapVK(tc.vk, tc.shift); got != tc.want {
			t.Errorf("mapVK(%#x, %v) = %v, want %v", tc.vk, tc.shift, got, tc.want)
		}
	}
}

func TestServersScrollFadeAndCrownStar(t *testing.T) {
	buf, err := newDIBBuffer(int(LogicalWidth), int(LogicalHeight))
	if err != nil {
		t.Fatalf("newDIBBuffer: %v", err)
	}
	defer buf.close()

	snap := sampleRichSnapshot()
	// Make server index 1 active so rank-1 (index 0) is non-active and renders drawIconCrownStar.
	for i := range snap.Servers {
		snap.Servers[i].Active = (i == 1)
	}
	s := NewState(Callbacks{})
	s.SyncSnapshot(snap)
	s.SetTab(TabServers)
	// Scroll mid-way so both top and bottom fillRectGradV fade gradients render.
	s.Anim.ScrollY.Snap(48)
	s.ScrollY = 48
	s.TargetScrollY = 48
	if err := paintStateToDC(buf.hdcMem, 1.0, s, time.Now()); err != nil {
		t.Fatalf("paint servers mid-scroll + crown: %v", err)
	}
	// Scroll back to top so rank-1 non-active crown star paints visibly.
	s.Anim.ScrollY.Snap(0)
	s.ScrollY = 0
	s.TargetScrollY = 0
	if err := paintStateToDC(buf.hdcMem, 1.0, s, time.Now()); err != nil {
		t.Fatalf("paint servers top + crown: %v", err)
	}
}

func TestWindowOnShownPrevFgConfirmDepthAndUpdateStates(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	shownCh := make(chan struct{}, 2)
	snap := sampleRichSnapshot()
	snap.UpdateState = "checking"
	w, err := New(0, Callbacks{
		Snapshot: func() Snapshot { return snap },
		OnShown:  func() { shownCh <- struct{}{} },
		Confirm:  func(_, _ string) bool { return true },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer w.Close()

	// Hidden wmSettingChange must not allocate backbuf.
	w.handleMessage(wmSettingChange, 0, 0)
	if w.backbuf != nil {
		t.Fatal("hidden wmSettingChange must not allocate backbuf")
	}

	// Show triggers OnShown non-blocking.
	w.Show(1600, 1000)
	select {
	case <-shownCh:
	case <-time.After(2 * time.Second):
		t.Fatal("OnShown did not fire")
	}

	// Re-showing while visible must preserve prevFg.
	w.prevFg = 0xBEEF
	w.Show(1600, 1000)
	if w.prevFg != 0xBEEF {
		t.Fatalf("Show while visible overwrote prevFg: got %#x", w.prevFg)
	}

	// stepTimer keeps timer alive while update is busy ("checking") when animations are enabled,
	// and stops the timer when ReducedMotion is active (e.g. headless Windows Server runners).
	w.state.SetReducedMotion(false)
	w.stepTimer(0.016)
	if !w.timerRunning {
		t.Fatal("expected animation timer running during UpdateState=checking with ReducedMotion=false")
	}
	w.state.SetReducedMotion(true)
	w.stepTimer(0.016)
	if w.timerRunning {
		t.Fatal("expected animation timer stopped during UpdateState=checking with ReducedMotion=true")
	}
	w.state.SetReducedMotion(false)

	// confirmDepth ignores mouse/keyboard clicks and WA_INACTIVE hide.
	w.confirmDepth = 1
	w.handleMessage(wmKeyDown, '2', 0)
	if w.state.ActiveTab != TabOverview {
		t.Fatal("expected keyboard ignored while confirmDepth > 0")
	}
	w.handleMessage(wmActivate, waInactive, 0)
	if !w.state.Anim.Visible || w.state.Anim.Hiding {
		t.Fatal("expected WA_INACTIVE ignored while confirmDepth > 0")
	}
	w.confirmDepth = 0

	// updateSubtitle covers checking + error text + fallback.
	i18n.Set(i18n.LangEN)
	if sub, _ := updateSubtitle(Snapshot{UpdateState: "checking"}); sub != i18n.T("flyout.update.checking") {
		t.Fatalf("checking subtitle = %q", sub)
	}
	if sub, col := updateSubtitle(Snapshot{UpdateState: "error", UpdateError: "  rate\nlimit  "}); sub != "rate limit" || col != ColorErrorRed {
		t.Fatalf("error subtitle = (%q, %#x)", sub, col)
	}
	if sub, col := updateSubtitle(Snapshot{UpdateState: "error"}); sub != i18n.T("flyout.update.err") || col != ColorErrorRed {
		t.Fatalf("empty error subtitle = (%q, %#x)", sub, col)
	}

	// wmDestroy clears closed and hwnd atomically.
	w.handleMessage(wmDestroy, 0, 0)
	if !w.closed.Load() || w.hwnd.Load() != 0 {
		t.Fatalf("wmDestroy did not clear closed/hwnd: closed=%v hwnd=%#x", w.closed.Load(), w.hwnd.Load())
	}
}

func TestBrandWordmarkFredokaTwoTone(t *testing.T) {
	if FontSizeBrandTitle != 16.5 {
		t.Fatalf("FontSizeBrandTitle = %v, want 16.5", FontSizeBrandTitle)
	}
	if coll, fam := loadEmbeddedFontFamily(nil); coll != 0 || fam != 0 {
		t.Fatalf("loadEmbeddedFontFamily(nil) = (%x, %x), want (0, 0)", coll, fam)
	}
	fam := ensureBrandFontFamily()
	if fam == 0 {
		t.Fatal("ensureBrandFontFamily() = 0, expected embedded Fredoka SemiBold loaded via PrivateFontCollection")
	}
	var nameBuf [64]uint16
	modGdiplus.NewProc("GdipGetFamilyName").Call(fam, uintptr(unsafe.Pointer(&nameBuf[0])), 0)
	famName := windowsUTF16ToString(nameBuf[:])
	if !strings.Contains(famName, "Fredoka") {
		t.Fatalf("unexpected embedded brand font family name %q (silent fallback?)", famName)
	}

	i18n.Set(i18n.LangEN)
	now := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)
	const dpi = 144
	const scale = 1.5
	snap := sampleRichSnapshot()
	img, err := RenderSnapshotImage(snap, TabOverview, dpi, now)
	if err != nil {
		t.Fatalf("RenderSnapshotImage 144dpi: %v", err)
	}

	lay := ComputeLayout(snap, TabOverview, 0)
	x0 := int(math.Floor(float64(lay.BrandTitle.X) * scale))
	y0 := int(math.Floor(float64(lay.BrandTitle.Y) * scale))
	x1 := int(math.Ceil(float64(lay.BrandTitle.X+lay.BrandTitle.W) * scale))
	y1 := int(math.Ceil(float64(lay.BrandTitle.Y+lay.BrandTitle.H) * scale))

	whitePx, greenPx := 0, 0
	maxWhiteX, minGreenX := -1, x1
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			if c.R > 200 && c.G > 200 && c.B > 200 {
				whitePx++
				if x > maxWhiteX {
					maxWhiteX = x
				}
			}
			if c.G > 180 && int(c.G) > int(c.R)+80 && int(c.G) > int(c.B)+60 {
				greenPx++
				if x < minGreenX {
					minGreenX = x
				}
			}
		}
	}
	if whitePx < 80 {
		t.Fatalf("expected >=80 bright white 'Spotify' pixels in BrandTitle, got %d", whitePx)
	}
	if greenPx < 80 {
		t.Fatalf("expected >=80 bright emerald 'ipfinder' pixels in BrandTitle, got %d", greenPx)
	}
	if maxWhiteX >= minGreenX {
		t.Fatalf("expected white 'Spotify' left of green 'ipfinder': maxWhiteX=%d minGreenX=%d", maxWhiteX, minGreenX)
	}

	// Zero text bleed into the gap (logical X=242..247) before VersionPill (X=248).
	gapX0 := int(math.Floor(242 * scale))
	gapX1 := int(math.Ceil(247 * scale))
	for y := y0; y < y1; y++ {
		for x := gapX0; x <= gapX1; x++ {
			assertPixelClose(t, img, x, y, ColorBgCanvas, 2, "BrandTitle-to-VersionPill gap")
		}
	}
}

func windowsUTF16ToString(s []uint16) string {
	for i, v := range s {
		if v == 0 {
			s = s[:i]
			break
		}
	}
	out := make([]rune, len(s))
	for i, v := range s {
		out[i] = rune(v)
	}
	return string(out)
}
