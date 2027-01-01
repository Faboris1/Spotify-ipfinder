package main

import (
	"context"
	"errors"
	"maps"
	"math/rand/v2"
	"os"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/autostart"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	elevatedUpdateTimeout    = 3 * time.Minute
	oldBinaryCleanupAttempts = 5
	oldBinaryCleanupInterval = 200 * time.Millisecond
	trayUpdatePollInterval   = 15 * time.Minute
	trayUpdateStaleAfter     = 5 * time.Minute
	trayUpdateResumeDelay    = 10 * time.Second
	trayUpdateRateLimitMin   = 15 * time.Minute
	trayUpdateRateLimitMax   = 60 * time.Minute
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
	if delay > 0 {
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
			errStreak = 0
			delay = 0
			continue
		}
		if deferDelay, deferred, nextLast, resetStreak := a.pollDeferDelay(cfg, fromWake, loopLastAt, a.now()); deferred {
			delay = deferDelay
			loopLastAt = nextLast
			if resetStreak {
				errStreak = 0
			}
			continue
		}
		if !a.tryBeginAutoPoll() {
			delay = cfg.pollInterval
			continue
		}
		_, err := a.svc.CheckForUpdate(a.ctx, true)
		now := a.now()
		if a.ctx.Err() != nil {
			a.setUpdatePollInFlight(false)
			return
		}
		loopLastAt = now
		if err != nil {
			a.log.Printf("auto update check error: %v", err)
			delay, errStreak = nextErrorPollDelay(cfg, err, errStreak, now)
			a.finishAutoPoll(now, err, delay)
			continue
		}
		a.finishAutoPoll(now, nil, 0)
		errStreak = 0
		delay = cfg.pollInterval
	}
}

