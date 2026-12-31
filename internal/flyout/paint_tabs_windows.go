//go:build windows

package flyout

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/brand"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

func paintOverviewTab(gp *gpGraphics, s *State, lay Layout, slideX float32, now time.Time) {
	paintHeroCard(gp, s, lay, slideX, now)
	if HasUpdateBanner(s.Snap) {
		paintUpdateCard(gp, s, lay, slideX)
	}
	if s.Snap.HasPending {
		paintPendingCard(gp, s, lay, slideX)
	}
	paintPrimaryCTA(gp, s, lay, slideX)
	paintSecondaryButtons(gp, s, lay, slideX)
	paintActivityCard(gp, s, lay, slideX)
}

func paintHeroCard(gp *gpGraphics, s *State, lay Layout, dx float32, now time.Time) {
	card := shiftRect(lay.HeroCard, dx, 0)
	gp.fillRoundRect(card, RadiusCard, ColorBgCard)
	gp.strokeRoundRect(card, RadiusCard, ColorBorderSubtle, 1.0)
	paintHeroStatusRow(gp, s, card, now)
	paintHeroIPRow(gp, s, card)
	paintHeroMetaRow(gp, s, card)
	paintSparkline(gp, s.Snap, shiftRect(lay.SparklineBox, dx, 0))
}

func paintHeroStatusRow(gp *gpGraphics, s *State, card Rect, now time.Time) {
	r1Y := card.Y + 12
	accent := statusColor(s.Snap.State)
	if s.Snap.State == "scanning" {
		drawIconEQ(gp, card.X+22, r1Y+8, 12, ColorBrandGreenHover, s.Anim.EQBars())
	} else {
		gp.fillEllipse(card.X+20, r1Y+8, 4, 4, accent)
	}
	// Always resolve live localized label so RU<->EN switches apply on the same frame.
	gp.drawText(statusLabel(s.Snap.State), Rect{card.X + 32, r1Y, 205, 16}, FontSizeBody, 600, accent, gpStringAlignNear)
	rightText := s.FormatNextCheck(now)
	rightCol := ColorTextMuted
	if s.Snap.Failures > 0 && s.Snap.FailThreshold > 0 {
		rightText = i18n.Tf("flyout.hero.failures", s.Snap.Failures, s.Snap.FailThreshold)
		rightCol = ColorWarnAmber
	}
	gp.drawText(rightText, Rect{card.X + 240, r1Y, 112, 16}, FontSizeTimestamp, 400, rightCol, gpStringAlignFar)
}

func paintHeroIPRow(gp *gpGraphics, s *State, card Rect) {
	r2Y := card.Y + 32
	ipText := s.Snap.ActiveIP
	if ipText == "" {
		ipText = i18n.T("flyout.hero.no_ip")
	}
	gp.drawText(ipText, Rect{card.X + 16, r2Y, 252, 26}, FontSizeHeroIP, 700, ColorTextPrimary, gpStringAlignNear)
	if s.Snap.LastPingMs > 0 {
		pingText := i18n.Tf("flyout.hero.ping_ms", s.Snap.LastPingMs)
		gp.drawText(pingText, Rect{card.X + 268, r2Y + 2, 84, 22}, FontSizeLatencyHero, 700, PingColor(s.Snap.LastPingMs), gpStringAlignFar)
	}
}

