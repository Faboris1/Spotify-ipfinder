//go:build windows

package flyout

import (
	"math"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

type utilIconKind uint8

const (
	utilIconFolder utilIconKind = iota
	utilIconLog
	utilIconUpdate
	utilIconQuit
)

func paintSettingsTab(gp *gpGraphics, s *State, lay Layout, dx float32) {
	paintTogglesCard(gp, s, lay, dx)
	paintSystemCard(gp, s, lay, dx)
	paintUtilityBar(gp, s, lay, dx)
}

func paintTogglesCard(gp *gpGraphics, s *State, lay Layout, dx float32) {
	card := shiftRect(lay.TogglesCard, dx, 0)
	gp.fillAndStrokeRoundRect(card, RadiusCard, ColorBgCard, ColorBorderSubtle, 1.0)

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
		sw := shiftRect(lay.ToggleSwitches[i], dx, 0)
		hover := s.Anim.HoverAlpha(settingsToggleIDs[i])
		if hover > 0.01 {
			gp.fillRoundRect(rr, RadiusInner, LerpARGB(ColorBgCard, ColorBgRowHover, hover))
		}
		labelW := sw.X - (rr.X + 12) - 8
		if labelW < 0 {
			labelW = 0
		}
		gp.drawText(labels[i], Rect{rr.X + 12, rr.Y, labelW, rr.H}, FontSizeBody, 400, ColorTextPrimary, gpStringAlignNear)
		paintSwitch(gp, s, i, sw)
		if i < SettingsToggleCount-1 {
			gp.drawLine(card.X+12, rr.Y+rr.H, card.X+card.W-12, rr.Y+rr.H, ColorBorderInner, 1.0, false)
		}
		drawFocusIfFocused(gp, s, settingsToggleIDs[i], rr.Inset(2, 2), RadiusInner, false)
	}
}

