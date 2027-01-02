package main

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

const (
	trayUpdatePollInterval = 15 * time.Minute
	trayUpdateStaleAfter   = 5 * time.Minute
	trayUpdateResumeDelay  = 10 * time.Second
	trayUpdateRateLimitMin = 15 * time.Minute
	trayUpdateRateLimitMax = 60 * time.Minute
)

type updatePollConfig struct {
	initialDelay     time.Duration
	pollInterval     time.Duration
	staleAfter       time.Duration
	powerResumeDelay time.Duration
	backoff          []time.Duration
	rateLimitMin     time.Duration
	rateLimitMax     time.Duration
	disableJitter    bool
}

func defaultUpdatePollConfig() updatePollConfig {
	return updatePollConfig{
		initialDelay:     trayUpdateCheckDelay,
		pollInterval:     trayUpdatePollInterval,
		staleAfter:       trayUpdateStaleAfter,
		powerResumeDelay: trayUpdateResumeDelay,
		backoff:          []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute},
		rateLimitMin:     trayUpdateRateLimitMin,
		rateLimitMax:     trayUpdateRateLimitMax,
	}
}

func (a *trayAdapter) effectivePollConfig() updatePollConfig {
	def := defaultUpdatePollConfig()
	c := a.updatePollCfg
	if c.initialDelay <= 0 {
		c.initialDelay = def.initialDelay
	}
	if c.pollInterval <= 0 {
		c.pollInterval = def.pollInterval
	}
	if c.staleAfter <= 0 {
		c.staleAfter = def.staleAfter
	}
	if c.powerResumeDelay <= 0 {
		c.powerResumeDelay = def.powerResumeDelay
	}
	if len(c.backoff) == 0 {
		c.backoff = def.backoff
	}
	if c.rateLimitMin <= 0 {
		c.rateLimitMin = def.rateLimitMin
	}
	if c.rateLimitMax <= 0 {
		c.rateLimitMax = def.rateLimitMax
	}
	return c
}

func makeReleaseCheckUpdateFunc(checker *updater.ReleaseChecker) func(context.Context) (watchdog.UpdateInfo, error) {
	return func(ctx context.Context) (watchdog.UpdateInfo, error) {
		asset, avail, err := checker.CheckLatest(ctx, "v"+appVersion)
		if err != nil {
			return watchdog.UpdateInfo{}, err
		}
		return watchdog.UpdateInfo{
			LatestTag:  asset.Tag,
			ReleaseURL: asset.ReleaseURL,
			Available:  avail,
		}, nil
	}
}

func formatUpdateCheckError(err error) string {
	var rlErr *updater.RateLimitError
	if errors.As(err, &rlErr) {
		return i18n.T("cli.tray.notify_update_rate_limit")
	}
	if errors.Is(err, updater.ErrReleaseAssetPending) {
		return i18n.T("cli.tray.notify_update_pending")
	}
	return i18n.Tf("cli.tray.notify_update_err", err)
}

func nextErrorPollDelay(cfg updatePollConfig, err error, streak int, now time.Time) (time.Duration, int) {
	var rlErr *updater.RateLimitError
	if errors.As(err, &rlErr) {
		wait := rlErr.RetryAfter
		if wait <= 0 && !rlErr.ResetAt.IsZero() {
			wait = rlErr.ResetAt.Sub(now)
		}
		if wait < cfg.rateLimitMin {
			wait = cfg.rateLimitMin
		}
		if wait > cfg.rateLimitMax {
			wait = cfg.rateLimitMax
		}
		return wait, streak
	}
	idx := streak
	if idx >= len(cfg.backoff) {
		idx = len(cfg.backoff) - 1
	}
	base := cfg.backoff[idx]
	nextStreak := min(streak+1, len(cfg.backoff)-1)
	if !cfg.disableJitter && base >= 10*time.Millisecond {
		jitterMax := int64(base / 10)
		if jitterMax > 0 {
			base += time.Duration(rand.Int64N(jitterMax))
		}
	}
	return base, nextStreak
}