func paintHeroMetaRow(gp *gpGraphics, s *State, card Rect) {
	r3Y := card.Y + 62
	gp.drawText(i18n.Tf("flyout.hero.domains", s.Snap.DomainCount), Rect{card.X + 16, r3Y, 104, 16}, FontSizeTimestamp, 400, ColorTextMuted, gpStringAlignNear)
	covX := card.X + 116
	switch {
	case s.Snap.CoverFallbackIP != "":
		drawIconCheckCircle(gp, covX+6, r3Y+8, 12, ColorBrandGreenHover)
		gp.drawText(i18n.T("flyout.hero.cover_fallback"), Rect{covX + 16, r3Y, 118, 16}, FontSizeTimestamp, 400, ColorBrandGreenHover, gpStringAlignNear)
	case s.Snap.HasCovers:
		drawIconCheckCircle(gp, covX+6, r3Y+8, 12, ColorBrandGreen)
		gp.drawText(i18n.T("flyout.hero.covers_on"), Rect{covX + 16, r3Y, 118, 16}, FontSizeTimestamp, 400, ColorTextSecondary, gpStringAlignNear)
	default:
		drawIconMinusCircle(gp, covX+6, r3Y+8, 12, ColorTextMuted)
		gp.drawText(i18n.T("flyout.hero.covers_off"), Rect{covX + 16, r3Y, 118, 16}, FontSizeTimestamp, 400, ColorTextMuted, gpStringAlignNear)
	}
	admCol := ColorTextMuted
	admText := i18n.T("flyout.hero.admin_off")
	if s.Snap.IsAdmin {
		admCol = ColorBrandGreen
		admText = i18n.T("flyout.hero.admin_on")
	}
	admW := gp.measureTextWidth(admText, FontSizeTimestamp, 400)
	admRight := card.X + 352
	gp.drawText(admText, Rect{admRight - admW - 4, r3Y, admW + 4, 16}, FontSizeTimestamp, 400, admCol, gpStringAlignFar)
	drawIconShield(gp, admRight-admW-12, r3Y+8, 12, admCol, s.Snap.IsAdmin)
}

func paintSparkline(gp *gpGraphics, snap Snapshot, box Rect) {
	pts := SparklinePoints(snap.PingHistory, box, MaxSparklineSamples)
	if len(pts) < 2 {
		midY := box.Y + box.H/2
		msg := i18n.T("flyout.hero.ping_empty")
		tw := gp.measureTextWidth(msg, FontSizeTimestamp, 400)
		cx := box.X + box.W/2
		leftEnd := cx - tw/2 - 10
		rightStart := cx + tw/2 + 10
		if leftEnd > box.X+4 {
			gp.drawLine(box.X, midY, leftEnd, midY, ColorBorderSubtle, 1.0, true)
		}
		if rightStart < box.X+box.W-4 {
			gp.drawLine(rightStart, midY, box.X+box.W, midY, ColorBorderSubtle, 1.0, true)
		}
		gp.drawText(msg, box, FontSizeTimestamp, 400, ColorTextMuted, gpStringAlignCenter)
		return
	}
	segs := CatmullRomToCubic(pts)
	degraded := snap.State == "suspect" || snap.State == "offline" || snap.State == "error" || snap.LastPingMs > 200
	strokeCol := ColorBrandGreen
	topCol := ColorSparkGreenTop
	botCol := ColorSparkGreenBottom
	if degraded {
		strokeCol = ColorWarnAmber
		topCol = ColorSparkAmberTop
		botCol = ColorSparkAmberBottom
	}
	gp.drawSparkline(pts, segs, box.Y+box.H, strokeCol, topCol, botCol)
	last := pts[len(pts)-1]
	glowARGB := (uint32(0x48) << 24) | (strokeCol & 0x00FFFFFF)
	gp.fillEllipse(last.X, last.Y, 5.5, 5.5, glowARGB)
	gp.fillEllipse(last.X, last.Y, 2.8, 2.8, strokeCol)
}

func isUpdateBusy(state string) bool {
	return state == "checking" || state == "downloading" || state == "verifying" || state == "installing" || state == "restarting"
}

func updateSubtitle(snap Snapshot) (string, uint32) {
	switch snap.UpdateState {
	case "checking":
		return i18n.T("flyout.update.checking"), ColorTextSecondary
	case "downloading":
		return i18n.Tf("flyout.update.downloading", snap.UpdateProgress), ColorTextSecondary
	case "verifying":
		return i18n.T("flyout.update.verifying"), ColorTextSecondary
	case "installing":
		return i18n.T("flyout.update.installing"), ColorTextSecondary
	case "restarting":
		return i18n.T("flyout.update.restarting"), ColorTextSecondary
	case "error":
		if msg := strings.TrimSpace(snap.UpdateError); msg != "" {
			msg = strings.Join(strings.Fields(msg), " ")
			return msg, ColorErrorRed
		}
		return i18n.T("flyout.update.err"), ColorErrorRed
	default:
		return i18n.T("flyout.update.subtitle"), ColorTextSecondary
	}
}

