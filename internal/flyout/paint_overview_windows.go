//go:build windows

package flyout

import (
	"fmt"
	"math"
	"strings"
	"time"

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
	gp.fillAndStrokeRoundRect(card, RadiusCard, ColorBgCard, ColorBorderSubtle, 1.0)
	paintHeroStatusRow(gp, s, card, now)
	paintHeroIPRow(gp, s, card)
	paintHeroMetaRow(gp, s, card)
	paintSparkline(gp, s.Snap, shiftRect(lay.SparklineBox, dx, 0))
}

func paintHeroStatusRow(gp *gpGraphics, s *State, card Rect, now time.Time) {
	innerL := card.X + 16
	innerR := card.X + card.W - 16
	r1Y := card.Y + 12
	accent := statusColor(s.Snap.State)
	textX := innerL + 14
	textW := float32(206)
	if s.Snap.State == "scanning" {
		drawIconEQ(gp, innerL+6, r1Y+8, 12, ColorBrandGreenHover, s.Anim.EQBars())
		textX = innerL + 18
		textW = 202
	} else {
		gp.fillEllipse(innerL+4, r1Y+8, 4, 4, accent)
	}
	// Always resolve live localized label so RU<->EN switches apply on the same frame.
	gp.drawText(statusLabel(s.Snap.State), Rect{textX, r1Y, textW, 16}, FontSizeBody, 600, accent, gpStringAlignNear)
	rightText := s.FormatNextCheck(now)
	rightCol := ColorTextMuted
	if s.Snap.Failures > 0 && s.Snap.FailThreshold > 0 {
		rightText = i18n.Tf("flyout.hero.failures", s.Snap.Failures, s.Snap.FailThreshold)
		rightCol = ColorWarnAmber
	}
	gp.drawText(rightText, Rect{innerR - 116, r1Y, 116, 16}, FontSizeTimestamp, 400, rightCol, gpStringAlignFar)
}

func paintHeroIPRow(gp *gpGraphics, s *State, card Rect) {
	innerL := card.X + 16
	innerR := card.X + card.W - 16
	r2Y := card.Y + 32
	ipText := s.Snap.ActiveIP
	if ipText == "" {
		ipText = i18n.T("flyout.hero.no_ip")
	}
	gp.drawText(ipText, Rect{innerL, r2Y, 248, 26}, FontSizeHeroIP, 700, ColorTextPrimary, gpStringAlignNear)
	if s.Snap.LastPingMs > 0 {
		pingText := i18n.Tf("flyout.hero.ping_ms", s.Snap.LastPingMs)
		gp.drawText(pingText, Rect{innerR - 88, r2Y, 88, 26}, FontSizeLatencyHero, 700, PingColor(s.Snap.LastPingMs), gpStringAlignFar)
	}
}

func paintHeroMetaRow(gp *gpGraphics, s *State, card Rect) {
	innerL := card.X + 16
	innerR := card.X + card.W - 16
	r3Y := card.Y + 62
	domText := i18n.Tf("flyout.hero.domains", s.Snap.DomainCount)
	domW := gp.measureTextWidth(domText, FontSizeTimestamp, 400)
	gp.drawText(domText, Rect{innerL, r3Y, domW + 4, 16}, FontSizeTimestamp, 400, ColorTextMuted, gpStringAlignNear)
	leftEnd := innerL + domW

	admCol := ColorTextMuted
	admText := i18n.T("flyout.hero.admin_off")
	if s.Snap.IsAdmin {
		admCol = ColorBrandGreen
		admText = i18n.T("flyout.hero.admin_on")
	}
	admW := gp.measureTextWidth(admText, FontSizeTimestamp, 400)
	gp.drawText(admText, Rect{innerR - admW - 2, r3Y, admW + 2, 16}, FontSizeTimestamp, 400, admCol, gpStringAlignFar)
	drawIconShield(gp, innerR-admW-4-5, r3Y+8, 12, admCol, s.Snap.IsAdmin)
	rightStart := innerR - admW - 4 - 10
	paintHeroCoversMeta(gp, s.Snap, r3Y, leftEnd, rightStart)
}