func paintSwitch(gp *gpGraphics, s *State, idx int, r Rect) {
	pos := Clamp01(s.Anim.SwitchPos[idx].Current)
	trackCol := LerpARGB(ColorBgElevated, ColorBrandGreen, pos)
	if pos < 0.99 {
		borderA := uint32(math.Round((1 - pos) * 255))
		borderCol := (borderA << 24) | (ColorBorderControl & 0x00FFFFFF)
		gp.fillAndStrokeRoundRect(r, RadiusToggle, trackCol, borderCol, 1.0)
	} else {
		gp.fillRoundRect(r, RadiusToggle, trackCol)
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

func paintSystemCard(gp *gpGraphics, s *State, lay Layout, dx float32) {
	card := shiftRect(lay.SystemCard, dx, 0)
	gp.fillAndStrokeRoundRect(card, RadiusCard, ColorBgCard, ColorBorderSubtle, 1.0)
	divY := card.Y + SettingsCardPadV + SystemRowHeight
	gp.drawLine(card.X+12, divY, card.X+card.W-12, divY, ColorBorderInner, 1.0, false)
	paintSystemHostsRow(gp, s, lay, dx)
	paintSystemAdminRow(gp, s, lay, dx)
}

func paintSystemHostsRow(gp *gpGraphics, s *State, lay Layout, dx float32) {
	x := lay.SystemCard.X + 16 + dx
	rowY := lay.SystemCard.Y + SettingsCardPadV
	gp.drawText(i18n.T("flyout.settings.hosts_title"), Rect{x, rowY + 10, 120, 17}, FontSizeSystemRowTitle, 400, ColorTextPrimary, gpStringAlignNear)
	gp.drawText(i18n.T("flyout.settings.hosts_sub"), Rect{x, rowY + 29, 120, 15}, FontSizeBadge, 400, ColorTextMutedElev, gpStringAlignNear)
	paintSystemActionChip(gp, s, ControlRemoveHosts, shiftRect(lay.RemoveHostsBtn, dx, 0), i18n.T("flyout.settings.remove_hosts"), false)
	paintSystemActionChip(gp, s, ControlRestoreHosts, shiftRect(lay.RestoreHostsBtn, dx, 0), i18n.T("flyout.settings.restore_hosts"), true)
}

func paintSystemActionChip(gp *gpGraphics, s *State, id ControlID, base Rect, label string, isRestore bool) {
	r := scaleRectCenter(base, s.Anim.PressScale(id))
	h := s.Anim.HoverAlpha(id)
	bg := LerpARGB(ColorSystemChipBg, ColorSystemChipHoverBg, h)
	border := LerpARGB(ColorSystemChipBorder, ColorSystemChipHoverBorder, h)
	textFg := LerpARGB(ColorSystemChipFg, ColorTextPrimary, h)
	iconFg := textFg
	if isRestore {
		bg = LerpARGB(ColorSystemChipBg, ColorSystemRestoreHoverBg, h)
		border = LerpARGB(ColorSystemChipBorder, ColorSystemRestoreHoverBorder, h)
		textFg = LerpARGB(ColorSystemChipFg, ColorSystemRestoreHoverText, h)
		iconFg = LerpARGB(ColorSystemChipFg, ColorSystemRestoreHoverIcon, h)
	}
	gp.fillAndStrokeRoundRect(r, RadiusSystemChip, bg, border, 1.0)
	drawCenteredIconLabel(gp, r, label, FontSizeSystemChip, 400, textFg, SystemChipIconSize, SystemChipIconGap, 8, func(cx, cy float32) {
		if isRestore {
			drawIconUndoRestore(gp, cx, cy, SystemChipIconSize, iconFg)
		} else {
			drawIconTrash(gp, cx, cy, SystemChipIconSize, iconFg)
		}
	})
	drawFocusIfFocused(gp, s, id, r, RadiusSystemChip, false)
}

func paintSystemAdminRow(gp *gpGraphics, s *State, lay Layout, dx float32) {
	x := lay.SystemCard.X + 16 + dx
	rowY := lay.SystemCard.Y + SettingsCardPadV + SystemRowHeight
	subKey := "flyout.settings.admin_sub_required"
	if s.Snap.IsAdmin {
		subKey = "flyout.settings.admin_sub_active"
	}
	gp.drawText(i18n.T("flyout.settings.admin_title"), Rect{x, rowY + 10, 224, 17}, FontSizeSystemRowTitle, 400, ColorTextPrimary, gpStringAlignNear)
	gp.drawText(i18n.T(subKey), Rect{x, rowY + 29, 224, 15}, FontSizeBadge, 400, ColorTextMutedElev, gpStringAlignNear)
	if !s.Snap.IsAdmin {
		paintSystemElevateChip(gp, s, lay.ElevateBtn, dx)
		return
	}
	lbl := i18n.T("flyout.settings.admin_active")
	tw := gp.measureTextWidth(lbl, FontSizeBody, 400)
	rightEdge := lay.SystemCard.X + lay.SystemCard.W - 16 + dx
	cy := rowY + SystemRowHeight/2
	gp.fillEllipse(rightEdge-tw-6-3, cy, 3, 3, ColorBrandGreen)
	gp.drawText(lbl, Rect{rightEdge - tw - 2, rowY, tw + 4, SystemRowHeight}, FontSizeBody, 400, ColorTextSecondary, gpStringAlignFar)
}

func paintSystemElevateChip(gp *gpGraphics, s *State, base Rect, dx float32) {
	r := scaleRectCenter(shiftRect(base, dx, 0), s.Anim.PressScale(ControlElevate))
	eH := s.Anim.HoverAlpha(ControlElevate)
	bg := LerpARGB(ColorSystemElevBg, ColorSystemElevHoverBg, eH)
	border := LerpARGB(ColorSystemElevBorder, ColorPendingBorder, eH)
	fg := LerpARGB(ColorSystemElevFg, ColorWarnAmberHover, eH)
	gp.fillAndStrokeRoundRect(r, RadiusSystemChip, bg, border, 1.0)
	lbl := i18n.T("flyout.settings.elevate")
	drawCenteredIconLabel(gp, r, lbl, FontSizeSystemChip, 600, fg, SystemChipIconSize, SystemElevIconGap, 8, func(cx, cy float32) {
		drawIconShield(gp, cx, cy, SystemChipIconSize, fg, false)
	})
	drawFocusIfFocused(gp, s, ControlElevate, r, RadiusSystemChip, false)
}

func paintUtilityBar(gp *gpGraphics, s *State, lay Layout, dx float32) {
	dock := shiftRect(lay.UtilDock, dx, 0)
	gp.fillAndStrokeRoundRect(dock, UtilBarRadius, ColorBgCard, ColorBorderSubtle, 1.0)
	paintDockDivider(gp, lay.UtilLogBtn.X+dx, dock.Y, dock.H, dockSegFade(s, ControlUtilFolder), dockSegFade(s, ControlUtilLog))
	paintDockDivider(gp, lay.UtilUpdateBtn.X+dx, dock.Y, dock.H, dockSegFade(s, ControlUtilLog), dockSegFade(s, ControlUtilUpdate))
	hasUpd := s.Snap.LatestReleaseTag != ""
	paintDockSegment(gp, s, ControlUtilFolder, shiftRect(lay.UtilFolderBtn, dx, 0), i18n.T("flyout.settings.folder"), utilIconFolder, false)
	paintDockSegment(gp, s, ControlUtilLog, shiftRect(lay.UtilLogBtn, dx, 0), i18n.T("flyout.settings.log"), utilIconLog, false)
	paintDockSegment(gp, s, ControlUtilUpdate, shiftRect(lay.UtilUpdateBtn, dx, 0), i18n.T("flyout.settings.update"), utilIconUpdate, hasUpd)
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

func paintDockSegment(gp *gpGraphics, s *State, id ControlID, r Rect, label string, kind utilIconKind, hasUpd bool) {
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
	gp.fillAndStrokeRoundRect(qr, UtilBarRadius, bg, border, 1.0)
	drawInlineUtilIconLabel(gp, qr, i18n.T("flyout.settings.quit"), fg, utilIconQuit, false, bg)
	drawFocusIfFocused(gp, s, ControlUtilQuit, qr, UtilBarRadius, false)
}

func drawInlineUtilIconLabel(gp *gpGraphics, r Rect, label string, fg uint32, kind utilIconKind, hasUpd bool, haloBg uint32) {
	drawCenteredIconLabel(gp, r, label, FontSizeBody, 600, fg, UtilIconSize, UtilIconGap, UtilMinPadX, func(cx, cy float32) {
		switch kind {
		case utilIconFolder:
			drawIconFolder(gp, cx, cy, UtilIconSize, fg)
		case utilIconLog:
			drawIconFileLog(gp, cx, cy, UtilIconSize, fg)
		case utilIconUpdate:
			drawIconUpdateArrowOnBg(gp, cx, cy, UtilIconSize, fg, hasUpd, haloBg)
		case utilIconQuit:
			drawIconPowerQuit(gp, cx, cy, UtilIconSize, fg)
		}
	})
}