func paintUpdateCard(gp *gpGraphics, s *State, lay Layout, dx float32) {
	card := shiftRect(lay.UpdateCard, dx, 0)
	gp.fillRoundRect(card, RadiusCard, ColorBgUpdateTint)
	gp.strokeRoundRect(card, RadiusCard, ColorUpdateBorder, 1.0)
	topPad := float32(10)
	if card.H < 54 {
		topPad = 7
	}
	title := i18n.T("flyout.settings.update")
	if s.Snap.LatestReleaseTag != "" {
		title = i18n.Tf("flyout.update.title", s.Snap.LatestReleaseTag)
	}
	drawIconUpdateArrow(gp, card.X+20, card.Y+topPad+9, 14, ColorBrandGreenHover, true)
	gp.drawText(title, Rect{card.X + 34, card.Y + topPad, 182, 18}, FontSizeBody, 700, ColorBrandGreenHover, gpStringAlignNear)
	sub, subCol := updateSubtitle(s.Snap)
	gp.drawText(sub, Rect{card.X + 16, card.Y + topPad + 19, 200, 16}, FontSizeTimestamp, 400, subCol, gpStringAlignNear)
	paintUpdateActionBtn(gp, s, shiftRect(lay.UpdateApplyBtn, dx, 0))
	if isUpdateBusy(s.Snap.UpdateState) {
		track := Rect{card.X + 12, card.Y + card.H - 6, card.W - 24, 3}
		gp.fillRoundRect(track, RadiusIndicator, ColorBgElevated)
		pct := float32(Clamp01(s.Anim.UpdateProgressTween.Current))
		if fillW := track.W * pct; fillW > 0.5 {
			gp.fillRoundRect(Rect{track.X, track.Y, fillW, track.H}, RadiusIndicator, ColorBrandGreen)
		}
	}
}

func paintUpdateActionBtn(gp *gpGraphics, s *State, base Rect) {
	btn := scaleRectCenter(base, s.Anim.PressScale(ControlUpdateApply))
	if !isUpdateBusy(s.Snap.UpdateState) {
		bg := LerpARGB(ColorBrandGreen, ColorBrandGreenHover, s.Anim.HoverAlpha(ControlUpdateApply))
		gp.fillRoundRect(btn, RadiusUpdatePill, bg)
		gp.drawText(i18n.T("flyout.update.btn"), btn, FontSizeBody, 700, ColorTextOnAccent, gpStringAlignCenter)
		drawFocusIfFocused(gp, s, ControlUpdateApply, btn, RadiusUpdatePill, true)
		return
	}
	gp.fillRoundRect(btn, RadiusUpdatePill, ColorBgActiveTint)
	gp.strokeRoundRect(btn, RadiusUpdatePill, ColorUpdateBorder, 1.0)
	label := "…"
	if s.Snap.UpdateState == "downloading" {
		label = fmt.Sprintf("%d%%", s.Snap.UpdateProgress)
	}
	tw := gp.measureTextWidth(label, FontSizeBody, 700)
	startX := btn.X + (btn.W-(12+6+tw))/2
	drawIconEQ(gp, startX+6, btn.Y+btn.H/2, 12, ColorBrandGreenHover, s.Anim.EQBars())
	gp.drawText(label, Rect{startX + 18, btn.Y, tw + 4, btn.H}, FontSizeBody, 700, ColorBrandGreenHover, gpStringAlignNear)
	drawFocusIfFocused(gp, s, ControlUpdateApply, btn, RadiusUpdatePill, false)
}

