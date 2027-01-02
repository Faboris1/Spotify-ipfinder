//go:build windows

package flyout

import (
	"fmt"
	"strconv"

	"github.com/Faboris1/Spotify-ipfinder/internal/brand"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

func paintServersTab(gp *gpGraphics, s *State, lay Layout, dx float32) {
	hdr := shiftRect(lay.ServersHeader, dx, 0)
	count := len(lay.ServersRows)
	if s.Snap.State == "scanning" {
		drawIconEQ(gp, hdr.X+8, hdr.Y+hdr.H/2, 12, ColorBrandGreenHover, s.Anim.EQBars())
		gp.drawText(i18n.T("flyout.status.scanning"), Rect{hdr.X + 20, hdr.Y, 180, hdr.H}, FontSizeSectionCap, 700, ColorBrandGreenHover, gpStringAlignNear)
	} else {
		gp.drawText(i18n.Tf("flyout.servers.header", count), Rect{hdr.X, hdr.Y, 200, hdr.H}, FontSizeSectionCap, 700, ColorTextMuted, gpStringAlignNear)
	}
	colW := hdr.W - 200
	if count > 0 {
		colW = hdr.W - 200 - 22
	}
	gp.drawText(i18n.T("flyout.servers.columns"), Rect{hdr.X + 200, hdr.Y, colW, hdr.H}, FontSizeTimestamp, 400, ColorTextMuted, gpStringAlignFar)

	if count == 0 {
		paintServersEmpty(gp, s, lay, dx)
		return
	}
	paintServersRescanBtn(gp, s, shiftRect(lay.ServersRescanBtn, dx, 0))
	paintServersListViewport(gp, s, lay, dx)
}

func paintServersListViewport(gp *gpGraphics, s *State, lay Layout, dx float32) {
	vp := shiftRect(lay.ServersViewport, dx, 0)
	gp.setClipRect(vp)
	prevAlpha := gp.alphaMul
	for _, row := range lay.ServersRows {
		stagA := s.Anim.RowStaggerAlpha(row.Index)
		if stagA <= 0.005 {
			continue
		}
		stagDY := float32(s.Anim.RowStaggerDY(row.Index))
		y := row.Visual.Y + stagDY
		if y+row.Visual.H <= ServerListTop || y >= ServerListBottom {
			continue
		}
		gp.alphaMul = prevAlpha * stagA
		paintServerRow(gp, s, row, dx, stagDY)
	}
	gp.alphaMul = prevAlpha
	if lay.MaxScrollY > 0 {
		if s.ScrollY > 0.5 {
			gp.fillRectGradV(Rect{vp.X, vp.Y, vp.W, 12}, ColorBgCanvas, ColorBgCanvasTransparent)
		}
		if s.ScrollY < lay.MaxScrollY-0.5 {
			gp.fillRectGradV(Rect{vp.X, vp.Y + vp.H - 20, vp.W, 20}, ColorBgCanvasTransparent, ColorBgCanvas)
		}
	}
	gp.resetClip()
	if lay.ScrollbarVisible {
		gp.fillRoundRect(shiftRect(lay.ScrollbarThumb, dx, 0), RadiusScrollbar, ColorBorderControl)
	}
}

func paintServersRescanBtn(gp *gpGraphics, s *State, base Rect) {
	r := scaleRectCenter(base, s.Anim.PressScale(ControlServersRescan))
	hover := s.Anim.HoverAlpha(ControlServersRescan)
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	if s.Snap.State == "scanning" {
		drawIconEQ(gp, cx, cy, 12, ColorBrandGreenHover, s.Anim.EQBars())
	} else {
		drawIconRefresh(gp, cx, cy, 12, LerpARGB(ColorTextSecondary, ColorTextPrimary, hover))
	}
	drawFocusIfFocused(gp, s, ControlServersRescan, r, RadiusHeaderPill, false)
}

func paintServersEmpty(gp *gpGraphics, s *State, lay Layout, dx float32) {
	cx := LogicalWidth/2 + dx
	cta := scaleRectCenter(shiftRect(lay.ServersEmptyCTA, dx, 0), s.Anim.PressScale(ControlServersEmptyCTA))
	if s.Snap.State == "scanning" {
		drawIconSignalScanning(gp, cx, 214, 48, s.Anim.EQTime, s.Anim.ReducedMotion)
		gp.drawText(i18n.T("flyout.servers.scanning_title"), Rect{32 + dx, 252, 336, 22}, FontSizeBrandTitle, 700, ColorTextPrimary, gpStringAlignCenter)
		gp.drawTextWrap(i18n.T("flyout.servers.scanning_hint"), Rect{48 + dx, 278, 304, 44}, FontSizeBody, 400, ColorTextSecondary, gpStringAlignCenter)
		gp.fillAndStrokeRoundRect(cta, RadiusEmptyCTA, ColorBgActiveTint, ColorUpdateBorder, 1.0)
		label := i18n.T("flyout.cta.scanning")
		tw := gp.measureTextWidth(label, FontSizeCTA, 700)
		startX := cta.X + (cta.W-(14+7+tw))/2
		drawIconEQ(gp, startX+7, cta.Y+cta.H/2, 14, ColorBrandGreenHover, s.Anim.EQBars())
		gp.drawText(label, Rect{startX + 21, cta.Y, tw + 4, cta.H}, FontSizeCTA, 700, ColorBrandGreenHover, gpStringAlignNear)
		drawFocusIfFocused(gp, s, ControlServersEmptyCTA, cta, RadiusEmptyCTA, false)
		return
	}
	drawIconSignalEmpty(gp, cx, 214, 48, ColorTextMuted)
	gp.drawText(i18n.T("flyout.servers.empty_title"), Rect{32 + dx, 252, 336, 22}, FontSizeBrandTitle, 700, ColorTextPrimary, gpStringAlignCenter)
	gp.drawTextWrap(i18n.T("flyout.servers.empty_hint"), Rect{48 + dx, 278, 304, 44}, FontSizeBody, 400, ColorTextSecondary, gpStringAlignCenter)
	bg := LerpARGB(ColorBrandGreen, ColorBrandGreenHover, s.Anim.HoverAlpha(ControlServersEmptyCTA))
	gp.fillRoundRect(cta, RadiusEmptyCTA, bg)
	gp.drawText(i18n.T("flyout.servers.empty_cta"), cta, FontSizeCTA, 700, ColorTextOnAccent, gpStringAlignCenter)
	drawFocusIfFocused(gp, s, ControlServersEmptyCTA, cta, RadiusEmptyCTA, true)
}

func paintServerRow(gp *gpGraphics, s *State, row ServerRowLayout, dx, dy float32) {
	id := ControlServerRowBase + ControlID(row.Index)
	vis := shiftRect(row.Visual, dx, dy)
	hover := s.Anim.HoverAlpha(id)
	isActive := row.Server.Active
	bg := ColorBgCanvas
	if isActive {
		bg = LerpARGB(ColorBgActiveTint, ColorBgActiveRowHover, hover)
	} else if hover > 0.01 {
		bg = LerpARGB(ColorBgCanvas, ColorBgElevated, hover)
	}
	if bg != ColorBgCanvas {
		gp.fillRoundRect(vis, RadiusInner, bg)
	}
	if isActive {
		gp.fillRoundRect(Rect{vis.X, vis.Y + 8, 3, vis.H - 16}, RadiusIndicator, ColorBrandGreen)
	}
	paintServerRowLead(gp, s, row, shiftRect(row.ColIndex, dx, dy), hover)
	paintServerRowMetrics(gp, row, dx, dy, hover)
	drawFocusIfFocused(gp, s, id, vis.Inset(3, 3), RadiusInner, false)
}

func paintServerRowLead(gp *gpGraphics, s *State, row ServerRowLayout, c1 Rect, hover float64) {
	cx, cy := c1.X+c1.W/2, c1.Y+c1.H/2
	switch {
	case row.Server.Active && s.Snap.State == "scanning":
		drawIconEQ(gp, c1.X+19.5, cy, 14, ColorBrandGreenHover, s.Anim.EQBars())
	case row.Server.Active:
		drawIconStatusEmblem(gp, Rect{c1.X + 10.5, cy - 9, 18, 18}, brand.StatusOK)
	case hover > 0.45:
		drawIconPlayTriangle(gp, cx, cy, 12, ColorTextPrimary)
	case row.Index == 0:
		drawIconCrownStar(gp, cx, cy, 14, ColorBrandGreenHover)
	default:
		rankCol := ColorTextMuted
		if hover > 0.1 {
			rankCol = ColorTextMutedElev
		}
		gp.drawText(strconv.Itoa(row.Index+1), c1, FontSizeBody, 600, rankCol, gpStringAlignCenter)
	}
}

func paintServerRowMetrics(gp *gpGraphics, row ServerRowLayout, dx, dy float32, hover float64) {
	c2 := shiftRect(row.ColInfo, dx, dy)
	ipCol := ColorTextPrimary
	if row.Server.Active {
		ipCol = ColorBrandGreenHover
	}
	gp.drawText(row.Server.IP, Rect{c2.X, c2.Y + 5, c2.W, 18}, FontSizeRowPrimary, 600, ipCol, gpStringAlignNear)
	subCol := ColorTextMuted
	if row.Server.Active && hover > 0.1 {
		subCol = ColorTextSecondary
	} else if row.Server.Active || hover > 0.25 {
		subCol = ColorTextMutedElev
	}
	gp.drawText(buildServerSubtitle(row.Index, row.Server), Rect{c2.X, c2.Y + 24, c2.W, 16}, FontSizeTimestamp, 400, subCol, gpStringAlignNear)
	c3 := shiftRect(row.ColDomains, dx, dy)
	gp.drawText(fmt.Sprintf("%d/%d", row.Server.Passed, row.Server.Total), c3, FontSizeBody, 600, ColorTextSecondary, gpStringAlignFar)
	c4 := shiftRect(row.ColPing, dx, dy)
	if row.Server.PingMs > 0 {
		gp.drawText(i18n.Tf("flyout.hero.ping_ms", row.Server.PingMs), Rect{c4.X, c4.Y, c4.W - 8, c4.H}, FontSizeBody, 600, PingColor(row.Server.PingMs), gpStringAlignFar)
	} else {
		gp.drawText("—", Rect{c4.X, c4.Y, c4.W - 8, c4.H}, FontSizeBody, 600, ColorTextMuted, gpStringAlignFar)
	}
}

func buildServerSubtitle(idx int, srv ServerItem) string {
	coversKey := "flyout.hero.covers_off"
	if srv.HasCovers {
		coversKey = "flyout.hero.covers_on"
	}
	switch {
	case srv.Active:
		return i18n.T("flyout.servers.badge_active") + " · " + i18n.T(coversKey)
	case idx == 0:
		return i18n.T("flyout.servers.badge_best") + " · " + i18n.T(coversKey)
	default:
		return i18n.T(coversKey)
	}
}
