//go:build windows

package flyout

import (
	"bytes"
	"flag"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

var (
	updateGolden  = flag.Bool("update-golden", false, "regenerate UI golden PNG snapshots")
	goldenDirFlag = flag.String("golden-dir", "", "directory for golden PNG snapshots (overrides FLYOUT_GOLDEN_DIR)")
	procGdiFlush  = modGdi32.NewProc("GdiFlush")
)

type goldenCase struct {
	name    string
	lang    i18n.Lang
	tab     Tab
	dpi     int
	snap    Snapshot
	hovered ControlID
	focused ControlID
	pressed ControlID
	scrollY float32
}

func resolveGoldenDir() string {
	if *goldenDirFlag != "" {
		return *goldenDirFlag
	}
	return os.Getenv("FLYOUT_GOLDEN_DIR")
}

func sampleGoldenServers(count int) []ServerItem {
	base := []ServerItem{
		{IP: "35.186.224.25", Passed: 12, Total: 12, PingMs: 62, Working: true, HasCovers: true, Active: true},
		{IP: "104.199.65.12", Passed: 12, Total: 12, PingMs: 95, Working: true, HasCovers: true},
		{IP: "34.117.12.88", Passed: 11, Total: 12, PingMs: 148, Working: true, HasCovers: false},
		{IP: "35.244.100.4", Passed: 10, Total: 12, PingMs: 224, Working: true, HasCovers: true},
		{IP: "35.190.22.17", Passed: 10, Total: 12, PingMs: 88, Working: true, HasCovers: true},
		{IP: "35.201.44.91", Passed: 9, Total: 12, PingMs: 112, Working: true, HasCovers: false},
		{IP: "35.222.18.33", Passed: 9, Total: 12, PingMs: 175, Working: true, HasCovers: true},
		{IP: "35.231.9.77", Passed: 8, Total: 12, PingMs: 250, Working: true, HasCovers: false},
		{IP: "35.186.224.50", Passed: 12, Total: 12, PingMs: 71, Working: true, HasCovers: true},
		{IP: "104.199.65.40", Passed: 11, Total: 12, PingMs: 105, Working: true, HasCovers: true},
		{IP: "34.117.12.99", Passed: 10, Total: 12, PingMs: 162, Working: true, HasCovers: false},
		{IP: "35.244.100.18", Passed: 9, Total: 12, PingMs: 210, Working: true, HasCovers: true},
	}
	if count <= len(base) {
		out := make([]ServerItem, count)
		copy(out, base[:count])
		return out
	}
	return base
}

func goldenCases() []goldenCase {
	base := sampleRichSnapshot()

	admin := base
	admin.IsAdmin = true

	pending := base
	pending.HasPending = true
	pending.PendingIP = "104.199.65.12"
	pending.PendingPassed = 12
	pending.PendingTotal = 12
	pending.PendingPingMs = 54

	updPendingEN := pending
	updPendingEN.LatestReleaseTag = "v2.3.0"
	updPendingEN.UpdateState = "downloading"
	updPendingEN.UpdateProgress = 55

	updPendingRU := pending
	updPendingRU.LatestReleaseTag = "v2.3.0"

	scan := base
	scan.State = "scanning"
	scan.PingHistory = nil

	errAdmin := base
	errAdmin.State = "error"
	errAdmin.Failures = 3
	errAdmin.FailThreshold = 3
	errAdmin.LastPingMs = 240
	errAdmin.HasCovers = false
	errAdmin.IsAdmin = true

	coverFB := base
	coverFB.CoverFallbackIP = "104.199.65.12"

	updOnly := base
	updOnly.LatestReleaseTag = "v2.3.0"

	empty := base
	empty.Servers = nil
	empty.ActiveIP = ""
	empty.Events = nil

	scrolled := base
	scrolled.Servers = sampleGoldenServers(12)

	return []goldenCase{
		// Overview — Base & Roles (3)
		{name: "overview_ok_nonadmin_en_96", lang: i18n.LangEN, tab: TabOverview, dpi: 96, snap: base},
		{name: "overview_ok_nonadmin_ru_96", lang: i18n.LangRU, tab: TabOverview, dpi: 96, snap: base},
		{name: "overview_ok_admin_ru_96", lang: i18n.LangRU, tab: TabOverview, dpi: 96, snap: admin},

		// Overview — Banners & States (6)
		{name: "overview_pending_en_96", lang: i18n.LangEN, tab: TabOverview, dpi: 96, snap: pending},
		{name: "overview_update_pending_en_96", lang: i18n.LangEN, tab: TabOverview, dpi: 96, snap: updPendingEN},
		{name: "overview_update_pending_ru_96", lang: i18n.LangRU, tab: TabOverview, dpi: 96, snap: updPendingRU},
		{name: "overview_scanning_en_96", lang: i18n.LangEN, tab: TabOverview, dpi: 96, snap: scan},
		{name: "overview_error_admin_ru_96", lang: i18n.LangRU, tab: TabOverview, dpi: 96, snap: errAdmin},
		{name: "overview_cover_fallback_en_96", lang: i18n.LangEN, tab: TabOverview, dpi: 96, snap: coverFB},

		// Overview — Hover & Focus (4)
		{name: "overview_hover_cta_en_96", lang: i18n.LangEN, tab: TabOverview, dpi: 96, snap: base, hovered: ControlPrimaryCTA},
		{name: "overview_focus_cta_en_96", lang: i18n.LangEN, tab: TabOverview, dpi: 96, snap: base, focused: ControlPrimaryCTA},
		{name: "overview_focus_quickcheck_ru_96", lang: i18n.LangRU, tab: TabOverview, dpi: 96, snap: base, focused: ControlQuickCheck},
		{name: "overview_hover_version_upd_en_96", lang: i18n.LangEN, tab: TabOverview, dpi: 96, snap: updOnly, hovered: ControlVersionPill},

		// Servers — List, Empty, Scroll, Hover/Focus (6)
		{name: "servers_list_nonadmin_en_96", lang: i18n.LangEN, tab: TabServers, dpi: 96, snap: base},
		{name: "servers_list_nonadmin_ru_96", lang: i18n.LangRU, tab: TabServers, dpi: 96, snap: base},
		{name: "servers_empty_en_96", lang: i18n.LangEN, tab: TabServers, dpi: 96, snap: empty},
		{name: "servers_empty_ru_96", lang: i18n.LangRU, tab: TabServers, dpi: 96, snap: empty},
		{name: "servers_hover_row1_en_96", lang: i18n.LangEN, tab: TabServers, dpi: 96, snap: base, hovered: ControlServerRowBase + 1},
		{name: "servers_focus_row2_scrolled_ru_96", lang: i18n.LangRU, tab: TabServers, dpi: 96, snap: scrolled, focused: ControlServerRowBase + 2, scrollY: 48},

		// Settings — Admin vs Non-Admin + Hover/Focus (6)
		{name: "settings_nonadmin_en_96", lang: i18n.LangEN, tab: TabSettings, dpi: 96, snap: base},
		{name: "settings_nonadmin_ru_96", lang: i18n.LangRU, tab: TabSettings, dpi: 96, snap: base},
		{name: "settings_admin_en_96", lang: i18n.LangEN, tab: TabSettings, dpi: 96, snap: admin},
		{name: "settings_admin_ru_96", lang: i18n.LangRU, tab: TabSettings, dpi: 96, snap: admin},
		{name: "settings_hover_toggle0_en_96", lang: i18n.LangEN, tab: TabSettings, dpi: 96, snap: base, hovered: ControlToggleWatchdog},
		{name: "settings_focus_elevate_nonadmin_ru_96", lang: i18n.LangRU, tab: TabSettings, dpi: 96, snap: base, focused: ControlElevate},

		// High-DPI Spot Checks (3)
		{name: "overview_ok_en_144", lang: i18n.LangEN, tab: TabOverview, dpi: 144, snap: base},
		{name: "settings_nonadmin_ru_144", lang: i18n.LangRU, tab: TabSettings, dpi: 144, snap: base},
		{name: "servers_list_en_192", lang: i18n.LangEN, tab: TabServers, dpi: 192, snap: base},
	}
}

func snappedTween(v float64) *Tween {
	tw := NewTween(v)
	tw.Snap(v)
	return &tw
}

func buildGoldenState(tc goldenCase) *State {
	s := NewState(Callbacks{})
	s.SetReducedMotion(false)
	s.SyncSnapshot(tc.snap)
	s.ActiveTab = tc.tab
	s.ScrollY = tc.scrollY
	s.TargetScrollY = tc.scrollY
	s.Anim.ScrollY.Snap(float64(tc.scrollY))

	lay := ComputeLayout(tc.snap, tc.tab, tc.scrollY)
	s.Anim.SetTabTarget(lay.TabIndicatorX, lay.TabIndicatorW, 0, true)
	s.Anim.TabFade.Snap(1)
	s.Anim.TabSlideX.Snap(0)
	s.Anim.SetPending(tc.snap.HasPending, true)
	s.Anim.UpdateProgressTween.Snap(float64(tc.snap.UpdateProgress) / 100.0)
	s.Anim.SetSwitchTarget(0, tc.snap.WatchdogEnabled, true)
	s.Anim.SetSwitchTarget(1, tc.snap.ManualPaused, true)
	s.Anim.SetSwitchTarget(2, tc.snap.AutoRestartSpotify, true)
	s.Anim.SetSwitchTarget(3, tc.snap.NotificationsEnabled, true)
	s.Anim.SetSwitchTarget(4, tc.snap.AutostartInstalled, true)
	s.Anim.SetSwitchTarget(5, tc.snap.AutoUpdateCheck, true)
	if tc.snap.State == "scanning" {
		s.Anim.EQTime = 0.25
	}
	if tc.hovered != ControlNone {
		s.Hovered = tc.hovered
		s.Anim.snapHover(tc.hovered, 1.0)
	}
	if tc.pressed != ControlNone {
		s.Pressed = tc.pressed
		s.Anim.snapPress(tc.pressed, 1.0)
	}
	if tc.focused != ControlNone {
		s.Focused = tc.focused
		s.FocusVisible = true
		s.Anim.FocusAlpha.Snap(1.0)
	}
	return s
}

func renderGoldenFrame(t *testing.T, tc goldenCase) *image.RGBA {
	t.Helper()
	fixedNow := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)
	scale := float64(tc.dpi) / 96.0
	w := int(math.Round(float64(LogicalWidth) * scale))
	h := int(math.Round(float64(LogicalHeight) * scale))
	buf, err := newDIBBuffer(w, h)
	if err != nil {
		t.Fatalf("newDIBBuffer(%dx%d): %v", w, h, err)
	}
	defer buf.close()

	s := buildGoldenState(tc)
	if err := paintStateToDC(buf.hdcMem, scale, s, fixedNow); err != nil {
		t.Fatalf("paintStateToDC: %v", err)
	}
	procGdiFlush.Call()
	return buf.toRGBA()
}