func paintPendingCard(gp *gpGraphics, s *State, lay Layout, dx float32) {
	alpha := s.Anim.PendingAlpha.Current
	if alpha <= 0.01 {
		if s.Anim.PendingAlpha.Active {
			return
		}
		alpha = 1
	}
	prev := gp.alphaMul
	gp.alphaMul = prev * alpha
	defer func() { gp.alphaMul = prev }()

	card := shiftRect(lay.PendingCard, dx, 0)
	gp.fillRoundRect(card, RadiusCard, ColorBgPendingTint)
	gp.strokeRoundRect(card, RadiusCard, ColorPendingBorder, 1.0)

	drawIconAlertTriangle(gp, card.X+20, card.Y+19, 14, ColorWarnAmber)
	gp.drawText(i18n.T("flyout.pending.title"), Rect{card.X + 34, card.Y + 10, 204, 18}, FontSizeBody, 700, ColorWarnAmber, gpStringAlignNear)

	var meta string
	if s.Snap.PendingPingMs > 0 {
		meta = i18n.Tf("flyout.pending.meta_ping", s.Snap.PendingIP, s.Snap.PendingPassed, s.Snap.PendingTotal, s.Snap.PendingPingMs)
	} else {
		meta = i18n.Tf("flyout.pending.meta", s.Snap.PendingIP, s.Snap.PendingPassed, s.Snap.PendingTotal)
	}
	gp.drawText(meta, Rect{card.X + 16, card.Y + 32, 224, 18}, FontSizeTimestamp, 400, ColorTextPrimary, gpStringAlignNear)

	btn := scaleRectCenter(shiftRect(lay.PendingApplyBtn, dx, 0), s.Anim.PressScale(ControlPendingApply))
	btnBg := LerpARGB(ColorWarnAmber, ColorWarnAmberHover, s.Anim.HoverAlpha(ControlPendingApply))
	gp.fillRoundRect(btn, RadiusPendingPill, btnBg)
	gp.drawText(i18n.T("flyout.pending.apply"), btn, FontSizeBody, 700, ColorTextOnAccent, gpStringAlignCenter)
	drawFocusIfFocused(gp, s, ControlPendingApply, btn, RadiusPendingPill, false)
}

func paintPrimaryCTA(gp *gpGraphics, s *State, lay Layout, dx float32) {
	shakeX := float32(s.Anim.ShakeOffsetX())
	press := s.Anim.PressScale(ControlPrimaryCTA)
	ctaScale := s.Anim.CTAScale.Current * press
	r := scaleRectCenter(shiftRect(lay.PrimaryCTA, dx+shakeX, 0), ctaScale)

	hover := s.Anim.HoverAlpha(ControlPrimaryCTA)
	bg := LerpARGB(ColorBrandGreen, ColorBrandGreenHover, hover)
	if s.Pressed == ControlPrimaryCTA && s.Anim.CTAPhase == CTAIdle {
		bg = ColorBrandGreenPress
	}
	if s.Anim.CTAErrorMix.Current > 0.01 {
		bg = LerpARGB(bg, ColorErrorRed, s.Anim.CTAErrorMix.Current)
	}
	gp.fillRoundRect(r, RadiusCTA, bg)

	var text string
	switch s.Anim.CTAPhase {
	case CTALoading:
		text = i18n.T("flyout.cta.scanning")
	case CTASuccess:
		text = i18n.T("flyout.cta.success")
	case CTAError:
		text = i18n.T("flyout.cta.error")
	default:
		text = i18n.T("flyout.cta.scan")
	}
	tw := gp.measureTextWidth(text, FontSizeCTA, 700)
	startX := r.X + (r.W-(16+8+tw))/2
	iconCX := startX + 8
	iconCY := r.Y + r.H/2
	switch s.Anim.CTAPhase {
	case CTALoading:
		drawIconEQ(gp, iconCX, iconCY, 14, ColorTextOnAccent, s.Anim.EQBars())
	case CTASuccess:
		drawIconCheckmark(gp, iconCX, iconCY, 16, ColorTextOnAccent, s.Anim.CheckmarkProgress())
	case CTAError:
		drawIconErrorCross(gp, iconCX, iconCY, 16, ColorTextOnAccent)
	default:
		drawIconScanRadar(gp, iconCX, iconCY, 16, ColorTextOnAccent)
	}
	gp.drawText(text, Rect{startX + 24, r.Y, tw + 4, r.H}, FontSizeCTA, 700, ColorTextOnAccent, gpStringAlignNear)
	drawFocusIfFocused(gp, s, ControlPrimaryCTA, r, RadiusCTA, true)
}

