//go:build windows

package flyout

import (
	"math"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

func paintSettingsTab(gp *gpGraphics, s *State, lay Layout, dx float32) {
	paintTogglesCard(gp, s, lay, dx)
	paintSystemCard(gp, s, lay, dx)
	paintUtilityBar(gp, s, lay, dx)
}

func paintTogglesCard(gp *gpGraphics, s *State, lay Layout, dx float32) {
	card := shiftRect(lay.TogglesCard, dx, 0)
	gp.fillRoundRect(card, RadiusCard, ColorBgCard)
	gp.strokeRoundRect(card, RadiusCard, ColorBorderSubtle, 1.0)

	ids := [SettingsToggleCount]ControlID{
		ControlToggleWatchdog, ControlTogglePause, ControlToggleAutoRestart,
		ControlToggleNotifications, ControlToggleAutostart, ControlToggleAutoUpdate,
	}
	labels := [SettingsToggleCount]string{
		i18n.T("flyout.settings.watchdog"),
		i18n.T("flyout.settings.pause"),
		i18n.T("flyout.settings.auto_restart"),
		i18n.T("flyout.settings.notifications"),
		i18n.T("flyout.settings.autostart"),
		i18n.T("flyout.settings.auto_update"),
	}
	for i := 0; i < SettingsToggleCount; i++ {
		rr := shiftRect(lay.ToggleRows[i], dx, 0)
		hover := s.Anim.HoverAlpha(ids[i])
		if hover > 0.01 {
			gp.fillRoundRect(rr, RadiusInner, LerpARGB(ColorBgCard, ColorBgRowHover, hover))
		}
		gp.drawText(labels[i], Rect{rr.X + 12, rr.Y, 280, rr.H}, FontSizeBody, 400, ColorTextPrimary, gpStringAlignNear)
		paintSwitch(gp, s, i, shiftRect(lay.ToggleSwitches[i], dx, 0))
		if i < SettingsToggleCount-1 {
			gp.drawLine(card.X+12, rr.Y+rr.H, card.X+card.W-12, rr.Y+rr.H, ColorBorderInner, 1.0, false)
		}
		drawFocusIfFocused(gp, s, ids[i], rr.Inset(2, 2), RadiusInner, false)
	}
}

func paintSwitch(gp *gpGraphics, s *State, idx int, r Rect) {
	pos := Clamp01(s.Anim.SwitchPos[idx].Current)
	trackCol := LerpARGB(ColorBgElevated, ColorBrandGreen, pos)
	gp.fillRoundRect(r, RadiusToggle, trackCol)
	if pos < 0.99 {
		borderA := uint32(math.Round((1 - pos) * 255))
		borderCol := (borderA << 24) | (ColorBorderControl & 0x00FFFFFF)
		gp.strokeRoundRect(r, RadiusToggle, borderCol, 1.0)
	}
	tw := float32(s.Anim.SwitchSquashWidth(idx))
	txOff := float32(Lerp(float64(SwitchThumbOffX), float64(SwitchThumbOnX), pos))
	tx := r.X + txOff - (tw-SwitchThumbSize)/2
	if tx < r.X+2 {
		tx = r.X + 2
	}
	if tx+tw > r.X+r.W-2 {
		tx = r.X + r.W - 2 - tw
	}
	thumbCol := LerpARGB(ColorTextSecondary, ColorTextOnAccent, pos)
	gp.fillRoundRect(Rect{tx, r.Y + 3, tw, SwitchThumbSize}, SwitchThumbSize/2, thumbCol)
}

func centeredIconLabelX(gp *gpGraphics, r Rect, label string, weight int) (float32, float32) {
	tw := gp.measureTextWidth(label, FontSizeBody, weight)
	startX := r.X + (r.W-(14+6+tw))/2
	if minX := r.X + 10; startX < minX {
		startX = minX
	}
	return startX, tw
}

func paintSystemCard(gp *gpGraphics, s *State, lay Layout, dx float32) {
	card := shiftRect(lay.SystemCard, dx, 0)
	gp.fillRoundRect(card, RadiusCard, ColorBgCard)
	gp.strokeRoundRect(card, RadiusCard, ColorBorderSubtle, 1.0)
	gp.drawText(i18n.T("flyout.settings.system_header"), Rect{card.X + 12, card.Y + 10, 260, 16}, FontSizeSectionCap, 700, ColorTextMuted, gpStringAlignNear)

	rem := scaleRectCenter(shiftRect(lay.RemoveHostsBtn, dx, 0), s.Anim.PressScale(ControlRemoveHosts))
	remH := s.Anim.HoverAlpha(ControlRemoveHosts)
	gp.fillRoundRect(rem, RadiusInner, LerpARGB(ColorBgElevated, ColorBgElevatedHover, remH))
	remFg := LerpARGB(ColorTextSecondary, ColorTextPrimary, remH)
	remLbl := i18n.T("flyout.settings.remove_hosts")
	remX, remW := centeredIconLabelX(gp, rem, remLbl, 600)
	drawIconTrash(gp, remX+7, rem.Y+rem.H/2, 14, remFg)
	gp.drawText(remLbl, Rect{remX + 20, rem.Y, min32(remW+4, rem.X+rem.W-(remX+20)-6), rem.H}, FontSizeBody, 600, remFg, gpStringAlignNear)
	drawFocusIfFocused(gp, s, ControlRemoveHosts, rem, RadiusInner, false)

	res := scaleRectCenter(shiftRect(lay.RestoreHostsBtn, dx, 0), s.Anim.PressScale(ControlRestoreHosts))
	resH := s.Anim.HoverAlpha(ControlRestoreHosts)
	gp.fillRoundRect(res, RadiusInner, LerpARGB(ColorBgElevated, ColorBgErrorTint, resH))
	if resH > 0.01 {
		bA := uint32(math.Round(resH * 255))
		gp.strokeRoundRect(res, RadiusInner, (bA<<24)|(ColorErrorRed&0x00FFFFFF), 1.0)
	}
	resFg := LerpARGB(ColorTextSecondary, ColorErrorRed, resH)
	resLbl := i18n.T("flyout.settings.restore_hosts")
	resX, resW := centeredIconLabelX(gp, res, resLbl, 600)
	drawIconUndoRestore(gp, resX+7, res.Y+res.H/2, 14, resFg)
	gp.drawText(resLbl, Rect{resX + 20, res.Y, min32(resW+4, res.X+res.W-(resX+20)-6), res.H}, FontSizeBody, 600, resFg, gpStringAlignNear)
	drawFocusIfFocused(gp, s, ControlRestoreHosts, res, RadiusInner, false)

	elev := shiftRect(lay.ElevateBtn, dx, 0)
	if !s.Snap.IsAdmin {
		elev = scaleRectCenter(elev, s.Anim.PressScale(ControlElevate))
		eH := s.Anim.HoverAlpha(ControlElevate)
		gp.fillRoundRect(elev, RadiusInner, LerpARGB(ColorBgPendingTint, 0xFF332816, eH))
		gp.strokeRoundRect(elev, RadiusInner, ColorPendingBorder, 1.0)
		eLbl := i18n.T("flyout.settings.elevate")
		eX, eW := centeredIconLabelX(gp, elev, eLbl, 600)
		drawIconShield(gp, eX+7, elev.Y+elev.H/2, 14, ColorWarnAmber, false)
		gp.drawText(eLbl, Rect{eX + 20, elev.Y, min32(eW+4, elev.X+elev.W-(eX+20)-6), elev.H}, FontSizeBody, 600, ColorWarnAmber, gpStringAlignNear)
		drawFocusIfFocused(gp, s, ControlElevate, elev, RadiusInner, false)
	} else {
		gp.fillRoundRect(elev, RadiusInner, ColorAdminRowTint)
		aLbl := i18n.T("flyout.settings.admin_active")
		aX, aW := centeredIconLabelX(gp, elev, aLbl, 600)
		drawIconShield(gp, aX+7, elev.Y+elev.H/2, 14, ColorBrandGreen, true)
		gp.drawText(aLbl, Rect{aX + 20, elev.Y, min32(aW+4, elev.X+elev.W-(aX+20)-6), elev.H}, FontSizeBody, 600, ColorBrandGreenHover, gpStringAlignNear)
	}
}

func paintUtilityBar(gp *gpGraphics, s *State, lay Layout, dx float32) {
	dock := shiftRect(lay.UtilDock, dx, 0)
	gp.fillRoundRect(dock, UtilBarRadius, ColorBgCard)
	gp.strokeRoundRect(dock, UtilBarRadius, ColorBorderSubtle, 1.0)
	paintDockDivider(gp, lay.UtilLogBtn.X+dx, dock.Y, dock.H, dockSegFade(s, ControlUtilFolder), dockSegFade(s, ControlUtilLog))
	paintDockDivider(gp, lay.UtilUpdateBtn.X+dx, dock.Y, dock.H, dockSegFade(s, ControlUtilLog), dockSegFade(s, ControlUtilUpdate))
	hasUpd := s.Snap.LatestReleaseTag != ""
	paintDockSegment(gp, s, ControlUtilFolder, shiftRect(lay.UtilFolderBtn, dx, 0), i18n.T("flyout.settings.folder"), 0, false)
	paintDockSegment(gp, s, ControlUtilLog, shiftRect(lay.UtilLogBtn, dx, 0), i18n.T("flyout.settings.log"), 1, false)
	paintDockSegment(gp, s, ControlUtilUpdate, shiftRect(lay.UtilUpdateBtn, dx, 0), i18n.T("flyout.settings.update"), 2, hasUpd)
	paintUtilQuitPill(gp, s, shiftRect(lay.UtilQuitBtn, dx, 0))
}

func dockSegFade(s *State, id ControlID) float64 {
	fade := s.Anim.HoverAlpha(id)
	if s.FocusVisible && s.Focused == id {
		fa := s.Anim.FocusAlpha.Current
		if fa <= 0.01 && !s.Anim.FocusAlpha.Active {
			fa = 1
		}
		if fa > fade {
			fade = fa
		}
	}
	return Clamp01(fade)
}

func paintDockDivider(gp *gpGraphics, x, dockY, dockH float32, hoverLeft, hoverRight float64) {
	fade := hoverLeft
	if hoverRight > fade {
		fade = hoverRight
	}
	if fade >= 0.99 {
		return
	}
	alpha := uint32(math.Round((1 - fade) * 255))
	col := (alpha << 24) | (ColorBorderInner & 0x00FFFFFF)
	y0 := dockY + (dockH-UtilDividerHeight)/2
	gp.drawLine(x, y0, x, y0+UtilDividerHeight, col, 1.0, false)
}

func paintDockSegment(gp *gpGraphics, s *State, id ControlID, r Rect, label string, kind int, hasUpd bool) {
	press := s.Anim.PressScale(id)
	hover := s.Anim.HoverAlpha(id)
	segBg := LerpARGB(ColorBgCard, ColorBgElevated, hover)
	if hover > 0.01 {
		gp.fillRoundRect(scaleRectCenter(r.Inset(3, 3), press), UtilBarRadius-3, segBg)
	}
	fg := LerpARGB(ColorTextSecondary, ColorTextPrimary, hover)
	drawInlineUtilIconLabel(gp, scaleRectCenter(r, press), label, fg, kind, hasUpd, segBg)
	drawFocusIfFocused(gp, s, id, r.Inset(2, 2), UtilBarRadius-2, false)
}

func paintUtilQuitPill(gp *gpGraphics, s *State, base Rect) {
	qr := scaleRectCenter(base, s.Anim.PressScale(ControlUtilQuit))
	hover := s.Anim.HoverAlpha(ControlUtilQuit)
	bg := LerpARGB(ColorBgErrorTint, ColorUtilQuitHoverBg, hover)
	border := LerpARGB(ColorUtilQuitBorder, ColorErrorRed, hover)
	fg := LerpARGB(ColorUtilQuitFg, ColorErrorRed, hover)
	gp.fillRoundRect(qr, UtilBarRadius, bg)
	gp.strokeRoundRect(qr, UtilBarRadius, border, 1.0)
	drawInlineUtilIconLabel(gp, qr, i18n.T("flyout.settings.quit"), fg, 3, false, bg)
	drawFocusIfFocused(gp, s, ControlUtilQuit, qr, UtilBarRadius, false)
}

func drawInlineUtilIconLabel(gp *gpGraphics, r Rect, label string, fg uint32, kind int, hasUpd bool, haloBg uint32) {
	tw := gp.measureTextWidth(label, FontSizeBody, 600)
	total := UtilIconSize + UtilIconGap + tw
	startX := r.X + (r.W-total)/2
	if minX := r.X + UtilMinPadX; startX < minX {
		startX = minX
	}
	cx := startX + UtilIconSize/2
	cy := r.Y + r.H/2
	switch kind {
	case 0:
		drawIconFolder(gp, cx, cy, UtilIconSize, fg)
	case 1:
		drawIconFileLog(gp, cx, cy, UtilIconSize, fg)
	case 2:
		drawIconUpdateArrowOnBg(gp, cx, cy, UtilIconSize, fg, hasUpd, haloBg)
	case 3:
		drawIconPowerQuit(gp, cx, cy, UtilIconSize, fg)
	}
	textX := startX + UtilIconSize + UtilIconGap
	maxW := min32(tw+4, r.X+r.W-textX-2)
	if maxW < 0 {
		maxW = 0
	}
	gp.drawText(label, Rect{textX, r.Y, maxW, r.H}, FontSizeBody, 600, fg, gpStringAlignNear)
}
