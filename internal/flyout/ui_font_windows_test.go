//go:build windows

package flyout

import (
	"encoding/binary"
	"image"
	"math"
	"strings"
	"testing"
	"unsafe"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"golang.org/x/sys/windows"
)

func gdipFamilyName(fam uintptr) string {
	var buf [64]uint16
	modGdiplus.NewProc("GdipGetFamilyName").Call(fam, uintptr(unsafe.Pointer(&buf[0])), 0)
	return windows.UTF16ToString(buf[:])
}

func gdipFontFamilyName(font uintptr) string {
	var fam uintptr
	modGdiplus.NewProc("GdipGetFamily").Call(font, uintptr(unsafe.Pointer(&fam)))
	if fam == 0 {
		return ""
	}
	return gdipFamilyName(fam)
}

func renderTextSampleWithFont(t *testing.T, gp *gpGraphics, buf *dibBuffer, font uintptr, text string) (*image.RGBA, float64) {
	t.Helper()
	w, h := float32(buf.width), float32(buf.height)
	gp.fillRect(Rect{0, 0, w, h}, ColorBgCanvas)

	sf := gp.getStringFormat(gpStringAlignNear, false)
	if sf == 0 {
		t.Fatal("getStringFormat returned 0")
	}
	b, owned := gp.getSolidBrush(ColorTextPrimary)
	if b == 0 {
		t.Fatal("getSolidBrush returned 0")
	}
	if owned {
		defer procGdipDeleteBrush.Call(b)
	}

	u16, err := windows.UTF16FromString(text)
	if err != nil {
		t.Fatalf("UTF16FromString: %v", err)
	}
	rf := gpRectF{X: 10, Y: 0, W: w - 20, H: h}
	procGdipDrawString.Call(
		gp.g,
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(len(u16)-1),
		font,
		uintptr(unsafe.Pointer(&rf)),
		sf,
		b,
	)

	img := buf.toRGBA()
	ink := 0.0
	for y := 0; y < buf.height; y++ {
		for x := 0; x < buf.width; x++ {
			c := img.RGBAAt(x, y)
			lum := int(c.R) - 0x12
			if lum > 0 {
				ink += float64(lum) / float64(0xFF-0x12)
			}
		}
	}
	return img, ink
}

func textImageDiffPct(a, b *image.RGBA) float64 {
	bnd := a.Bounds()
	diff, total := 0, 0
	for y := bnd.Min.Y; y < bnd.Max.Y; y++ {
		for x := bnd.Min.X; x < bnd.Max.X; x++ {
			pa := a.RGBAAt(x, y)
			pb := b.RGBAAt(x, y)
			if pa.R > 0x1E || pb.R > 0x1E {
				total++
				if math.Abs(float64(pa.R)-float64(pb.R)) > 16 {
					diff++
				}
			}
		}
	}
	if total == 0 {
		return 0
	}
	return 100.0 * float64(diff) / float64(total)
}