func paintSecondaryButtons(gp *gpGraphics, s *State, lay Layout, dx float32) {
	paintQuickCheckBtn(gp, s, shiftRect(lay.QuickCheckBtn, dx, 0))
	paintSecondaryPill(gp, s, ControlRestartSpotify, shiftRect(lay.RestartSpotifyBtn, dx, 0), i18n.T("flyout.btn.restart_spotify"))
}

func quickCheckEQBars(t float64, reduced bool) [3]float64 {
	if reduced {
		return [3]float64{0.55, 0.90, 0.65}
	}
	freqs := [3]float64{1.6, 2.2, 1.8}
	phases := [3]float64{0, 2.1, 4.2}
	var out [3]float64
	for i := 0; i < 3; i++ {
		out[i] = 0.28 + 0.72*(0.5+0.5*math.Sin(2*math.Pi*freqs[i]*t+phases[i]))
	}
	return out
}

func paintQuickCheckBtn(gp *gpGraphics, s *State, base Rect) {
	shakeX := float32(s.Anim.QuickShakeOffsetX())
	r := scaleRectCenter(shiftRect(base, shakeX, 0), s.Anim.PressScale(ControlQuickCheck))
	hover := s.Anim.HoverAlpha(ControlQuickCheck)
	mix := Clamp01(s.Anim.QuickMix.Current)
	bg, border, borderW, fg, weight, label := quickCheckStyle(s, hover, mix)
	gp.fillRoundRect(r, RadiusSecondaryPill, bg)
	if border != 0 {
		gp.strokeRoundRect(r, RadiusSecondaryPill, border, borderW)
	}
	startX, tw := centeredIconLabelX(gp, r, label, weight)
	iconCX, iconCY := startX+7, r.Y+r.H/2
	switch s.Anim.QuickPhase {
	case QuickChecking:
		drawIconEQ(gp, iconCX, iconCY, 12, ColorBrandGreenHover, quickCheckEQBars(s.Anim.QuickPulseTime, s.Anim.ReducedMotion))
	case QuickOK:
		drawIconCheckCircle(gp, iconCX, iconCY, 14, ColorBrandGreenHover)
	case QuickFail:
		drawIconErrorCross(gp, iconCX, iconCY, 14, ColorErrorRed)
	default:
		drawIconPulseBolt(gp, iconCX, iconCY, 14, fg)
	}
	maxW := min32(tw+4, r.X+r.W-(startX+20)-6)
	gp.drawText(label, Rect{startX + 20, r.Y, maxW, r.H}, FontSizeBody, weight, fg, gpStringAlignNear)
	drawFocusIfFocused(gp, s, ControlQuickCheck, r, RadiusSecondaryPill, false)
}

