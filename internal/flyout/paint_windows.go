//go:build windows

package flyout

import (
	"fmt"
	"math"
	"runtime"
	"strconv"
	"time"
	"unsafe"

	"github.com/Faboris1/Spotify-ipfinder/internal/brand"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

const (
	biRGB   = 0
	srcCopy = 0x00CC0020
)

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type bitmapInfo struct {
	BmiHeader bitmapInfoHeader
	BmiColors [1]uint32
}

type dibBuffer struct {
	hdcMem uintptr
	hbmp   uintptr
	oldBmp uintptr
	bits   unsafe.Pointer
	gp     *gpGraphics
	width  int
	height int
}

func newTopDownBitmapInfo(w, h int) bitmapInfo {
	var bmi bitmapInfo
	bmi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bmi.BmiHeader))
	bmi.BmiHeader.BiWidth = int32(w)
	bmi.BmiHeader.BiHeight = -int32(h) // top-down
	bmi.BmiHeader.BiPlanes = 1
	bmi.BmiHeader.BiBitCount = 32
	bmi.BmiHeader.BiCompression = biRGB
	return bmi
}

func newDIBBuffer(w, h int) (*dibBuffer, error) {
	if w <= 0 || h <= 0 || w > 8192 || h > 8192 {
		return nil, fmt.Errorf("invalid DIB size %dx%d", w, h)
	}
	hdc, _, _ := procCreateCompatibleDC.Call(0)
	if hdc == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	bmi := newTopDownBitmapInfo(w, h)
	var bits unsafe.Pointer
	hbmp, _, _ := procCreateDIBSection.Call(hdc, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	runtime.KeepAlive(&bmi)
	runtime.KeepAlive(&bits)
	if hbmp == 0 || bits == nil {
		if hbmp != 0 {
			procDeleteObject.Call(hbmp)
		}
		procDeleteDC.Call(hdc)
		return nil, fmt.Errorf("CreateDIBSection failed")
	}
	oldBmp, _, _ := procSelectObject.Call(hdc, hbmp)
	if oldBmp == 0 || oldBmp == ^uintptr(0) {
		procDeleteObject.Call(hbmp)
		procDeleteDC.Call(hdc)
		return nil, fmt.Errorf("SelectObject failed")
	}
	return &dibBuffer{hdcMem: hdc, hbmp: hbmp, oldBmp: oldBmp, bits: bits, width: w, height: h}, nil
}

func (d *dibBuffer) close() {
	if d == nil {
		return
	}
	if d.gp != nil {
		d.gp.close()
		d.gp = nil
	}
	if d.oldBmp != 0 && d.hdcMem != 0 {
		procSelectObject.Call(d.hdcMem, d.oldBmp)
		d.oldBmp = 0
	}
	if d.hbmp != 0 {
		procDeleteObject.Call(d.hbmp)
		d.hbmp = 0
	}
	if d.hdcMem != 0 {
		procDeleteDC.Call(d.hdcMem)
		d.hdcMem = 0
	}
	d.bits = nil
	d.width = 0
	d.height = 0
}

func (d *dibBuffer) paint(scale float64, s *State, now time.Time) error {
	if d == nil || s == nil {
		return nil
	}
	if d.gp == nil || math.Abs(d.gp.scale-scale) > 0.001 {
		if d.gp != nil {
			d.gp.close()
			d.gp = nil
		}
		gp, err := newGPGraphics(d.hdcMem, scale)
		if err != nil {
			return err
		}
		d.gp = gp
	}
	d.gp.alphaMul = 1
	paintWithGraphics(d.gp, s, now)
	return nil
}

func paintWithGraphics(gp *gpGraphics, s *State, now time.Time) {
	lay := s.Layout()
	gp.fillRect(lay.Window, ColorBgCanvas)
	paintHeader(gp, s, lay)
	paintTabBar(gp, s, lay)

	prevAlpha := gp.alphaMul
	gp.alphaMul = Clamp01(s.Anim.TabFade.Current)
	slideX := float32(s.Anim.TabSlideX.Current)
	switch s.ActiveTab {
	case TabOverview:
		paintOverviewTab(gp, s, lay, slideX, now)
	case TabServers:
		paintServersTab(gp, s, lay, slideX)
	case TabSettings:
		paintSettingsTab(gp, s, lay, slideX)
	}
	gp.alphaMul = prevAlpha

	// Crisp 1px inset border for Win10 fallback and sharp dark edge separation.
	gp.strokeRoundRect(Rect{0.5, 0.5, LogicalWidth - 1, LogicalHeight - 1}, RadiusWindow, ColorBorderSubtle, 1.0)
}

func paintHeader(gp *gpGraphics, s *State, lay Layout) {
	if s.Snap.State == "scanning" {
		if s.Anim.ReducedMotion {
			drawIconStatusEmblem(gp, lay.StatusEmblem, brand.StatusScan)
		} else {
			drawIconSignalWaveScan(gp, lay.StatusEmblem, s.Anim.EQTime)
		}
	} else {
		drawIconStatusEmblem(gp, lay.StatusEmblem, brandStatusForState(s.Snap.State))
	}

	gp.drawBrandWordmark(lay.BrandTitle)
	paintVersionPill(gp, s, lay)
	paintLangPill(gp, s, lay)
	paintCloseButton(gp, s, lay)
}

func paintVersionPill(gp *gpGraphics, s *State, lay Layout) {
	hasUpd := s.Snap.LatestReleaseTag != ""
	hover := s.Anim.HoverAlpha(ControlVersionPill)
	bg := ColorBgElevated
	border := uint32(0)
	fg := ColorTextSecondary
	if hasUpd {
		bg = ColorBgPendingTint
		border = ColorPendingBorder
		fg = ColorWarnAmber
	}
	if hover > 0.01 {
		if hasUpd {
			bg = LerpARGB(bg, ColorVersionHoverUpd, hover)
		} else {
			bg = LerpARGB(bg, ColorBgElevatedHover, hover)
		}
	}
	r := scaleRectCenter(lay.VersionPill, s.Anim.PressScale(ControlVersionPill))
	if border != 0 {
		gp.fillAndStrokeRoundRect(r, RadiusHeaderPill, bg, border, 1.0)
	} else {
		gp.fillRoundRect(r, RadiusHeaderPill, bg)
	}
	ver := s.Snap.Version
	if ver == "" {
		ver = "dev"
	} else if ver[0] != 'v' && ver[0] != 'V' {
		ver = "v" + ver
	}
	gp.drawText(ver, r, FontSizeBadge, 700, fg, gpStringAlignCenter)
	drawFocusIfFocused(gp, s, ControlVersionPill, r, RadiusHeaderPill, false)
}

func paintLangPill(gp *gpGraphics, s *State, lay Layout) {
	hover := s.Anim.HoverAlpha(ControlLangPill)
	bg := LerpARGB(ColorBgElevated, ColorBgElevatedHover, hover)
	r := scaleRectCenter(lay.LangPill, s.Anim.PressScale(ControlLangPill))
	gp.fillRoundRect(r, RadiusHeaderPill, bg)
	lang := s.Snap.Lang
	if lang == "" {
		lang = i18n.T("flyout.lang_code")
	}
	gp.drawText(lang, r, FontSizeBadge, 700, ColorTextSecondary, gpStringAlignCenter)
	drawFocusIfFocused(gp, s, ControlLangPill, r, RadiusHeaderPill, false)
}

func paintCloseButton(gp *gpGraphics, s *State, lay Layout) {
	hover := s.Anim.HoverAlpha(ControlClose)
	r := scaleRectCenter(lay.CloseBtn, s.Anim.PressScale(ControlClose))
	if hover > 0.01 {
		gp.fillRoundRect(r, RadiusCloseBtn, LerpARGB(ColorBgCanvas, ColorBgElevated, hover))
	}
	fg := LerpARGB(ColorTextSecondary, ColorTextPrimary, hover)
	drawIconClose(gp, r.X+r.W/2, r.Y+r.H/2, 12, fg)
	drawFocusIfFocused(gp, s, ControlClose, r, RadiusCloseBtn, false)
}

func paintTabBar(gp *gpGraphics, s *State, lay Layout) {
	gp.drawLine(0, PersistentChromeHeight-0.5, LogicalWidth, PersistentChromeHeight-0.5, ColorBorderSubtle, 1.0, false)
	labels := [3]string{
		i18n.T("flyout.tab.overview"),
		i18n.T("flyout.tab.servers"),
		i18n.T("flyout.tab.settings"),
	}
	ids := [3]ControlID{ControlTabOverview, ControlTabServers, ControlTabSettings}
	workingCount := s.workingCount

	for i := 0; i < 3; i++ {
		tr := lay.TabRects[i]
		active := s.ActiveTab == Tab(i)
		hover := s.Anim.HoverAlpha(ids[i])
		fg := ColorTextSecondary
		weight := 600
		if active {
			fg = ColorTextPrimary
			weight = 700
		} else if hover > 0.01 {
			fg = LerpARGB(ColorTextSecondary, ColorTextPrimary, hover*0.7)
		}
		if i == 1 && workingCount > 0 {
			paintTabWithBadge(gp, tr, labels[i], workingCount, fg, weight, active)
		} else {
			gp.drawText(labels[i], tr, FontSizeTab, weight, fg, gpStringAlignCenter)
		}
		drawFocusIfFocused(gp, s, ids[i], tr.Inset(6, 5), RadiusInner, false)
	}

	indX := float32(s.Anim.TabIndX.Current)
	indW := float32(s.Anim.TabIndW.Current)
	indRect := Rect{indX, PersistentChromeHeight - TabIndicatorHeight, indW, TabIndicatorHeight}
	gp.fillRoundRect(indRect, RadiusIndicator, ColorBrandGreen)
}

func paintTabWithBadge(gp *gpGraphics, tr Rect, label string, count int, fg uint32, weight int, active bool) {
	badgeText := strconv.Itoa(count)
	lw := gp.measureTextWidth(label, FontSizeTab, weight)
	bw := gp.measureTextWidth(badgeText, FontSizeBadge, 700) + 10
	if bw < 18 {
		bw = 18
	}
	gap := float32(6)
	total := lw + gap + bw
	startX := tr.X + (tr.W-total)/2
	gp.drawText(label, Rect{startX, tr.Y, lw + 4, tr.H}, FontSizeTab, weight, fg, gpStringAlignNear)
	badgeBg := ColorBgElevated
	badgeFg := ColorTextSecondary
	if active {
		badgeBg = ColorBgActiveTint
		badgeFg = ColorBrandGreenHover
	}
	by := tr.Y + (tr.H-16)/2
	br := Rect{startX + lw + gap, by, bw, 16}
	gp.fillRoundRect(br, 8, badgeBg)
	gp.drawText(badgeText, br, FontSizeBadge, 700, badgeFg, gpStringAlignCenter)
}

func statusColor(state string) uint32 {
	switch state {
	case "ok":
		return ColorBrandGreen
	case "scanning":
		return ColorBrandGreenHover
	case "suspect", "pending", "needs_apply", "offline", "cooldown":
		return ColorWarnAmber
	case "error":
		return ColorErrorRed
	case "paused":
		return ColorTextSecondary
	default:
		return ColorTextMuted
	}
}

func statusLabel(state string) string {
	switch state {
	case "ok":
		return i18n.T("flyout.status.ok")
	case "scanning":
		return i18n.T("flyout.status.scanning")
	case "suspect":
		return i18n.T("flyout.status.suspect")
	case "pending", "needs_apply":
		return i18n.T("flyout.status.pending")
	case "offline":
		return i18n.T("flyout.status.offline")
	case "paused":
		return i18n.T("flyout.status.paused")
	case "cooldown":
		return i18n.T("flyout.status.cooldown")
	case "error":
		return i18n.T("flyout.status.error")
	default:
		return i18n.T("flyout.status.starting")
	}
}

func centeredIconLabelX(gp *gpGraphics, r Rect, label string, weight int) (float32, float32) {
	tw := gp.measureTextWidth(label, FontSizeBody, weight)
	startX := r.X + (r.W-(14+6+tw))/2
	if minX := r.X + 10; startX < minX {
		startX = minX
	}
	return startX, tw
}

func drawCenteredIconLabel(gp *gpGraphics, r Rect, label string, size float32, weight int, fg uint32, iconSize, iconGap, minPadX float32, drawIcon func(cx, cy float32)) {
	tw := gp.measureTextWidth(label, size, weight)
	startX := r.X + (r.W-(iconSize+iconGap+tw))/2
	if minX := r.X + minPadX; startX < minX {
		startX = minX
	}
	drawIcon(startX+iconSize/2, r.Y+r.H/2)
	tx := startX + iconSize + iconGap
	maxW := min32(tw+4, r.X+r.W-tx-4)
	if maxW < 0 {
		maxW = 0
	}
	gp.drawText(label, Rect{tx, r.Y, maxW, r.H}, size, weight, fg, gpStringAlignNear)
}

func drawFocusIfFocused(gp *gpGraphics, s *State, id ControlID, r Rect, radius float32, onGreen bool) {
	if !s.FocusVisible || s.Focused != id {
		return
	}
	alpha := s.Anim.FocusAlpha.Current
	if alpha <= 0.01 {
		if s.Anim.FocusAlpha.Active {
			return
		}
		alpha = 1
	}
	ringColor := ColorFocusRing
	if onGreen {
		ringColor = ColorFocusRingOnGreen
	}
	prev := gp.alphaMul
	gp.alphaMul = prev * alpha
	outer := Rect{r.X - 2, r.Y - 2, r.W + 4, r.H + 4}
	gp.strokeRoundRect(outer, radius+2, ringColor, 2.0)
	gp.alphaMul = prev
}

func shiftRect(r Rect, dx, dy float32) Rect {
	return Rect{r.X + dx, r.Y + dy, r.W, r.H}
}

func scaleRectCenter(r Rect, scale float64) Rect {
	if scale >= 0.999 && scale <= 1.001 {
		return r
	}
	sf := float32(scale)
	nw := r.W * sf
	nh := r.H * sf
	return Rect{X: r.X + (r.W-nw)/2, Y: r.Y + (r.H-nh)/2, W: nw, H: nh}
}