func TestEnsureUIFontFamiliesRubikLoaded(t *testing.T) {
	fams := ensureUIFontFamilies()
	fams2 := ensureUIFontFamilies()
	if fams != fams2 {
		t.Fatalf("ensureUIFontFamilies not idempotent: %+v vs %+v", fams, fams2)
	}

	slots := []struct {
		name      string
		slot      uiFontSlot
		wantStyle int32
	}{
		{"regular", fams.regular, gpFontStyleRegular},
		{"semibold", fams.semibold, gpFontStyleRegular},
		{"bold", fams.bold, gpFontStyleBold},
	}
	for _, tc := range slots {
		t.Run(tc.name, func(t *testing.T) {
			if tc.slot.pfc == 0 || tc.slot.fam == 0 {
				t.Fatalf("%s: expected non-zero pfc/fam, got %+v", tc.name, tc.slot)
			}
			if tc.slot.style != tc.wantStyle {
				t.Errorf("%s: style=%d, want %d", tc.name, tc.slot.style, tc.wantStyle)
			}
			gotName := gdipFamilyName(tc.slot.fam)
			if !strings.Contains(gotName, "Rubik") {
				t.Errorf("%s: GdipGetFamilyName = %q, want substring %q", tc.name, gotName, "Rubik")
			}
		})
	}
	if fams.regular.pfc == fams.semibold.pfc || fams.regular.pfc == fams.bold.pfc || fams.semibold.pfc == fams.bold.pfc {
		t.Fatalf("expected distinct PrivateFontCollection per weight: %+v", fams)
	}

	weightCases := []struct {
		weight  int
		wantFam uintptr
	}{
		{300, fams.regular.fam},
		{400, fams.regular.fam},
		{599, fams.regular.fam},
		{600, fams.semibold.fam},
		{650, fams.semibold.fam},
		{699, fams.semibold.fam},
		{700, fams.bold.fam},
		{800, fams.bold.fam},
	}
	for _, tc := range weightCases {
		if got := selectUIFontSlot(fams, tc.weight).fam; got != tc.wantFam {
			t.Errorf("selectUIFontSlot(%d).fam = %#x, want %#x", tc.weight, got, tc.wantFam)
		}
		f := createEmbeddedUIFont(14, tc.weight)
		if f == 0 {
			t.Fatalf("createEmbeddedUIFont(14, %d) returned 0", tc.weight)
		}
		gotName := gdipFontFamilyName(f)
		procGdipDeleteFont.Call(f)
		if !strings.Contains(gotName, "Rubik") {
			t.Errorf("createEmbeddedUIFont(14, %d) family = %q, want Rubik", tc.weight, gotName)
		}
	}

	if f := createEmbeddedUIFont(0, 400); f != 0 {
		procGdipDeleteFont.Call(f)
		t.Fatalf("createEmbeddedUIFont(0, 400) = %#x, want 0", f)
	}
	if f := createEmbeddedUIFont(-12, 700); f != 0 {
		procGdipDeleteFont.Call(f)
		t.Fatalf("createEmbeddedUIFont(-12, 700) = %#x, want 0", f)
	}
}

func TestRubikCyrillicLatinInkProgressionAndSegoeDiff(t *testing.T) {
	const sampleText = "Работает · 37.221.93.128 · Быстрый тест · Spotify 85 мс"
	const fontPx float32 = 20

	buf, err := newDIBBuffer(640, 64)
	if err != nil {
		t.Fatalf("newDIBBuffer: %v", err)
	}
	defer buf.close()
	gp, err := newGPGraphics(buf.hdcMem, 1.0)
	if err != nil {
		t.Fatalf("newGPGraphics: %v", err)
	}
	defer gp.close()

	weights := []struct {
		name   string
		weight int
	}{
		{"Regular400", 400},
		{"SemiBold600", 600},
		{"Bold700", 700},
	}

	inks := make([]float64, len(weights))
	for i, w := range weights {
		rubikFont := gp.getFont(fontPx, w.weight)
		if rubikFont == 0 {
			t.Fatalf("gp.getFont(%.0f, %d) returned 0", fontPx, w.weight)
		}
		if name := gdipFontFamilyName(rubikFont); !strings.Contains(name, "Rubik") {
			t.Fatalf("gp.getFont(%.0f, %d) resolved to %q, want Rubik", fontPx, w.weight, name)
		}
		rubikImg, ink := renderTextSampleWithFont(t, gp, buf, rubikFont, sampleText)
		inks[i] = ink

		// Verify grayscale AntiAliasGridFit (zero ClearType RGB color fringing on #121212).
		for y := 0; y < buf.height; y++ {
			for x := 0; x < buf.width; x++ {
				c := rubikImg.RGBAAt(x, y)
				if c.R != c.G || c.G != c.B {
					t.Fatalf("%s pixel (%d,%d) has RGB fringing (%d,%d,%d); expected pure grayscale AA", w.name, x, y, c.R, c.G, c.B)
				}
			}
		}

		// Compare against production Segoe UI fallback path at the same weight.
		fallbackFont := gp.createFallbackFont(fontPx, w.weight)
		if fallbackFont == 0 {
			t.Fatalf("gp.createFallbackFont(%.0f, %d) returned 0", fontPx, w.weight)
		}
		fallbackImg, _ := renderTextSampleWithFont(t, gp, buf, fallbackFont, sampleText)
		procGdipDeleteFont.Call(fallbackFont)

		diffPct := textImageDiffPct(rubikImg, fallbackImg)
		t.Logf("Rubik %s: ink=%.1f diffVsFallbackSegoe=%.1f%%", w.name, ink, diffPct)
		if diffPct <= 80.0 {
			t.Errorf("Rubik %s diff vs fallback Segoe UI = %.1f%%, want >80%%", w.name, diffPct)
		}
	}

	t.Logf("Rubik ink progression (Cyrillic+Latin @ %.0fpx): Regular=%.1f < SemiBold=%.1f < Bold=%.1f",
		fontPx, inks[0], inks[1], inks[2])
	if inks[0] <= 100 {
		t.Fatalf("unexpectedly low Regular ink mass: %.1f", inks[0])
	}
	if !(inks[0] < inks[1] && inks[1] < inks[2]) {
		t.Fatalf("expected strictly increasing ink mass Regular < SemiBold < Bold, got %.1f, %.1f, %.1f",
			inks[0], inks[1], inks[2])
	}
}