func quickCheckStyle(s *State, hover, mix float64) (bg, border uint32, borderW float32, fg uint32, weight int, label string) {
	switch s.Anim.QuickPhase {
	case QuickChecking:
		bg = LerpARGB(ColorBgUpdateTint, ColorBgActiveTint, hover*0.5)
		pulse := 0.45 + 0.45*math.Sin(s.Anim.QuickPulseTime*5.0)
		if s.Anim.ReducedMotion {
			pulse = 0.75
		}
		border = (uint32(math.Round(Clamp01(pulse)*255)) << 24) | (ColorBrandGreen & 0x00FFFFFF)
		return bg, border, 1.2, ColorTextPrimary, 600, i18n.T("flyout.quick.checking")
	case QuickOK:
		bg = LerpARGB(ColorBgElevated, ColorQuickOKTint, mix)
		border = (uint32(math.Round(mix*255)) << 24) | (ColorBrandGreen & 0x00FFFFFF)
		fg = LerpARGB(ColorTextPrimary, ColorBrandGreenHover, mix)
		return bg, border, 1.0, fg, 700, i18n.Tf("flyout.quick.ok", s.Snap.QuickCheckPingMs)
	case QuickFail:
		bg = LerpARGB(ColorBgElevated, ColorQuickFailTint, mix)
		border = (uint32(math.Round(mix*255)) << 24) | (ColorErrorRed & 0x00FFFFFF)
		fg = LerpARGB(ColorTextPrimary, ColorErrorRed, mix)
		return bg, border, 1.0, fg, 700, i18n.T("flyout.quick.fail")
	default:
		bg = LerpARGB(ColorBgElevated, ColorBgElevatedHover, hover)
		fg = LerpARGB(ColorTextSecondary, ColorTextPrimary, hover)
		return bg, 0, 0, fg, 600, i18n.T("flyout.btn.quick_check")
	}
}

func paintSecondaryPill(gp *gpGraphics, s *State, id ControlID, base Rect, label string) {
	r := scaleRectCenter(base, s.Anim.PressScale(id))
	hover := s.Anim.HoverAlpha(id)
	bg := LerpARGB(ColorBgElevated, ColorBgElevatedHover, hover)
	gp.fillRoundRect(r, RadiusSecondaryPill, bg)
	tw := gp.measureTextWidth(label, FontSizeBody, 600)
	startX := r.X + (r.W-(14+6+tw))/2
	fg := LerpARGB(ColorTextSecondary, ColorTextPrimary, hover)
	drawIconRefresh(gp, startX+7, r.Y+r.H/2, 14, fg)
	gp.drawText(label, Rect{startX + 20, r.Y, tw + 4, r.H}, FontSizeBody, 600, fg, gpStringAlignNear)
	drawFocusIfFocused(gp, s, id, r, RadiusSecondaryPill, false)
}

func paintActivityCard(gp *gpGraphics, s *State, lay Layout, dx float32) {
	card := shiftRect(lay.ActivityCard, dx, 0)
	gp.fillRoundRect(card, RadiusCard, ColorBgCard)
	gp.strokeRoundRect(card, RadiusCard, ColorBorderSubtle, 1.0)

	gp.drawText(i18n.T("flyout.activity.header"), Rect{card.X + 12, card.Y + 8, 220, 18}, FontSizeSectionCap, 700, ColorTextMuted, gpStringAlignNear)

	logBtn := shiftRect(lay.ActivityOpenLog, dx, 0)
	hover := s.Anim.HoverAlpha(ControlOpenLog)
	logCol := LerpARGB(ColorTextSecondary, ColorTextPrimary, hover)
	if hover > 0.01 {
		gp.fillRoundRect(logBtn, RadiusInner, LerpARGB(ColorBgCard, ColorBgElevated, hover))
	}
	gp.drawText(i18n.T("flyout.activity.open_log"), Rect{logBtn.X, logBtn.Y, logBtn.W - 15, logBtn.H}, FontSizeTimestamp, 600, logCol, gpStringAlignFar)
	drawIconExternalArrow(gp, logBtn.X+logBtn.W-7, logBtn.Y+logBtn.H/2, 11, logCol)
	drawFocusIfFocused(gp, s, ControlOpenLog, logBtn, RadiusInner, false)

	events := s.Snap.Events
	if len(events) == 0 {
		emptyBox := Rect{card.X + 12, card.Y + 34, card.W - 24, card.H - 42}
		gp.drawText(i18n.T("flyout.activity.empty"), emptyBox, FontSizeBody, 400, ColorTextMuted, gpStringAlignCenter)
		return
	}
	start := 0
	if len(events) > lay.ActivityRowCount {
		start = len(events) - lay.ActivityRowCount
	}
	for i := 0; i < lay.ActivityRowCount && start+i < len(events); i++ {
		ev := events[len(events)-1-i]
		row := shiftRect(lay.ActivityRows[i], dx, 0)
		paintActivityRow(gp, ev, row)
	}
}

