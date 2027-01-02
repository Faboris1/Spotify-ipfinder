package main

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/autostart"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	elevatedUpdateTimeout    = 3 * time.Minute
	oldBinaryCleanupAttempts = 5
	oldBinaryCleanupInterval = 200 * time.Millisecond
)

func cleanupOldBinaryWithRetry(ctx context.Context, exePath string, attempts int, interval time.Duration) {
	if strings.TrimSpace(exePath) == "" {
		return
	}
	oldPath := exePath + ".old"
	total := max(1, attempts)
	for i := range total {
		if rp, rpErr := winutil.IsReparsePoint(oldPath); rpErr == nil && rp {
			return
		}
		info, statErr := os.Lstat(oldPath)
		if errors.Is(statErr, os.ErrNotExist) {
			return
		}
		if statErr == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
			return
		}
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
	if runtime.GOOS == "windows" && a.d.isAdmin != nil && a.d.isAdmin() && winutil.IsElevated() {
		return prepareAdminStagingDir(defaultElevatedDeps(), "")
	}
	if a.dataDir != "" {
		if err := winutil.CheckNoSymlinkAncestors(a.dataDir); err == nil {
			if err := os.MkdirAll(a.dataDir, 0o700); err == nil {
				if dir, tmpErr := os.MkdirTemp(a.dataDir, "spotify-ipfinder-update-*"); tmpErr == nil {
					return dir, nil
				}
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
	if err := winutil.CheckNoSymlinkAncestors(cand); err != nil {
		return ""
	}
	info, err := os.Lstat(cand)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ""
	}
	return cand
}

func (a *trayAdapter) applyUpdateDirect(hooks trayUpdateHooks, targetExe, secondaryExe, stagedExe, sha256Hex string) error {
	appliedSecondary := secondaryExe != "" && !pathsEqual(secondaryExe, targetExe)
	if appliedSecondary {
		if err := hooks.applyBinary(secondaryExe, stagedExe, sha256Hex); err != nil {
			return err
		}
	}
	if err := hooks.applyBinary(targetExe, stagedExe, sha256Hex); err != nil {
		return err
	}
	if appliedSecondary {
		hooks.cleanupOldBinary(secondaryExe)
	}
	return nil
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
	return a.forwardTrayArgs()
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

func (a *trayAdapter) finishInstallRelaunch(hooks trayUpdateHooks, targetExe, tag string) {
	a.log.Printf("update %s installed to %s", tag, targetExe)
	a.notify(i18n.T("cli.tray.notify_updates"), i18n.Tf("cli.tray.notify_update_installing", tag))
	a.setUpdateStatus("restarting", 100, "")
	a.refresh()
	if a.ctx != nil && a.ctx.Err() != nil {
		a.setUpdateStatus("", 0, "")
		return
	}
	if err := hooks.relaunch(targetExe, a.updateForwardArgs()); err != nil {
		a.failUpdate(err)
		return
	}
	a.Quit()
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
	a.finishInstallRelaunch(hooks, targetExe, asset.Tag)
}

func (a *trayAdapter) handleManualCheckResult() {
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
		a.handleManualCheckResult()
	})
	if !started {
		a.clearCheckingStatus()
		a.checkUpdateBusy.Store(false)
	}
}

func (a *trayAdapter) InstallUpdate() {
	if a.isDryRun() {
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