func makeSyntheticOS2TTF(os2Len int, fsSelection uint16) []byte {
	const headerLen = 12 + 16
	buf := make([]byte, headerLen+os2Len)
	binary.BigEndian.PutUint16(buf[4:6], 1)
	copy(buf[12:16], "OS/2")
	binary.BigEndian.PutUint32(buf[20:24], headerLen)
	binary.BigEndian.PutUint32(buf[24:28], uint32(os2Len))
	if os2Len >= 64 {
		binary.BigEndian.PutUint16(buf[headerLen+62:headerLen+64], fsSelection)
	}
	return buf
}

func TestEmbeddedUIFontFallbackAndTTFParserEdgeCases(t *testing.T) {
	if pfc, fam := loadEmbeddedFontFamily(nil); pfc != 0 || fam != 0 {
		t.Fatalf("loadEmbeddedFontFamily(nil) = (%#x, %#x), want (0, 0)", pfc, fam)
	}
	if pfc, fam := loadEmbeddedFontFamily([]byte{}); pfc != 0 || fam != 0 {
		t.Fatalf("loadEmbeddedFontFamily(empty) = (%#x, %#x), want (0, 0)", pfc, fam)
	}
	if slot := loadEmbeddedUIFontSlot([]byte{}); slot.pfc != 0 || slot.fam != 0 || slot.style != 0 {
		t.Fatalf("loadEmbeddedUIFontSlot(empty) = %+v, want zero slot", slot)
	}
	if slot := loadEmbeddedUIFontSlot([]byte("not-a-ttf-font")); slot.pfc != 0 || slot.fam != 0 {
		t.Fatalf("loadEmbeddedUIFontSlot(invalid) = %+v, want zero handles", slot)
	}

	overflowTTF := make([]byte, 32)
	binary.BigEndian.PutUint16(overflowTTF[4:6], 1)
	copy(overflowTTF[12:16], "OS/2")
	binary.BigEndian.PutUint32(overflowTTF[20:24], 0xFFFF0000)
	binary.BigEndian.PutUint32(overflowTTF[24:28], 0x00020000)

	truncatedDir := make([]byte, 20)
	binary.BigEndian.PutUint16(truncatedDir[4:6], 2)

	cases := []struct {
		name     string
		data     []byte
		wantBold bool
	}{
		{"nil", nil, false},
		{"too_short", []byte{0, 1, 0, 0}, false},
		{"truncated_dir", truncatedDir, false},
		{"overflow_bounds", overflowTTF, false},
		{"short_os2", makeSyntheticOS2TTF(32, os2FSSelectionBold), false},
		{"os2_regular", makeSyntheticOS2TTF(68, 0x00C0), false},
		{"os2_bold", makeSyntheticOS2TTF(68, 0x00A0), true},
		{"embedded_rubik_regular", uiFontRegularTTF, false},
		{"embedded_rubik_semibold", uiFontSemiBoldTTF, false},
		{"embedded_rubik_bold", uiFontBoldTTF, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ttfHasOS2BoldBit(tc.data); got != tc.wantBold {
				t.Errorf("ttfHasOS2BoldBit(%s) = %v, want %v", tc.name, got, tc.wantBold)
			}
		})
	}
	if got := parseTTFTable(uiFontRegularTTF, "OS"); got != nil {
		t.Errorf("parseTTFTable with 2-byte tag returned non-nil len=%d", len(got))
	}

	// Verify embeddedFontStyle safely falls back to Regular when GdipIsStyleAvailable reports unavailable.
	if style := embeddedFontStyle(makeSyntheticOS2TTF(68, os2FSSelectionBold), 0); style != gpFontStyleRegular {
		t.Errorf("embeddedFontStyle(bold-bit on unavailable family) = %d, want %d", style, gpFontStyleRegular)
	}
}