func (a *trayAdapter) wakeUpdateLoop() {
	if a.updateWakeCh == nil {
		return
	}
	select {
	case a.updateWakeCh <- struct{}{}:
	default:
	}
}

func (a *trayAdapter) setUpdatePollInFlight(inFlight bool) {
	a.updatePollMu.Lock()
	a.updatePollInFlight = inFlight
	a.updatePollMu.Unlock()
}

func (a *trayAdapter) recordPollResultLocked(at time.Time, err error, delay time.Duration) {
	a.lastUpdateCheckAt = at
	a.lastUpdateCheckFailed = err != nil
	if err == nil {
		a.rateLimitedUntil = time.Time{}
		return
	}
	var rlErr *updater.RateLimitError
	if errors.As(err, &rlErr) && delay > 0 {
		nextAt := at.Add(delay)
		if nextAt.After(a.rateLimitedUntil) {
			a.rateLimitedUntil = nextAt
		}
	}
}

func (a *trayAdapter) recordPollResult(at time.Time, err error, delay time.Duration) {
	a.updatePollMu.Lock()
	a.recordPollResultLocked(at, err, delay)
	a.updatePollMu.Unlock()
}

func (a *trayAdapter) finishAutoPoll(at time.Time, err error, delay time.Duration) {
	a.updatePollMu.Lock()
	a.recordPollResultLocked(at, err, delay)
	a.updatePollInFlight = false
	a.updatePollMu.Unlock()
}

func (a *trayAdapter) shouldWakeForStaleUpdate(snap watchdog.Snapshot, now time.Time, staleAfter time.Duration) bool {
	if !snap.AutoUpdateCheck || a.checkUpdateBusy.Load() || a.updateBusy.Load() {
		return false
	}
	a.updatePollMu.Lock()
	inFlight := a.updatePollInFlight
	failed := a.lastUpdateCheckFailed
	lastAt := a.lastUpdateCheckAt
	rlUntil := a.rateLimitedUntil
	a.updatePollMu.Unlock()
	if inFlight {
		return false
	}
	if !rlUntil.IsZero() && now.Before(rlUntil) {
		return false
	}
	if failed {
		minRetry := a.effectivePollConfig().backoff[0]
		return lastAt.IsZero() || !now.Before(lastAt.Add(minRetry))
	}
	if snap.UpdateCheckedAt.After(lastAt) {
		lastAt = snap.UpdateCheckedAt
	}
	return lastAt.IsZero() || now.Sub(lastAt) > staleAfter
}

func (a *trayAdapter) onFlyoutShown() {
	cfg := a.effectivePollConfig()
	if a.shouldWakeForStaleUpdate(a.svc.Snapshot(), a.now(), cfg.staleAfter) {
		a.wakeUpdateLoop()
	}
}

func (a *trayAdapter) onPowerResume() {
	if !a.svc.Snapshot().AutoUpdateCheck {
		return
	}
	if !a.resumeWakePending.CompareAndSwap(false, true) {
		return
	}
	started := a.spawn(func() {
		defer a.resumeWakePending.Store(false)
		cfg := a.effectivePollConfig()
		timer := time.NewTimer(cfg.powerResumeDelay)
		defer timer.Stop()
		select {
		case <-a.ctx.Done():
			return
		case <-timer.C:
		}
		if a.shouldWakeForStaleUpdate(a.svc.Snapshot(), a.now(), cfg.staleAfter) {
			a.wakeUpdateLoop()
		}
	})
	if !started {
		a.resumeWakePending.Store(false)
	}
}

