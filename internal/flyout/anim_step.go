package flyout

// Advance steps all active tweens and returns whether another frame is needed
// and the recommended Win32 timer interval (16ms active, 33ms ambient, hold-expiry one-shot, or 0 idle).
func (a *AnimState) Advance(dtSec float64, scanning bool) (bool, uint32) {
	needsMore, intervalMs, _ := a.advanceFrame(dtSec, scanning, true)
	return needsMore, intervalMs
}

func (a *AnimState) advanceFrame(dtSec float64, scanning, quickVisible bool) (needsMore bool, intervalMs uint32, needsPaint bool) {
	return a.advanceFrameSplit(dtSec, dtSec, scanning, quickVisible)
}

// advanceFrameSplit advances visual tweens by visualDtSec and one-shot hold
// timers (CTA/QuickCheck) by holdDtSec so long hold wakeups expire accurately
// without jumping concurrent visual tweens.
func (a *AnimState) advanceFrameSplit(visualDtSec, holdDtSec float64, scanning, quickVisible bool) (needsMore bool, intervalMs uint32, needsPaint bool) {
	if visualDtSec < 0 {
		visualDtSec = 0
	}
	if holdDtSec < 0 {
		holdDtSec = 0
	}
	winActive, paintStill, paintChanged := a.advanceCoreTweens(visualDtSec)
	a.hoverTweens = advanceControlTweens(a.hoverTweens, visualDtSec, a.ReducedMotion, &paintStill, &paintChanged)
	a.pressTweens = advanceControlTweens(a.pressTweens, visualDtSec, a.ReducedMotion, &paintStill, &paintChanged)
	if a.advanceStagger(visualDtSec, &paintChanged) {
		paintStill = true
	}
	ctaDirty, ctaWait := a.advanceCTA(holdDtSec)
	if ctaDirty {
		paintStill = true
		paintChanged = true
	}
	quickDirty, quickWait := a.advanceQuick(holdDtSec)
	if quickDirty {
		paintStill = true
		paintChanged = true
	}
	if a.Hiding && !a.WinAlpha.Active && !a.WinDY.Active {
		a.Visible = false
		a.Hiding = false
		a.hideDone = true
	}
	return a.finishAdvance(visualDtSec, scanning, quickVisible, winActive, paintStill, paintChanged, minPositiveU32(ctaWait, quickWait))
}

func (a *AnimState) finishAdvance(dtSec float64, scanning, quickVisible, winActive, paintStill, paintChanged bool, holdWait uint32) (bool, uint32, bool) {
	eqActive := scanning && !a.ReducedMotion
	if eqActive {
		a.EQTime += dtSec
	}
	quickPulse := quickVisible && a.QuickPhase == QuickChecking && !a.ReducedMotion
	if quickPulse {
		a.QuickPulseTime += dtSec
	}
	if winActive || paintStill {
		return true, FrameIntervalActiveMs, paintChanged || paintStill
	}
	if eqActive || quickPulse {
		return true, FrameIntervalEQMs, true
	}
	if holdWait > 0 {
		return true, holdWait, paintChanged
	}
	return false, 0, paintChanged
}

func minPositiveU32(a, b uint32) uint32 {
	switch {
	case a == 0:
		return b
	case b == 0:
		return a
	case a < b:
		return a
	default:
		return b
	}
}

func (a *AnimState) advanceCoreTweens(dtSec float64) (winActive, paintStill, paintChanged bool) {
	rm := a.ReducedMotion
	if a.WinAlpha.Advance(dtSec, rm) {
		winActive = true
	}
	if a.WinDY.Advance(dtSec, rm) {
		winActive = true
	}
	// TabFade runs a short 80ms alpha crossfade even under ReducedMotion.
	if a.TabFade.Active {
		paintChanged = true
		if a.TabFade.Advance(dtSec, false) {
			paintStill = true
		}
	}
	tws := [10]*Tween{
		&a.TabIndX, &a.TabIndW, &a.TabSlideX,
		&a.PendingAlpha, &a.ScrollY, &a.FocusAlpha,
		&a.CTAScale, &a.CTAErrorMix, &a.QuickMix, &a.UpdateProgressTween,
	}
	for _, tw := range tws {
		if tw.Active {
			paintChanged = true
			if tw.Advance(dtSec, rm) {
				paintStill = true
			}
		}
	}
	for i := range a.SwitchPos {
		if a.SwitchPos[i].Active {
			paintChanged = true
			if a.SwitchPos[i].Advance(dtSec, rm) {
				paintStill = true
			}
		}
	}
	return winActive, paintStill, paintChanged
}

func advanceControlTweens(list []controlTween, dtSec float64, rm bool, paintStill, paintChanged *bool) []controlTween {
	for i := 0; i < len(list); {
		if list[i].tw.Active {
			*paintChanged = true
			if list[i].tw.Advance(dtSec, rm) {
				*paintStill = true
			} else if list[i].tw.Current == 0 {
				list = removeControlTween(list, i)
				continue
			}
		}
		i++
	}
	return list
}

func (a *AnimState) advanceStagger(dtSec float64, paintChanged *bool) bool {
	if !a.StaggerActive {
		return false
	}
	*paintChanged = true
	if a.ReducedMotion {
		a.StaggerActive = false
		return false
	}
	a.StaggerElapsed += dtSec
	totalDur := float64(a.StaggerCount-1)*RowStaggerStep + RowStaggerDur
	if a.StaggerElapsed >= totalDur {
		a.StaggerActive = false
		return false
	}
	return true
}