func TestTextRenderingHintAntiAliasGridFitPreserved(t *testing.T) {
	buf, err := newDIBBuffer(320, 48)
	if err != nil {
		t.Fatalf("newDIBBuffer: %v", err)
	}
	defer buf.close()
	gp, err := newGPGraphics(buf.hdcMem, 1.0)
	if err != nil {
		t.Fatalf("newGPGraphics: %v", err)
	}
	defer gp.close()

	procGetHint := modGdiplus.NewProc("GdipGetTextRenderingHint")
	var hint int32
	procGetHint.Call(gp.g, uintptr(unsafe.Pointer(&hint)))
	if hint != gpTextRenderingAntiAliasGridFit {
		t.Fatalf("newGPGraphics text rendering hint = %d, want %d (AntiAliasGridFit)", hint, gpTextRenderingAntiAliasGridFit)
	}

	gp.drawBrandWordmark(Rect{10, 6, 220, 28})
	hint = -1
	procGetHint.Call(gp.g, uintptr(unsafe.Pointer(&hint)))
	if hint != gpTextRenderingAntiAliasGridFit {
		t.Fatalf("post-drawBrandWordmark text rendering hint = %d, want %d (must not revert to ClearType)", hint, gpTextRenderingAntiAliasGridFit)
	}
}