func paintActivityRow(gp *gpGraphics, ev EventItem, row Rect) {
	msgCol := ColorTextSecondary
	lvl := strings.ToLower(ev.Level)
	switch lvl {
	case "warn", "warning":
		msgCol = ColorWarnAmber
		drawIconAlertTriangle(gp, row.X+6, row.Y+row.H/2, 12, ColorWarnAmber)
	case "error", "err", "fail":
		msgCol = ColorErrorRed
		drawIconErrorCross(gp, row.X+6, row.Y+row.H/2, 12, ColorErrorRed)
	default:
		drawIconCheckCircle(gp, row.X+6, row.Y+row.H/2, 12, ColorBrandGreen)
	}
	gp.drawText(ev.Message, Rect{row.X + 20, row.Y, row.W - 64, row.H}, FontSizeBody, 400, msgCol, gpStringAlignNear)
	ts := ""
	if !ev.At.IsZero() {
		ts = ev.At.Format("15:04")
	}
	gp.drawText(ts, Rect{row.X + row.W - 40, row.Y, 40, row.H}, FontSizeTimestamp, 400, ColorTextMuted, gpStringAlignFar)
}

func paintServersTab(gp *gpGraphics, s *State, lay Layout, dx float32) {
	hdr := shiftRect(lay.ServersHeader, dx, 0)
	count := len(lay.ServersRows)
	if s.Snap.State == "scanning" {
		drawIconEQ(gp, hdr.X+8, hdr.Y+hdr.H/2, 12, ColorBrandGreenHover, s.Anim.EQBars())
		gp.drawText(i18n.T("flyout.status.scanning"), Rect{hdr.X + 20, hdr.Y, 180, hdr.H}, FontSizeSectionCap, 700, ColorBrandGreenHover, gpStringAlignNear)
	} else {
		gp.drawText(i18n.Tf("flyout.servers.header", count), Rect{hdr.X, hdr.Y, 200, hdr.H}, FontSizeSectionCap, 700, ColorTextMuted, gpStringAlignNear)
	}
	gp.drawText(i18n.T("flyout.servers.columns"), Rect{hdr.X + 200, hdr.Y, hdr.W - 200, hdr.H}, FontSizeTimestamp, 400, ColorTextMuted, gpStringAlignFar)

	if count == 0 {
		paintServersEmpty(gp, s, lay, dx)
		return
	}

	vp := shiftRect(lay.ServersViewport, dx, 0)
	gp.setClipRect(vp)
	prevAlpha := gp.alphaMul
	for _, row := range lay.ServersRows {
		if row.Visual.Y+row.Visual.H <= ServerListTop || row.Visual.Y >= ServerListBottom {
			continue
		}
		stagA := s.Anim.RowStaggerAlpha(row.Index)
		stagDY := float32(s.Anim.RowStaggerDY(row.Index))
		gp.alphaMul = prevAlpha * stagA
		paintServerRow(gp, s, row, dx, stagDY)
	}
	gp.alphaMul = prevAlpha
	if lay.MaxScrollY > 0 {
		if s.ScrollY > 0.5 {
			gp.fillRectGradV(Rect{vp.X, vp.Y, vp.W, 12}, ColorBgCanvas, 0x00121212)
		}
		if s.ScrollY < lay.MaxScrollY-0.5 {
			gp.fillRectGradV(Rect{vp.X, vp.Y + vp.H - 20, vp.W, 20}, 0x00121212, ColorBgCanvas)
		}
	}
	gp.resetClip()

	if lay.ScrollbarVisible {
		thumb := shiftRect(lay.ScrollbarThumb, dx, 0)
		gp.fillRoundRect(thumb, RadiusScrollbar, ColorBorderControl)
	}
}