func writeGoldenPNG(t *testing.T, path string, img *image.RGBA) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode(%s): %v", path, err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readPNGAsRGBA(t *testing.T, path string) *image.RGBA {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open golden %s: %v", path, err)
	}
	defer f.Close()
	decoded, err := png.Decode(f)
	if err != nil {
		t.Fatalf("decode golden %s: %v", path, err)
	}
	b := decoded.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			rgba.Set(x, y, decoded.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return rgba
}

func buildPixelDiff(got, want *image.RGBA) (int, int, *image.RGBA) {
	b := got.Bounds()
	diff := image.NewRGBA(b)
	diffCount := 0
	maxDelta := 0
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			g := got.RGBAAt(x, y)
			w := want.RGBAAt(x, y)
			if g == w {
				diff.SetRGBA(x, y, color.RGBA{R: w.R / 3, G: w.G / 3, B: w.B / 3, A: 255})
				continue
			}
			diffCount++
			d := max(absInt(int(g.R)-int(w.R)), absInt(int(g.G)-int(w.G)), absInt(int(g.B)-int(w.B)), absInt(int(g.A)-int(w.A)))
			if d > maxDelta {
				maxDelta = d
			}
			diff.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 200, A: 255})
		}
	}
	return diffCount, maxDelta, diff
}

