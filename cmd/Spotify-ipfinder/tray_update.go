package main

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/autostart"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
)

const elevatedUpdateTimeout = 60 * time.Second

type trayUpdateHooks struct {
	fetchAsset        func(ctx context.Context, currentVersion string) (updater.ReleaseAsset, bool, error)
	downloadVerify    func(ctx context.Context, asset updater.ReleaseAsset, destDir string, onProgress func(downloaded, total int64)) (string, error)
	applyBinary       func(targetExe, stagedExe, expectedSHA256 string) error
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
		runtimeDir := ""
		if dir := filepath.Dir(req.StagedExe); strings.HasPrefix(filepath.Base(dir), "spotify-ipfinder-update-") {
			runtimeDir = dir
		}
		return elevate.RunHelperWithResult(runtimeDir, "update", runner, func(reqP, resP string) []string {
			return []string{"--elevated-update", reqP, "--elevated-result", resP}
		}, req, elevatedUpdateTimeout)
	}
}

func (a *trayAdapter) effectiveUpdateHooks() trayUpdateHooks {
	h := a.updateHooks
	if h.fetchAsset == nil {
		h.fetchAsset = func(ctx context.Context, currentVersion string) (updater.ReleaseAsset, bool, error) {
			return updater.FetchLatestAsset(ctx, nil, updater.LatestReleaseAPIURL, currentVersion)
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

func (a *trayAdapter) updateStatus() (string, int, string) {
	a.updateMu.RLock()
	defer a.updateMu.RUnlock()
	return a.updateState, a.updateProgress, a.updateError
}

func (a *trayAdapter) failUpdate(err error) {
	a.setUpdateStatus("error", 0, err.Error())
	a.log.Printf("update install error: %v", err)
	a.notify(i18n.T("cli.tray.notify_updates"), i18n.Tf("cli.tray.notify_update_install_e", err))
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
	info, err := os.Lstat(cand)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ""
	}
	return cand
}

func (a *trayAdapter) applyUpdateBinary(hooks trayUpdateHooks, targetExe, secondaryExe, stagedExe, sha256Hex string) error {
	if a.d.isAdmin() || (!hooks.needsElevation(targetExe) && secondaryExe == "") {
		if err := hooks.applyBinary(targetExe, stagedExe, sha256Hex); err != nil {
			return err
		}
		if secondaryExe != "" && !pathsEqual(secondaryExe, targetExe) {
			return hooks.applyBinary(secondaryExe, stagedExe, sha256Hex)
		}
		return nil
	}
	_, err := hooks.runElevatedUpdate(a.ctx, elevate.ElevatedUpdateRequest{
		TargetExe:          targetExe,
		SecondaryTargetExe: secondaryExe,
		StagedExe:          stagedExe,
		ExpectedSHA256:     sha256Hex,
	})
	return err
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
	tmpDir, err := a.makeUpdateTempDir()
	if err != nil {
		return "", false, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	stagedExe, err := hooks.downloadVerify(a.ctx, asset, tmpDir, a.makeDownloadProgressFn())
	if err != nil {
		return "", false, err
	}
	a.setUpdateStatus("installing", 100, "")
	a.refresh()

	targetExe, err := hooks.resolveExe()
	if err != nil {
		return "", false, err
	}
	secondaryExe := a.resolveSecondaryUpdateTarget(hooks, targetExe)
	if err := a.applyUpdateBinary(hooks, targetExe, secondaryExe, stagedExe, asset.SHA256); err != nil {
		if errors.Is(err, elevate.ErrUACCancelled) {
			return "", true, nil
		}
		return "", false, err
	}
	return targetExe, false, nil
}

func (a *trayAdapter) runInstallUpdate() {
	defer a.updateBusy.Store(false)
	hooks := a.effectiveUpdateHooks()
	a.setUpdateStatus("downloading", 0, "")
	a.refresh()

	asset, avail, err := hooks.fetchAsset(a.ctx, "v"+appVersion)
	if err != nil {
		a.failUpdate(err)
		return
	}
	if !avail {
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

func (a *trayAdapter) InstallUpdate() {
	if a.cfg.DryRun {
		a.notify(i18n.T("cli.step.dry_run"), i18n.T("flyout.update.subtitle"))
		return
	}
	if !a.updateBusy.CompareAndSwap(false, true) {
		return
	}
	if !a.spawn(a.runInstallUpdate) {
		a.updateBusy.Store(false)
	}
}
