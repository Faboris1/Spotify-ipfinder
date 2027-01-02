package flyout

import "math"

// SetCTAPhase transitions the primary CTA state machine.
func (a *AnimState) SetCTAPhase(phase CTAPhase) {
	if a.CTAPhase == phase {
		return
	}
	a.CTAPhase = phase
	a.CTAElapsed = 0
	switch phase {
	case CTALoading:
		a.retargetCTAPair(0, 1, CTALoadingDur, EaseOutCubicKind)
	case CTASuccess:
		a.setCTASuccess()
	case CTAError:
		a.setCTAError()
	default:
		a.retargetCTAPair(0, 1, CTASettleDur, EaseOutCubicKind)
	}
}

func (a *AnimState) retargetCTAPair(errMix, scale, dur float64, ease EaseKind) {
	if a.ReducedMotion {
		a.CTAErrorMix.Snap(errMix)
		a.CTAScale.Snap(scale)
		return
	}
	a.CTAErrorMix.Retarget(errMix, dur, ease)
	a.CTAScale.Retarget(scale, dur, ease)
}

func (a *AnimState) setCTASuccess() {
	if a.ReducedMotion {
		a.CTAErrorMix.Snap(0)
		a.CTAScale.Snap(1)
		return
	}
	a.CTAErrorMix.Retarget(0, CTALoadingDur, EaseOutCubicKind)
	a.CTAScale.Snap(0.96)
	a.CTAScale.Retarget(1, CTASuccessPopDur, EaseOutBackKind)
}

func (a *AnimState) setCTAError() {
	a.CTAScale.Snap(1)
	if a.ReducedMotion {
		a.CTAErrorMix.Snap(1)
		return
	}
	a.CTAErrorMix.Retarget(1, CTAErrorFlashDur, EaseOutCubicKind)
}

// SetQuickPhase transitions the Quick Check feedback state machine.
func (a *AnimState) SetQuickPhase(phase QuickPhase) {
	if a.QuickPhase == phase {
		return
	}
	a.QuickPhase = phase
	a.QuickElapsed = 0
	switch phase {
	case QuickChecking:
		a.QuickPulseTime = 0
		a.retargetQuickMix(0, CTALoadingDur)
	case QuickOK:
		a.retargetQuickMix(1, CTALoadingDur)
	case QuickFail:
		a.retargetQuickMix(1, CTAErrorFlashDur)
	default:
		a.retargetQuickMix(0, QuickSettleDur)
	}
}

func (a *AnimState) retargetQuickMix(target, dur float64) {
	if a.ReducedMotion {
		a.QuickMix.Snap(target)
		return
	}
	a.QuickMix.Retarget(target, dur, EaseOutCubicKind)
}

// CheckmarkProgress returns the stroke-draw completion [0, 1] with 60ms delay.
func (a *AnimState) CheckmarkProgress() float64 {
	if a.CTAPhase != CTASuccess {
		return 0
	}
	if a.ReducedMotion {
		return 1
	}
	return EaseOutCubic(Clamp01((a.CTAElapsed - CTACheckDelay) / CTACheckDur))
}

// ShakeOffsetX returns the error shake horizontal offset in logical pixels.
func (a *AnimState) ShakeOffsetX() float64 {
	if a.CTAPhase != CTAError || a.ReducedMotion {
		return 0
	}
	return DampedShake(a.CTAElapsed / CTAShakeDur)
}

// QuickShakeOffsetX returns the Quick Check fail shake offset (±5px -> 0px).
func (a *AnimState) QuickShakeOffsetX() float64 {
	if a.QuickPhase != QuickFail || a.ReducedMotion {
		return 0
	}
	return DampedShakeAmp(a.QuickElapsed/QuickShakeDur, QuickShakeAmp)
}

func holdWaitMs(remainingSec float64) uint32 {
	if remainingSec <= 0 {
		return 0
	}
	ms := uint32(math.Ceil(remainingSec * 1000))
	if ms < FrameIntervalActiveMs {
		return FrameIntervalActiveMs
	}
	return ms
}

func (a *AnimState) advanceCTA(dtSec float64) (dirty bool, waitMs uint32) {
	if a.CTAPhase != CTASuccess && a.CTAPhase != CTAError {
		return false, 0
	}
	a.CTAElapsed += dtSec
	hold := CTASuccessHold
	if a.CTAPhase == CTAError {
		hold = CTAErrorHold
	}
	if a.CTAElapsed >= hold {
		a.SetCTAPhase(CTAIdle)
		return true, 0
	}
	stillAnimating := a.CTAScale.Active || a.CTAErrorMix.Active
	if !a.ReducedMotion {
		if a.CTAPhase == CTASuccess && a.CheckmarkProgress() < 1 {
			stillAnimating = true
		}
		if a.CTAPhase == CTAError && a.CTAElapsed < CTAShakeDur {
			stillAnimating = true
		}
	}
	if stillAnimating {
		return true, 0
	}
	return false, holdWaitMs(hold - a.CTAElapsed)
}

func (a *AnimState) advanceQuick(dtSec float64) (dirty bool, waitMs uint32) {
	if a.QuickPhase != QuickOK && a.QuickPhase != QuickFail {
		return false, 0
	}
	a.QuickElapsed += dtSec
	if a.QuickElapsed >= QuickHoldDur {
		a.SetQuickPhase(QuickIdle)
		return true, 0
	}
	stillAnimating := a.QuickMix.Active
	if !a.ReducedMotion && a.QuickPhase == QuickFail && a.QuickElapsed < QuickShakeDur {
		stillAnimating = true
	}
	if stillAnimating {
		return true, 0
	}
	return false, holdWaitMs(QuickHoldDur - a.QuickElapsed)
}