func cleanupOldBinaryWithRetry(ctx context.Context, exePath string, attempts int, interval time.Duration) {
	if strings.TrimSpace(exePath) == "" {
		return
	}
	oldPath := exePath + ".old"
	total := max(1, attempts)
	for i := range total {
		updater.CleanupOldBinary(exePath)
		if _, err := os.Lstat(oldPath); errors.Is(err, os.ErrNotExist) {
			return
		}
		if i+1 >= total {
			return
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

type trayUpdateHooks struct {
	fetchAsset        func(ctx context.Context, currentVersion string) (updater.ReleaseAsset, bool, error)
	downloadVerify    func(ctx context.Context, asset updater.ReleaseAsset, destDir string, onProgress func(downloaded, total int64)) (string, error)
	applyBinary       func(targetExe, stagedExe, expectedSHA256 string) error
	cleanupOldBinary  func(exePath string)
	needsElevation    func(targetExe string) bool
	relaunch          func(exePath string, args []string) error
	resolveExe        func() (string, error)
	secondaryExePath  func() string
	runElevatedUpdate func(ctx context.Context, req elevate.ElevatedUpdateRequest) (elevate.ElevatedResult, error)
}

func defaultRunElevatedUpdate(d deps) func(context.Context, elevate.ElevatedUpdateRequest) (elevate.ElevatedResult, error) {
	baseRunner := resolveElevatedRunner(d)
	return func(ctx context.Context, req elevate.ElevatedUpdateRequest) (elevate.ElevatedResult, error) {
		runner := func(args []string, timeout time.Duration) (int, error) {
			return baseRunner(ctx, args, timeout)
		}
		return elevate.RunHelperWithResult("", "update", runner, func(reqP, resP string) []string {
			return []string{"--elevated-update", reqP, "--elevated-result", resP}
		}, req, elevatedUpdateTimeout)
	}
}

func (a *trayAdapter) effectiveUpdateHooks() trayUpdateHooks {
	h := a.updateHooks
	if h.fetchAsset == nil {
		if a.releaseChecker != nil {
			h.fetchAsset = a.releaseChecker.CheckLatest
		} else {
			h.fetchAsset = func(ctx context.Context, currentVersion string) (updater.ReleaseAsset, bool, error) {
				return updater.FetchLatestAsset(ctx, nil, updater.LatestReleaseAPIURL, currentVersion)
			}
		}
	}
	if h.downloadVerify == nil {
		h.downloadVerify = func(ctx context.Context, asset updater.ReleaseAsset, destDir string, onProgress func(downloaded, total int64)) (string, error) {
			return updater.DownloadAndVerify(ctx, nil, asset, destDir, onProgress)
		}
	}
	if h.applyBinary == nil {
		h.applyBinary = updater.ApplyBinary
	}
	if h.cleanupOldBinary == nil {
		h.cleanupOldBinary = updater.CleanupOldBinary
	}
	if h.needsElevation == nil {
		h.needsElevation = updater.NeedsElevation
	}
	if h.relaunch == nil {
		h.relaunch = updater.RelaunchUpdated
	}
	if h.resolveExe == nil {
		h.resolveExe = resolveExecutablePath
	}
	if h.secondaryExePath == nil {
		h.secondaryExePath = autostart.ProtectedExePath
	}
	if h.runElevatedUpdate == nil {
		h.runElevatedUpdate = defaultRunElevatedUpdate(a.d)
	}
	return h
}

func (a *trayAdapter) setUpdateStatus(state string, progress int, errMsg string) {
	a.updateMu.Lock()
	a.updateState = state
	a.updateProgress = progress
	a.updateError = errMsg
	a.updateMu.Unlock()
}

func (a *trayAdapter) clearCheckingStatus() {
	a.updateMu.Lock()
	if a.updateState == "checking" {
		a.updateState = ""
		a.updateProgress = 0
		a.updateError = ""
	}
	a.updateMu.Unlock()
}

func (a *trayAdapter) updateStatus() (string, int, string) {
	a.updateMu.RLock()
	defer a.updateMu.RUnlock()
	return a.updateState, a.updateProgress, a.updateError
}

func (a *trayAdapter) failUpdate(err error) {
	a.setUpdateStatus("error", 0, err.Error())
	a.log.Printf("update install error: %v", err)
	msg := i18n.Tf("cli.tray.notify_update_install_e", err)
	a.svc.RecordUpdateError(msg)
	a.notify(i18n.T("cli.tray.notify_updates"), msg)
	a.refresh()
}

func (a *trayAdapter) makeUpdateTempDir() (string, error) {
	if a.dataDir != "" {
		if err := os.MkdirAll(a.dataDir, 0o700); err == nil {
			if dir, tmpErr := os.MkdirTemp(a.dataDir, "spotify-ipfinder-update-*"); tmpErr == nil {
				return dir, nil
			}
		}
	}
	return os.MkdirTemp("", "spotify-ipfinder-update-*")
}

func (a *trayAdapter) resolveSecondaryUpdateTarget(hooks trayUpdateHooks, targetExe string) string {
	cand := hooks.secondaryExePath()
	if cand == "" || pathsEqual(cand, targetExe) {
		return ""
	}
	if rp, err := winutil.IsReparsePoint(cand); err != nil || rp {
		return ""
	}
	info, err := os.Lstat(cand)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ""
	}
	return cand
}

func (a *trayAdapter) applyUpdateDirect(hooks trayUpdateHooks, targetExe, secondaryExe, stagedExe, sha256Hex string) error {
	if secondaryExe != "" && !pathsEqual(secondaryExe, targetExe) {
		if err := hooks.applyBinary(secondaryExe, stagedExe, sha256Hex); err != nil {
			return err
		}
		hooks.cleanupOldBinary(secondaryExe)
	}
	return hooks.applyBinary(targetExe, stagedExe, sha256Hex)
}

func (a *trayAdapter) runElevatedSelfUpdate(hooks trayUpdateHooks, targetExe, secondaryExe, expectedTag string) (string, bool, error) {
	a.setUpdateStatus("installing", 100, "")
	a.refresh()
	_, err := hooks.runElevatedUpdate(a.ctx, elevate.ElevatedUpdateRequest{
		TargetExe:    targetExe,
		SecondaryExe: secondaryExe,
		ExpectedTag:  expectedTag,
		CurrentVer:   "v" + appVersion,
		Lang:         string(i18n.Current()),
	})
	if errors.Is(err, elevate.ErrUACCancelled) {
		return "", true, nil
	}
	if err != nil {
		return "", false, err
	}
	return targetExe, false, nil
}

func (a *trayAdapter) downloadAndApplyDirect(hooks trayUpdateHooks, targetExe, secondaryExe string, asset updater.ReleaseAsset) (string, bool, error) {
	tmpDir, err := a.makeUpdateTempDir()
	if err != nil {
		return "", false, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	a.setUpdateStatus("downloading", 0, "")
	a.refresh()
	stagedExe, err := hooks.downloadVerify(a.ctx, asset, tmpDir, a.makeDownloadProgressFn())
	if err != nil {
		return "", false, err
	}
	a.setUpdateStatus("installing", 100, "")
	a.refresh()
	if err := a.applyUpdateDirect(hooks, targetExe, secondaryExe, stagedExe, asset.SHA256); err != nil {
		return "", false, err
	}
	return targetExe, false, nil
}

func (a *trayAdapter) updateForwardArgs() []string {
	a.cfgMu.Lock()
	cfg := a.cfg
	explicit := maps.Clone(a.explicit)
	a.cfgMu.Unlock()
	cfg.Silent = false
	delete(explicit, "silent")
	return buildForwardArgs(cfg, explicit, "--tray --from-elevation-restart")
}

func (a *trayAdapter) makeDownloadProgressFn() func(downloaded, total int64) {
	lastPct := -1
	lastState := ""
	return func(downloaded, total int64) {
		if total <= 0 {
			return
		}
		pct := int(downloaded * 100 / total)
		if pct < 0 {
			pct = 0
		} else if pct > 100 {
			pct = 100
		}
		state := "downloading"
		if downloaded >= total {
			state = "verifying"
		}
		if pct != lastPct || state != lastState {
			lastPct = pct
			lastState = state
			a.setUpdateStatus(state, pct, "")
			a.refresh()
		}
	}
}

func (a *trayAdapter) stageAndApplyUpdate(hooks trayUpdateHooks, asset updater.ReleaseAsset) (string, bool, error) {
	targetExe, err := hooks.resolveExe()
	if err != nil {
		return "", false, err
	}
	secondaryExe := a.resolveSecondaryUpdateTarget(hooks, targetExe)
	needsAdmin := !a.d.isAdmin() && (hooks.needsElevation(targetExe) || (secondaryExe != "" && hooks.needsElevation(secondaryExe)))
	if needsAdmin {
		return a.runElevatedSelfUpdate(hooks, targetExe, secondaryExe, asset.Tag)
	}
	return a.downloadAndApplyDirect(hooks, targetExe, secondaryExe, asset)
}

func (a *trayAdapter) runInstallUpdate() {
	defer a.updateBusy.Store(false)
	hooks := a.effectiveUpdateHooks()
	a.setUpdateStatus("checking", 0, "")
	a.refresh()

	asset, avail, err := hooks.fetchAsset(a.ctx, "v"+appVersion)
	if err != nil {
		a.failUpdate(err)
		return
	}
	if !avail {
		a.svc.ClearLatestRelease()
		a.setUpdateStatus("", 0, "")
		a.notify(i18n.T("cli.tray.notify_updates"), i18n.Tf("cli.tray.notify_update_latest", appVersion))
		a.refresh()
		return
	}
	targetExe, cancelled, err := a.stageAndApplyUpdate(hooks, asset)
	if cancelled {
		a.setUpdateStatus("", 0, "")
		a.log.Printf("update cancelled by user (UAC)")
		a.refresh()
		return
	}
	if err != nil {
		a.failUpdate(err)
		return
	}
	a.log.Printf("update %s installed to %s", asset.Tag, targetExe)
	a.notify(i18n.T("cli.tray.notify_updates"), i18n.Tf("cli.tray.notify_update_installing", asset.Tag))
	a.setUpdateStatus("restarting", 100, "")
	a.refresh()
	if err := hooks.relaunch(targetExe, a.updateForwardArgs()); err != nil {
		a.failUpdate(err)
		return
	}
	a.Quit()
}

func (a *trayAdapter) CheckUpdate() {
	a.updatePollMu.Lock()
	if a.updateBusy.Load() || a.updatePollInFlight || !a.checkUpdateBusy.CompareAndSwap(false, true) {
		a.updatePollMu.Unlock()
		return
	}
	a.updatePollMu.Unlock()

	a.setUpdateStatus("checking", 0, "")
	a.refresh()
	started := a.spawn(func() {
		defer a.checkUpdateBusy.Store(false)
		info, err := a.svc.CheckForUpdate(a.ctx, false)
		a.clearCheckingStatus()
		if a.ctx.Err() != nil {
			return
		}
		now := a.now()
		if err != nil {
			a.log.Printf("update check error: %v", err)
			delay, _ := nextErrorPollDelay(a.effectivePollConfig(), err, 0, now)
			a.recordPollResult(now, err, delay)
			a.wakeUpdateLoop()
			msg := formatUpdateCheckError(err)
			a.svc.RecordUpdateError(msg)
			a.notify(i18n.T("cli.tray.notify_updates"), msg)
			return
		}
		a.recordPollResult(now, nil, 0)
		a.wakeUpdateLoop()
		if info.Available {
			a.notify(i18n.T("cli.tray.notify_update_avail"), info.LatestTag)
		} else {
			a.notify(i18n.T("cli.tray.notify_updates"), i18n.Tf("cli.tray.notify_update_latest", appVersion))
		}
	})
	if !started {
		a.clearCheckingStatus()
		a.checkUpdateBusy.Store(false)
	}
}

func (a *trayAdapter) InstallUpdate() {
	if a.cfg.DryRun {
		a.notify(i18n.T("cli.step.dry_run"), i18n.T("flyout.update.subtitle"))
		return
	}
	a.updatePollMu.Lock()
	if a.checkUpdateBusy.Load() || !a.updateBusy.CompareAndSwap(false, true) {
		a.updatePollMu.Unlock()
		return
	}
	a.updatePollMu.Unlock()
	if !a.spawn(a.runInstallUpdate) {
		a.updateBusy.Store(false)
	}
}