func paintHeroCoversMeta(gp *gpGraphics, snap Snapshot, r3Y, leftEnd, rightStart float32) {
	covText, covIconCol, covTextCol := i18n.T("flyout.hero.covers_off"), ColorTextMuted, ColorTextMuted
	covOK := false
	switch {
	case snap.CoverFallbackIP != "":
		covText, covIconCol, covTextCol, covOK = i18n.T("flyout.hero.cover_fallback"), ColorBrandGreenHover, ColorBrandGreenHover, true
	case snap.HasCovers:
		covText, covIconCol, covTextCol, covOK = i18n.T("flyout.hero.covers_on"), ColorBrandGreen, ColorTextSecondary, true
	}
	covW := gp.measureTextWidth(covText, FontSizeTimestamp, 400)
	covTotal := 12 + 5 + covW
	covX := leftEnd + (rightStart-leftEnd-covTotal)/2
	if covX < leftEnd+8 {
		covX = leftEnd + 8
	}
	if covOK {
		drawIconCheckCircle(gp, covX+6, r3Y+8, 12, covIconCol)
	} else {
		drawIconMinusCircle(gp, covX+6, r3Y+8, 12, covIconCol)
	}
	maxW := min32(covW+4, rightStart-(covX+17)-6)
	if maxW < 0 {
		maxW = 0
	}
	gp.drawText(covText, Rect{covX + 17, r3Y, maxW, 16}, FontSizeTimestamp, 400, covTextCol, gpStringAlignNear)
}

func paintSparkline(gp *gpGraphics, snap Snapshot, box Rect) {
	gp.sparkPts = appendSparklinePoints(gp.sparkPts, snap.PingHistory, box, MaxSparklineSamples)
	pts := gp.sparkPts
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
	gp.sparkSegs = appendCatmullRom(gp.sparkSegs, pts)
	degraded := snap.State == "suspect" || snap.State == "offline" || snap.State == "error" || snap.LastPingMs > 200
	strokeCol, topCol, botCol := ColorBrandGreen, ColorSparkGreenTop, ColorSparkGreenBottom
	if degraded {
		strokeCol, topCol, botCol = ColorWarnAmber, ColorSparkAmberTop, ColorSparkAmberBottom
	}
	gp.drawSparkline(pts, gp.sparkSegs, box.Y+box.H, strokeCol, topCol, botCol)
	last := pts[len(pts)-1]
	glowARGB := (uint32(0x48) << 24) | (strokeCol & 0x00FFFFFF)
	gp.fillEllipse(last.X, last.Y, 5.5, 5.5, glowARGB)
	gp.fillEllipse(last.X, last.Y, 2.8, 2.8, strokeCol)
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
			return strings.Join(strings.Fields(msg), " "), ColorErrorRed
		}
		return i18n.T("flyout.update.err"), ColorErrorRed
	default:
		return i18n.T("flyout.update.subtitle"), ColorTextSecondary
	}
}