func TestRubikAllLabelsFitLayoutRects(t *testing.T) {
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

	prevLang := i18n.Current()
	defer i18n.Set(prevLang)

	snap := sampleRichSnapshot()
	snap.LatestReleaseTag = "v2.3.5"
	snap.HasPending = true
	emptySnap := snap
	emptySnap.Servers = nil
	layOv := ComputeLayout(snap, TabOverview, 0)
	laySrv := ComputeLayout(snap, TabServers, 0)
	laySrvEmpty := ComputeLayout(emptySnap, TabServers, 0)
	laySet := ComputeLayout(snap, TabSettings, 0)

	if laySrv.ServersRescanBtn.W <= 0 || laySrv.ServersRescanBtn.H <= 0 {
		t.Fatalf("populated Servers tab ServersRescanBtn must have non-zero bounds, got %+v", laySrv.ServersRescanBtn)
	}
	colRightEdge := laySrv.ServersHeader.X + laySrv.ServersHeader.W - 22
	if colRightEdge > laySrv.ServersRescanBtn.X {
		t.Fatalf("Servers columns right edge %.1f collides with ServersRescanBtn.X %.1f", colRightEdge, laySrv.ServersRescanBtn.X)
	}

	type labelCheck struct {
		name      string
		text      string
		fontSize  float32
		weight    int
		availW    float32
		extraIcon float32
	}

	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangRU} {
		i18n.Set(lang)
		badgeW := gp.measureTextWidth("10", FontSizeBadge, 700) + 10
		if badgeW < 18 {
			badgeW = 18
		}
		checks := []labelCheck{
			{"version_pill", "v2.3.5", FontSizeBadge, 700, layOv.VersionPill.W, 0},
			{"lang_pill", i18n.T("flyout.lang_code"), FontSizeBadge, 700, layOv.LangPill.W, 0},
			{"tab_overview", i18n.T("flyout.tab.overview"), FontSizeTab, 700, layOv.TabRects[0].W, 0},
			{"tab_servers_with_badge", i18n.T("flyout.tab.servers"), FontSizeTab, 700, layOv.TabRects[1].W, 6 + badgeW},
			{"tab_settings", i18n.T("flyout.tab.settings"), FontSizeTab, 700, layOv.TabRects[2].W, 0},
			{"update_btn", i18n.T("flyout.update.btn"), FontSizeBody, 700, layOv.UpdateApplyBtn.W, 0},
			{"pending_apply", i18n.T("flyout.pending.apply"), FontSizeBody, 700, layOv.PendingApplyBtn.W, 0},
			{"cta_scan", i18n.T("flyout.cta.scan"), FontSizeCTA, 700, layOv.PrimaryCTA.W, 24},
			{"cta_scanning", i18n.T("flyout.cta.scanning"), FontSizeCTA, 700, layOv.PrimaryCTA.W, 24},
			{"cta_success", i18n.T("flyout.cta.success"), FontSizeCTA, 700, layOv.PrimaryCTA.W, 24},
			{"cta_error", i18n.T("flyout.cta.error"), FontSizeCTA, 700, layOv.PrimaryCTA.W, 24},
			{"quick_check", i18n.T("flyout.btn.quick_check"), FontSizeBody, 600, layOv.QuickCheckBtn.W, 20},
			{"quick_checking", i18n.T("flyout.quick.checking"), FontSizeBody, 600, layOv.QuickCheckBtn.W, 20},
			{"quick_ok", i18n.Tf("flyout.quick.ok", 185), FontSizeBody, 700, layOv.QuickCheckBtn.W, 20},
			{"quick_fail", i18n.T("flyout.quick.fail"), FontSizeBody, 700, layOv.QuickCheckBtn.W, 20},
			{"restart_spotify", i18n.T("flyout.btn.restart_spotify"), FontSizeBody, 600, layOv.RestartSpotifyBtn.W, 20},
			{"activity_open_log", i18n.T("flyout.activity.open_log"), FontSizeTimestamp, 600, layOv.ActivityOpenLog.W - 16, 15},
			{"servers_columns", i18n.T("flyout.servers.columns"), FontSizeTimestamp, 400, laySrv.ServersHeader.W - 200 - 22, 0},
			{"servers_scanning_title", i18n.T("flyout.servers.scanning_title"), FontSizeBrandTitle, 700, 336, 0},
			{"servers_scanning_hint", i18n.T("flyout.servers.scanning_hint"), FontSizeBody, 400, 304 * 2, 0},
			{"servers_empty_cta", i18n.T("flyout.servers.empty_cta"), FontSizeCTA, 700, laySrvEmpty.ServersEmptyCTA.W, 0},
			{"settings_watchdog", i18n.T("flyout.settings.watchdog"), FontSizeBody, 400, 280, 0},
			{"settings_pause", i18n.T("flyout.settings.pause"), FontSizeBody, 400, 280, 0},
			{"settings_auto_restart", i18n.T("flyout.settings.auto_restart"), FontSizeBody, 400, 280, 0},
			{"settings_notifications", i18n.T("flyout.settings.notifications"), FontSizeBody, 400, 280, 0},
			{"settings_autostart", i18n.T("flyout.settings.autostart"), FontSizeBody, 400, 280, 0},
			{"settings_auto_update", i18n.T("flyout.settings.auto_update"), FontSizeBody, 400, 280, 0},
			{"hosts_title", i18n.T("flyout.settings.hosts_title"), FontSizeSystemRowTitle, 500, 120, 0},
			{"hosts_sub", i18n.T("flyout.settings.hosts_sub"), FontSizeBadge, 400, 120, 0},
			{"admin_title", i18n.T("flyout.settings.admin_title"), FontSizeSystemRowTitle, 500, 224, 0},
			{"admin_sub_active", i18n.T("flyout.settings.admin_sub_active"), FontSizeBadge, 400, 224, 0},
			{"admin_sub_required", i18n.T("flyout.settings.admin_sub_required"), FontSizeBadge, 400, 224, 0},
			{"remove_hosts", i18n.T("flyout.settings.remove_hosts"), FontSizeSystemChip, 500, laySet.RemoveHostsBtn.W - 16, SystemChipIconSize + SystemChipIconGap},
			{"restore_hosts", i18n.T("flyout.settings.restore_hosts"), FontSizeSystemChip, 500, laySet.RestoreHostsBtn.W - 16, SystemChipIconSize + SystemChipIconGap},
			{"elevate", i18n.T("flyout.settings.elevate"), FontSizeSystemChip, 600, laySet.ElevateBtn.W - 16, SystemChipIconSize + SystemElevIconGap},
			{"admin_active", i18n.T("flyout.settings.admin_active"), FontSizeBody, 500, 104, 12},
			{"util_folder", i18n.T("flyout.settings.folder"), FontSizeBody, 600, laySet.UtilFolderBtn.W - 2*UtilMinPadX, UtilIconSize + UtilIconGap},
			{"util_log", i18n.T("flyout.settings.log"), FontSizeBody, 600, laySet.UtilLogBtn.W - 2*UtilMinPadX, UtilIconSize + UtilIconGap},
			{"util_update", i18n.T("flyout.settings.update"), FontSizeBody, 600, laySet.UtilUpdateBtn.W - 2*UtilMinPadX, UtilIconSize + UtilIconGap},
			{"util_quit", i18n.T("flyout.settings.quit"), FontSizeBody, 600, laySet.UtilQuitBtn.W - 2*UtilMinPadX, UtilIconSize + UtilIconGap},
		}
		for _, tc := range checks {
			t.Run(string(lang)+"/"+tc.name, func(t *testing.T) {
				tw := gp.measureTextWidth(tc.text, tc.fontSize, tc.weight)
				needed := tw + tc.extraIcon
				if needed > tc.availW {
					t.Errorf("%s (%q): measured %.1fpx (+icon %.1fpx = %.1fpx) overflows avail %.1fpx",
						tc.name, tc.text, tw, tc.extraIcon, needed, tc.availW)
				}
			})
		}
		t.Run(string(lang)+"/servers_scanning_hint_wrap", func(t *testing.T) {
			words := strings.Fields(i18n.T("flyout.servers.scanning_hint"))
			lines, cur := 1, ""
			for _, w := range words {
				cand := w
				if cur != "" {
					cand = cur + " " + w
				}
				if gp.measureTextWidth(cand, FontSizeBody, 400) <= 304 {
					cur = cand
					continue
				}
				if cur == "" {
					t.Fatalf("word %q alone overflows 304px wrap box", w)
				}
				lines++
				cur = w
			}
			if lines > 2 {
				t.Errorf("servers_scanning_hint wraps to %d lines (>2) in 304px box", lines)
			}
		})
	}
}