func paintServersEmpty(gp *gpGraphics, s *State, lay Layout, dx float32) {
	cx := LogicalWidth/2 + dx
	drawIconSignalEmpty(gp, cx, 214, 48, ColorTextMuted)
	gp.drawText(i18n.T("flyout.servers.empty_title"), Rect{32 + dx, 252, 336, 22}, FontSizeBrandTitle, 700, ColorTextPrimary, gpStringAlignCenter)
	gp.drawTextWrap(i18n.T("flyout.servers.empty_hint"), Rect{48 + dx, 278, 304, 44}, FontSizeBody, 400, ColorTextSecondary, gpStringAlignCenter)

	cta := scaleRectCenter(shiftRect(lay.ServersEmptyCTA, dx, 0), s.Anim.PressScale(ControlServersEmptyCTA))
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
		bg = LerpARGB(ColorBgActiveTint, 0xFF213A2B, hover)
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
		gp.drawText(fmt.Sprintf("%d", row.Index+1), c1, FontSizeBody, 600, rankCol, gpStringAlignCenter)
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
	if row.Server.PingMs > 0 {
		c4 := shiftRect(row.ColPing, dx, dy)
		gp.drawText(i18n.Tf("flyout.hero.ping_ms", row.Server.PingMs), Rect{c4.X, c4.Y, c4.W - 8, c4.H}, FontSizeBody, 600, PingColor(row.Server.PingMs), gpStringAlignFar)
	}
}

func buildServerSubtitle(idx int, srv ServerItem) string {
	parts := make([]string, 0, 2)
	if srv.Active {
		parts = append(parts, i18n.T("flyout.servers.badge_active"))
	} else if idx == 0 {
		parts = append(parts, i18n.T("flyout.servers.badge_best"))
	}
	if srv.HasCovers {
		parts = append(parts, i18n.T("flyout.hero.covers_on"))
	} else {
		parts = append(parts, i18n.T("flyout.hero.covers_off"))
	}
	return strings.Join(parts, " · ")
}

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
	items := []struct {
		id     ControlID
		rect   Rect
		label  string
		kind   int
		danger bool
	}{
		{ControlUtilFolder, lay.UtilFolderBtn, i18n.T("flyout.settings.folder"), 0, false},
		{ControlUtilLog, lay.UtilLogBtn, i18n.T("flyout.settings.log"), 1, false},
		{ControlUtilUpdate, lay.UtilUpdateBtn, i18n.T("flyout.settings.update"), 2, false},
		{ControlUtilQuit, lay.UtilQuitBtn, i18n.T("flyout.settings.quit"), 3, true},
	}
	hasUpd := s.Snap.LatestReleaseTag != ""
	for _, it := range items {
		r := scaleRectCenter(shiftRect(it.rect, dx, 0), s.Anim.PressScale(it.id))
		hover := s.Anim.HoverAlpha(it.id)
		bg := ColorBgCard
		fg := ColorTextSecondary
		if it.danger {
			bg = LerpARGB(ColorBgCard, ColorBgErrorTint, hover)
			fg = LerpARGB(ColorTextSecondary, ColorErrorRed, hover)
		} else {
			bg = LerpARGB(ColorBgCard, ColorBgElevated, hover)
			fg = LerpARGB(ColorTextSecondary, ColorTextPrimary, hover)
		}
		gp.fillRoundRect(r, RadiusInner, bg)
		gp.strokeRoundRect(r, RadiusInner, ColorBorderSubtle, 1.0)
		cx, cy := r.X+r.W/2, r.Y+13
		switch it.kind {
		case 0:
			drawIconFolder(gp, cx, cy, 14, fg)
		case 1:
			drawIconFileLog(gp, cx, cy, 14, fg)
		case 2:
			drawIconUpdateArrow(gp, cx, cy, 14, fg, hasUpd)
		case 3:
			drawIconPowerQuit(gp, cx, cy, 14, fg)
		}
		gp.drawText(it.label, Rect{r.X + 2, r.Y + 21, r.W - 4, 16}, FontSizeTimestamp, 600, fg, gpStringAlignCenter)
		drawFocusIfFocused(gp, s, it.id, r, RadiusInner, false)
	}
}