func (a *trayAdapter) waitUpdateWake(delay time.Duration) (bool, bool) {
	if delay <= 0 {
		select {
		case <-a.ctx.Done():
			return false, false
		case <-a.updateWakeCh:
			return true, true
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-a.ctx.Done():
		return false, false
	case <-a.updateWakeCh:
		return true, true
	case <-timer.C:
		return true, false
	}
}

func (a *trayAdapter) tryBeginAutoPoll() bool {
	a.updatePollMu.Lock()
	defer a.updatePollMu.Unlock()
	if a.updatePollInFlight || a.checkUpdateBusy.Load() || a.updateBusy.Load() {
		return false
	}
	a.updatePollInFlight = true
	return true
}

func (a *trayAdapter) pollDeferDelay(cfg updatePollConfig, fromWake bool, loopLastAt, now time.Time) (time.Duration, bool, time.Time, bool) {
	a.updatePollMu.Lock()
	lastAt := a.lastUpdateCheckAt
	failed := a.lastUpdateCheckFailed
	rlUntil := a.rateLimitedUntil
	a.updatePollMu.Unlock()

	if !rlUntil.IsZero() && now.Before(rlUntil) {
		return rlUntil.Sub(now), true, lastAt, false
	}
	if a.updateBusy.Load() || a.checkUpdateBusy.Load() {
		return cfg.pollInterval, true, loopLastAt, false
	}
	if !failed && !lastAt.IsZero() {
		if fromWake && now.Sub(lastAt) <= cfg.staleAfter {
			rem := lastAt.Add(cfg.pollInterval).Sub(now)
			if rem <= 0 {
				rem = cfg.pollInterval
			}
			return rem, true, lastAt, true
		}
		if !fromWake && lastAt.After(loopLastAt) {
			if rem := lastAt.Add(cfg.pollInterval).Sub(now); rem > 0 {
				return rem, true, lastAt, true
			}
		}
	}
	if failed && !lastAt.IsZero() {
		if minNext := lastAt.Add(cfg.backoff[0]); now.Before(minNext) {
			return minNext.Sub(now), true, lastAt, false
		}
	}
	return 0, false, loopLastAt, false
}

func (a *trayAdapter) executeOneAutoPoll(cfg updatePollConfig, errStreak int) (delay time.Duration, nextStreak int, lastAt time.Time, stop bool) {
	finished := false
	defer func() {
		if !finished {
			a.setUpdatePollInFlight(false)
		}
	}()
	_, err := a.svc.CheckForUpdate(a.ctx, true)
	now := a.now()
	if a.ctx.Err() != nil {
		return 0, errStreak, now, true
	}
	finished = true
	if err != nil {
		a.log.Printf("auto update check error: %v", err)
		delay, nextStreak = nextErrorPollDelay(cfg, err, errStreak, now)
		a.finishAutoPoll(now, err, delay)
		return delay, nextStreak, now, false
	}
	a.finishAutoPoll(now, nil, 0)
	return cfg.pollInterval, 0, now, false
}

func (a *trayAdapter) notifyUpdateLoopHook() {
	if a.updateLoopHook != nil {
		a.updateLoopHook()
	}
}

func (a *trayAdapter) runAutoUpdateLoop() {
	cfg := a.effectivePollConfig()
	delay := cfg.initialDelay
	if !a.svc.Snapshot().AutoUpdateCheck {
		delay = 0
	}
	errStreak := 0
	var loopLastAt time.Time
	for {
		ok, fromWake := a.waitUpdateWake(delay)
		if !ok {
			return
		}
		if !a.svc.Snapshot().AutoUpdateCheck {
			errStreak, delay = 0, 0
			continue
		}
		if deferDelay, deferred, nextLast, resetStreak := a.pollDeferDelay(cfg, fromWake, loopLastAt, a.now()); deferred {
			delay, loopLastAt = deferDelay, nextLast
			if resetStreak {
				errStreak = 0
			}
			a.notifyUpdateLoopHook()
			continue
		}
		if !a.tryBeginAutoPoll() {
			delay = cfg.pollInterval
			a.notifyUpdateLoopHook()
			continue
		}
		var stop bool
		delay, errStreak, loopLastAt, stop = a.executeOneAutoPoll(cfg, errStreak)
		a.notifyUpdateLoopHook()
		if stop {
			return
		}
	}
}