func paintUpdateCard(gp *gpGraphics, s *State, lay Layout, dx float32) {
	card := shiftRect(lay.UpdateCard, dx, 0)
	gp.fillAndStrokeRoundRect(card, RadiusCard, ColorBgUpdateTint, ColorUpdateBorder, 1.0)
	topPad := float32(10)
	if card.H < 54 {
		topPad = 7
	}
	title := i18n.T("flyout.settings.update")
	if s.Snap.LatestReleaseTag != "" {
		title = i18n.Tf("flyout.update.title", s.Snap.LatestReleaseTag)
	}
	drawIconUpdateArrowOnBg(gp, card.X+23, card.Y+topPad+9, 14, ColorBrandGreenHover, true, ColorBgUpdateTint)
	gp.drawText(title, Rect{card.X + 36, card.Y + topPad, 180, 18}, FontSizeBody, 700, ColorBrandGreenHover, gpStringAlignNear)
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
	if !isUpdateBusy(s.Snap.UpdateState) {
		btn := scaleRectCenter(base, s.Anim.PressScale(ControlUpdateApply))
		bg := LerpARGB(ColorBrandGreen, ColorBrandGreenHover, s.Anim.HoverAlpha(ControlUpdateApply))
		gp.fillRoundRect(btn, RadiusUpdatePill, bg)
		gp.drawText(i18n.T("flyout.update.btn"), btn, FontSizeBody, 700, ColorTextOnAccent, gpStringAlignCenter)
		drawFocusIfFocused(gp, s, ControlUpdateApply, btn, RadiusUpdatePill, true)
		return
	}
	btn := base
	gp.fillAndStrokeRoundRect(btn, RadiusUpdatePill, ColorBgActiveTint, ColorUpdateBorder, 1.0)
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
	gp.fillAndStrokeRoundRect(card, RadiusCard, ColorBgPendingTint, ColorPendingBorder, 1.0)
	drawIconAlertTriangle(gp, card.X+23, card.Y+19, 14, ColorWarnAmber)
	gp.drawText(i18n.T("flyout.pending.title"), Rect{card.X + 36, card.Y + 10, 202, 18}, FontSizeBody, 700, ColorWarnAmber, gpStringAlignNear)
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

func ctaPhaseLabel(phase CTAPhase) string {
	switch phase {
	case CTALoading:
		return i18n.T("flyout.cta.scanning")
	case CTASuccess:
		return i18n.T("flyout.cta.success")
	case CTAError:
		return i18n.T("flyout.cta.error")
	default:
		return i18n.T("flyout.cta.scan")
	}
}

func drawCTAPhaseIcon(gp *gpGraphics, s *State, cx, cy float32) {
	switch s.Anim.CTAPhase {
	case CTALoading:
		drawIconEQ(gp, cx, cy, 14, ColorTextOnAccent, s.Anim.EQBars())
	case CTASuccess:
		drawIconCheckmark(gp, cx, cy, 16, ColorTextOnAccent, s.Anim.CheckmarkProgress())
	case CTAError:
		drawIconErrorCross(gp, cx, cy, 16, ColorTextOnAccent)
	default:
		drawIconScanRadar(gp, cx, cy, 16, ColorTextOnAccent)
	}
}

func paintPrimaryCTA(gp *gpGraphics, s *State, lay Layout, dx float32) {
	shakeX := float32(s.Anim.ShakeOffsetX())
	ctaScale := s.Anim.CTAScale.Current * s.Anim.PressScale(ControlPrimaryCTA)
	r := scaleRectCenter(shiftRect(lay.PrimaryCTA, dx+shakeX, 0), ctaScale)

	bg := LerpARGB(ColorBrandGreen, ColorBrandGreenHover, s.Anim.HoverAlpha(ControlPrimaryCTA))
	if s.Pressed == ControlPrimaryCTA && s.Anim.CTAPhase == CTAIdle {
		bg = ColorBrandGreenPress
	}
	if s.Anim.CTAErrorMix.Current > 0.01 {
		bg = LerpARGB(bg, ColorErrorRed, s.Anim.CTAErrorMix.Current)
	}
	gp.fillRoundRect(r, RadiusCTA, bg)

	text := ctaPhaseLabel(s.Anim.CTAPhase)
	tw := gp.measureTextWidth(text, FontSizeCTA, 700)
	startX := r.X + (r.W-(16+7+tw))/2
	drawCTAPhaseIcon(gp, s, startX+8, r.Y+r.H/2)
	gp.drawText(text, Rect{startX + 23, r.Y, tw + 4, r.H}, FontSizeCTA, 700, ColorTextOnAccent, gpStringAlignNear)
	drawFocusIfFocused(gp, s, ControlPrimaryCTA, r, RadiusCTA, true)
}

func paintSecondaryButtons(gp *gpGraphics, s *State, lay Layout, dx float32) {
	paintQuickCheckBtn(gp, s, shiftRect(lay.QuickCheckBtn, dx, 0))
	paintSecondaryPill(gp, s, ControlRestartSpotify, shiftRect(lay.RestartSpotifyBtn, dx, 0), i18n.T("flyout.btn.restart_spotify"))
}

func quickCheckEQBars(t float64, reduced bool) [3]float64 {
	return eqBarsWithFreqs(t, reduced, quickEQFreqs)
}

func paintQuickCheckBtn(gp *gpGraphics, s *State, base Rect) {
	shakeX := float32(s.Anim.QuickShakeOffsetX())
	r := scaleRectCenter(shiftRect(base, shakeX, 0), s.Anim.PressScale(ControlQuickCheck))
	hover := s.Anim.HoverAlpha(ControlQuickCheck)
	mix := Clamp01(s.Anim.QuickMix.Current)
	bg, border, borderW, fg, weight, label := quickCheckStyle(s, hover, mix)
	if border != 0 {
		gp.fillAndStrokeRoundRect(r, RadiusSecondaryPill, bg, border, borderW)
	} else {
		gp.fillRoundRect(r, RadiusSecondaryPill, bg)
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
	if maxW < 0 {
		maxW = 0
	}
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
	startX, tw := centeredIconLabelX(gp, r, label, 600)
	fg := LerpARGB(ColorTextSecondary, ColorTextPrimary, hover)
	drawIconRefresh(gp, startX+7, r.Y+r.H/2, 14, fg)
	gp.drawText(label, Rect{startX + 20, r.Y, tw + 4, r.H}, FontSizeBody, 600, fg, gpStringAlignNear)
	drawFocusIfFocused(gp, s, id, r, RadiusSecondaryPill, false)
}

func paintActivityCard(gp *gpGraphics, s *State, lay Layout, dx float32) {
	card := shiftRect(lay.ActivityCard, dx, 0)
	gp.fillAndStrokeRoundRect(card, RadiusCard, ColorBgCard, ColorBorderSubtle, 1.0)
	logBtn := shiftRect(lay.ActivityOpenLog, dx, 0)
	gp.drawText(i18n.T("flyout.activity.header"), Rect{card.X + 12, logBtn.Y, 220, logBtn.H}, FontSizeSectionCap, 700, ColorTextMuted, gpStringAlignNear)
	paintActivityOpenLogBtn(gp, s, logBtn)

	events := s.Snap.Events
	if len(events) == 0 {
		emptyBox := Rect{card.X + 12, card.Y + 34, card.W - 24, card.H - 42}
		gp.drawText(i18n.T("flyout.activity.empty"), emptyBox, FontSizeBody, 400, ColorTextMuted, gpStringAlignCenter)
		return
	}
	for i := 0; i < lay.ActivityRowCount && i < len(events); i++ {
		ev := events[len(events)-1-i]
		paintActivityRow(gp, ev, shiftRect(lay.ActivityRows[i], dx, 0))
	}
}

func paintActivityOpenLogBtn(gp *gpGraphics, s *State, logBtn Rect) {
	hover := s.Anim.HoverAlpha(ControlOpenLog)
	logCol := LerpARGB(ColorTextSecondary, ColorTextPrimary, hover)
	logLabel := i18n.T("flyout.activity.open_log")
	tw := gp.measureTextWidth(logLabel, FontSizeTimestamp, 600)
	const (
		arrowSize float32 = 11
		arrowVis  float32 = 7 // lucide arrow-up-right ink spans ~6.4px of 11px viewBox
		arrowGap  float32 = 3
	)
	contentW := tw + arrowGap + arrowVis
	visW := contentW + 16
	if visW < 46 {
		visW = 46
	}
	if visW > logBtn.W {
		visW = logBtn.W
	}
	pill := Rect{logBtn.X + logBtn.W - visW, logBtn.Y, visW, logBtn.H}
	if hover > 0.01 {
		gp.fillRoundRect(pill, RadiusInner, LerpARGB(ColorBgCard, ColorBgElevated, hover))
	}
	startX := pill.X + (pill.W-contentW)/2
	gp.drawText(logLabel, Rect{startX, pill.Y, tw + 4, pill.H}, FontSizeTimestamp, 600, logCol, gpStringAlignNear)
	drawIconExternalArrow(gp, startX+tw+arrowGap+arrowVis/2, pill.Y+pill.H/2, arrowSize, logCol)
	drawFocusIfFocused(gp, s, ControlOpenLog, pill, RadiusInner, false)
}

func paintActivityRow(gp *gpGraphics, ev EventItem, row Rect) {
	msgCol := ColorTextSecondary
	switch strings.ToLower(ev.Level) {
	case "warn", "warning":
		msgCol = ColorWarnAmber
		drawIconAlertTriangle(gp, row.X+6, row.Y+row.H/2, 12, ColorWarnAmber)
	case "error", "err", "fail":
		msgCol = ColorErrorRed
		drawIconErrorCross(gp, row.X+6, row.Y+row.H/2, 12, ColorErrorRed)
	default:
		drawIconCheckCircle(gp, row.X+6, row.Y+row.H/2, 12, ColorBrandGreen)
	}
	msgW := row.W - 60
	if msgW < 0 {
		msgW = 0
	}
	gp.drawText(ev.Message, Rect{row.X + 18, row.Y, msgW, row.H}, FontSizeBody, 400, msgCol, gpStringAlignNear)
	ts := ""
	if !ev.At.IsZero() {
		ts = ev.At.Format("15:04")
	}
	gp.drawText(ts, Rect{row.X + row.W - 40, row.Y, 40, row.H}, FontSizeTimestamp, 400, ColorTextMuted, gpStringAlignFar)
}
