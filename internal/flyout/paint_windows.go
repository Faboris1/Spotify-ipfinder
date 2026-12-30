//go:build windows

package flyout

import (
	"fmt"
	"image"
	"math"
	"strconv"
	"time"
	"unsafe"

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
	width  int
	height int
}

func newDIBBuffer(w, h int) (*dibBuffer, error) {
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("invalid DIB size %dx%d", w, h)
	}
	hdc, _, _ := procCreateCompatibleDC.Call(0)
	if hdc == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	var bmi bitmapInfo
	bmi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bmi.BmiHeader))
	bmi.BmiHeader.BiWidth = int32(w)
	bmi.BmiHeader.BiHeight = -int32(h) // top-down
	bmi.BmiHeader.BiPlanes = 1
	bmi.BmiHeader.BiBitCount = 32
	bmi.BmiHeader.BiCompression = biRGB

	var bits unsafe.Pointer
	hbmp, _, _ := procCreateDIBSection.Call(
		hdc,
		uintptr(unsafe.Pointer(&bmi)),
		0,
		uintptr(unsafe.Pointer(&bits)),
		0,
		0,
	)
	if hbmp == 0 || bits == nil {
		if hbmp != 0 {
			procDeleteObject.Call(hbmp)
		}
		procDeleteDC.Call(hdc)
		return nil, fmt.Errorf("CreateDIBSection failed")
	}
	oldBmp, _, _ := procSelectObject.Call(hdc, hbmp)
	return &dibBuffer{
		hdcMem: hdc,
		hbmp:   hbmp,
		oldBmp: oldBmp,
		bits:   bits,
		width:  w,
		height: h,
	}, nil
}

func (d *dibBuffer) close() {
	if d == nil {
		return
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
}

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

// RenderSnapshotImage renders a single crisp offscreen DIB frame of snap on the
// given tab at dpi (e.g. 96, 144, 192) into an *image.RGBA (for tests & PNG visual QA).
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

func paintFlyoutToDC(hdcDest uintptr, w, h int, scale float64, s *State, now time.Time) error {
	buf, err := newDIBBuffer(w, h)
	if err != nil {
		return err
	}
	defer buf.close()
	if err := paintStateToDC(buf.hdcMem, scale, s, now); err != nil {
		return err
	}
	procBitBlt.Call(hdcDest, 0, 0, uintptr(w), uintptr(h), buf.hdcMem, 0, 0, srcCopy)
	return nil
}

func paintStateToDC(hdc uintptr, scale float64, s *State, now time.Time) error {
	gp, err := newGPGraphics(hdc, scale)
	if err != nil {
		return err
	}
	defer gp.close()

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
	return nil
}

func paintHeader(gp *gpGraphics, s *State, lay Layout) {
	accent := statusColor(s.Snap.State)
	if s.Snap.State == "scanning" {
		cx := lay.StatusEmblem.X + lay.StatusEmblem.W/2
		cy := lay.StatusEmblem.Y + lay.StatusEmblem.H/2
		gp.fillEllipse(cx, cy, 14, 14, ColorBgCanvas)
		drawIconEQ(gp, cx, cy, 16, ColorBrandGreenHover, s.Anim.EQBars())
	} else {
		drawIconStatusEmblem(gp, lay.StatusEmblem, accent)
	}

	gp.drawText("Spotify-ipfinder", lay.BrandTitle, FontSizeBrandTitle, 700, ColorTextPrimary, gpStringAlignNear)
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
			bg = LerpARGB(bg, 0xFF332816, hover)
		} else {
			bg = LerpARGB(bg, ColorBgElevatedHover, hover)
		}
	}
	r := scaleRectCenter(lay.VersionPill, s.Anim.PressScale(ControlVersionPill))
	gp.fillRoundRect(r, RadiusHeaderPill, bg)
	if border != 0 {
		gp.strokeRoundRect(r, RadiusHeaderPill, border, 1.0)
	}
	ver := s.Snap.Version
	if ver == "" {
		ver = "2.2.0"
	}
	if ver[0] != 'v' && ver[0] != 'V' {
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
	workingCount := len(WorkingServers(s.Snap))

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
	gap := float32(5)
	total := lw + gap + bw
	startX := tr.X + (tr.W-total)/2
	gp.drawText(label, Rect{startX, tr.Y, lw + 2, tr.H}, FontSizeTab, weight, fg, gpStringAlignNear)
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
	case "needs_apply":
		return i18n.T("flyout.status.pending")
	case "ok", "scanning", "suspect", "pending", "offline", "paused", "cooldown", "error", "starting":
		return i18n.T("flyout.status." + state)
	default:
		return i18n.T("flyout.status.starting")
	}
}

func drawFocusIfFocused(gp *gpGraphics, s *State, id ControlID, r Rect, radius float32, onGreen bool) {
	if !s.FocusVisible || s.Focused != id {
		return
	}
	alpha := s.Anim.FocusAlpha.Current
	if alpha <= 0.01 {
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
	return Rect{
		X: r.X + (r.W-nw)/2,
		Y: r.Y + (r.H-nh)/2,
		W: nw,
		H: nh,
	}
}