func assertZeroPixelDiff(t *testing.T, goldenPath string, got *image.RGBA) {
	t.Helper()
	if *updateGolden {
		writeGoldenPNG(t, goldenPath, got)
		return
	}
	want := readPNGAsRGBA(t, goldenPath)
	if got.Bounds() != want.Bounds() {
		t.Fatalf("%s: bounds got %v, want %v", filepath.Base(goldenPath), got.Bounds(), want.Bounds())
	}
	if bytes.Equal(got.Pix, want.Pix) {
		return
	}
	diffCount, maxDelta, diffImg := buildPixelDiff(got, want)
	outDir := os.Getenv("GOLDEN_DIFF_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}
	writeGoldenPNG(t, filepath.Join(outDir, filepath.Base(goldenPath)+".got.png"), got)
	writeGoldenPNG(t, filepath.Join(outDir, filepath.Base(goldenPath)+".diff.png"), diffImg)
	t.Fatalf("%s: %d mismatched pixels (max channel delta=%d); wrote diff to %s",
		filepath.Base(goldenPath), diffCount, maxDelta, outDir)
}

func TestFlyoutGolden(t *testing.T) {
	prevLang := i18n.Current()
	t.Cleanup(func() { i18n.Set(prevLang) })

	if err := ensureGDIPlus(); err != nil {
		t.Fatalf("ensureGDIPlus: %v", err)
	}
	uiFams := ensureUIFontFamilies()
	if uiFams.regular.fam == 0 || uiFams.semibold.fam == 0 || uiFams.bold.fam == 0 {
		t.Fatalf("embedded UI fonts missing: regular=%#x semibold=%#x bold=%#x",
			uiFams.regular.fam, uiFams.semibold.fam, uiFams.bold.fam)
	}
	if ensureBrandFontFamily() == 0 {
		t.Fatal("embedded brand font Fredoka SemiBold failed to load")
	}

	dir := resolveGoldenDir()
	cases := goldenCases()
	if len(cases) != 28 {
		t.Fatalf("expected exactly 28 golden cases, got %d", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			i18n.Set(tc.lang)
			img1 := renderGoldenFrame(t, tc)
			img2 := renderGoldenFrame(t, tc)
			if !bytes.Equal(img1.Pix, img2.Pix) {
				t.Fatalf("%s: non-deterministic render between consecutive frames", tc.name)
			}
			if dir != "" {
				assertZeroPixelDiff(t, filepath.Join(dir, tc.name+".png"), img1)
			}
		})
	}
}
