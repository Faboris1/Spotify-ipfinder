package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/autostart"
	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/tray"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

const (
	elevationMutexRetry   = 20 * time.Second
	trayUpdateCheckDelay  = 5 * time.Second
	autostartQueryTimeout = 5 * time.Second
)

func durationToPingMs(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return max(1, int(d.Round(time.Millisecond).Milliseconds()))
}

type trayAdapter struct {
	ctx                   context.Context
	cancel                context.CancelFunc
	cfgMu                 sync.Mutex
	cfg                   config
	explicit              map[string]bool
	dataDir               string
	logPath               string
	log                   *rotatingLog
	svc                   *watchdog.Service
	autostart             atomic.Bool
	autostartBusy         atomic.Bool
	checkUpdateBusy       atomic.Bool
	updateBusy            atomic.Bool
	updateMu              sync.RWMutex
	updateState           string
	updateProgress        int
	updateError           string
	updateHooks           trayUpdateHooks
	releaseChecker        *updater.ReleaseChecker
	updateWakeCh          chan struct{}
	updatePollCfg         updatePollConfig
	updatePollMu          sync.Mutex
	updatePollInFlight    bool
	lastUpdateCheckFailed bool
	lastUpdateCheckAt     time.Time
	rateLimitedUntil      time.Time
	resumeWakePending     atomic.Bool
	pingRefreshBusy       atomic.Bool
	pingPollCfg           pingPollConfig
	quickBusy             atomic.Bool
	quickMu               sync.RWMutex
	quickState            string
	quickPingMs           int
	quickSeq              uint64
	spawnMu               sync.Mutex
	closing               bool
	wg                    sync.WaitGroup
	ctrlMu                sync.RWMutex
	ctrl                  *tray.Controller
	d                     deps
}

func (a *trayAdapter) now() time.Time {
	if a.d.now != nil {
		return a.d.now()
	}
	return time.Now()
}

func (a *trayAdapter) setController(ctrl *tray.Controller) {
	a.ctrlMu.Lock()
	a.ctrl = ctrl
	a.ctrlMu.Unlock()
}

func (a *trayAdapter) refresh() {
	a.ctrlMu.RLock()
	ctrl := a.ctrl
	a.ctrlMu.RUnlock()
	if ctrl != nil {
		ctrl.Refresh()
	}
}

func (a *trayAdapter) notify(title, msg string) {
	if a.ctx != nil && a.ctx.Err() != nil {
		return
	}
	a.ctrlMu.RLock()
	ctrl := a.ctrl
	a.ctrlMu.RUnlock()
	if ctrl != nil {
		ctrl.Notify(title, msg)
	}
	if a.log != nil {
		a.log.Printf("notify: %s — %s", title, msg)
	}
}

func (a *trayAdapter) openTarget(target string) error {
	if a.d.openTarget != nil {
		return a.d.openTarget(target)
	}
	return tray.OpenTarget(target)
}

func (a *trayAdapter) queryAutostart(ctx context.Context) (bool, error) {
	if a.d.autostartQuery != nil {
		return a.d.autostartQuery(ctx)
	}
	return autostart.QueryInstalled(ctx)
}

func (a *trayAdapter) spawn(fn func()) bool {
	return a.spawnInternal(fn, true)
}

func (a *trayAdapter) spawnQuiet(fn func()) bool {
	return a.spawnInternal(fn, false)
}

func (a *trayAdapter) spawnInternal(fn func(), refreshAfter bool) bool {
	a.spawnMu.Lock()
	if a.closing {
		a.spawnMu.Unlock()
		return false
	}
	a.wg.Add(1)
	a.spawnMu.Unlock()
	go func() {
		defer a.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				a.log.Printf("tray worker panic: %v\n%s", r, debug.Stack())
			}
		}()
		fn()
		if refreshAfter {
			a.refresh()
		}
	}()
	return true
}

func (a *trayAdapter) closeAndWait() {
	a.spawnMu.Lock()
	a.closing = true
	a.spawnMu.Unlock()
	a.wg.Wait()
}

func mapWatchdogToTray(s watchdog.Snapshot, autostartInstalled bool) tray.StateSnapshot {
	out := tray.StateSnapshot{
		State: string(s.State), StatusText: s.StatusText, ActiveIP: s.ActiveIP,
		DomainCount: s.DomainCount, HasCovers: s.HasCovers,
		LastPingMs: s.LastPingMs, PingHistory: slices.Clone(s.PingHistory),
		NextCheckAt: s.NextCheckAt, Failures: s.Failures, FailThreshold: s.FailThreshold,
		WatchdogEnabled: s.WatchdogEnabled, ManualPaused: s.ManualPaused,
		AutoRestartSpotify: s.AutoRestartSpotify, NotificationsEnabled: s.NotificationsEnabled,
		AutoUpdateCheck: s.AutoUpdateCheck, CoverFallbackIP: s.CoverFallbackIP,
		IsAdmin: s.IsAdmin, HasPending: s.PendingApply != nil,
		AutostartInstalled: autostartInstalled, Version: appVersion,
		Lang:             strings.ToUpper(string(i18n.Current())),
		LatestReleaseTag: s.LatestReleaseTag, LatestReleaseURL: s.LatestReleaseURL,
		Events:  mapWatchdogEvents(s.Events),
		Choices: mapWatchdogChoices(s.LastResults, s.ActiveIP),
	}
	if s.PendingApply != nil {
		out.PendingIP = s.PendingApply.IP
		out.PendingPassed = s.PendingApply.PassedCount
		out.PendingTotal = s.PendingApply.TotalDomains
		out.PendingPingMs = durationToPingMs(s.PendingApply.Latency)
	}
	return out
}

func mapWatchdogEvents(events []watchdog.Event) []tray.Event {
	if len(events) == 0 {
		return nil
	}
	out := make([]tray.Event, len(events))
	for i, ev := range events {
		out[i] = tray.Event{At: ev.At, Level: ev.Level, Message: ev.Message}
	}
	return out
}

func mapWatchdogChoices(results []storage.ResultEntry, activeIP string) []tray.IPChoice {
	if len(results) == 0 {
		return nil
	}
	out := make([]tray.IPChoice, 0, len(results))
	for _, r := range results {
		pingMs := 0
		if !r.LatencyFailed && r.Latency > 0 {
			pingMs = durationToPingMs(r.Latency)
		}
		hasCovers := slices.Contains(r.PassedDomains, miscCDNHost)
		out = append(out, tray.IPChoice{
			IP: r.IP, Passed: r.PassedCount, Total: r.TotalDomains,
			PingMs: pingMs, Working: r.Working, HasCovers: hasCovers, Active: r.IP == activeIP,
		})
	}
	return out
}

func (a *trayAdapter) setQuickState(state string, pingMs int) {
	a.quickMu.Lock()
	a.quickState = state
	a.quickPingMs = pingMs
	a.quickSeq++
	a.quickMu.Unlock()
}

func (a *trayAdapter) quickStatus() (string, int, uint64) {
	a.quickMu.RLock()
	defer a.quickMu.RUnlock()
	return a.quickState, a.quickPingMs, a.quickSeq
}

func (a *trayAdapter) Snapshot() tray.StateSnapshot {
	snap := mapWatchdogToTray(a.svc.Snapshot(), a.autostart.Load())
	snap.QuickCheckState, snap.QuickCheckPingMs, snap.QuickCheckSeq = a.quickStatus()
	snap.UpdateState, snap.UpdateProgress, snap.UpdateError = a.updateStatus()
	return snap
}

func (a *trayAdapter) ScanNow() {
	a.spawnQuiet(func() {
		sum := a.svc.FullScanAndApply(a.ctx, "tray", true, true)
		a.log.Printf("scan: working=%d applied=%v pending=%v busy=%v msg=%s", sum.Working, sum.Applied, sum.Pending, sum.Busy, sum.Message)
		if sum.Busy && sum.Message != "" {
			a.notify(i18n.T("cli.tray.notify_scan"), sum.Message)
		}
	})
}

func (a *trayAdapter) LightCheck() {
	if !a.quickBusy.CompareAndSwap(false, true) {
		return
	}
	a.setQuickState("checking", 0)
	a.refresh()
	started := a.spawn(func() {
		defer a.quickBusy.Store(false)
		ok, ip, lat := a.svc.RunManualLightCheck(a.ctx)
		a.log.Printf("light check: ok=%v latency=%s ip=%s", ok, lat.Round(time.Millisecond), ip)
		if ok {
			a.setQuickState("ok", durationToPingMs(lat))
			return
		}
		a.setQuickState("fail", 0)
		a.notify(i18n.T("cli.tray.notify_check"), i18n.T("watchdog.event_quick_fail"))
	})
	if !started {
		a.setQuickState("", 0)
		a.quickBusy.Store(false)
		a.refresh()
	}
}

func (a *trayAdapter) ApplyPending() {
	a.spawnQuiet(func() {
		ok, msg := a.svc.ApplyPending(a.ctx)
		a.log.Printf("apply pending: ok=%v msg=%s", ok, msg)
		if msg != "" {
			a.notify(i18n.T("cli.tray.notify_apply"), msg)
		}
	})
}

func (a *trayAdapter) PickIP(ip string) {
	a.spawnQuiet(func() {
		sum := a.svc.ApplySpecificIP(a.ctx, ip, true)
		a.log.Printf("pick ip %s: applied=%v msg=%s", ip, sum.Applied, sum.Message)
		if (sum.Busy || sum.Scanned > 0) && sum.Message != "" {
			a.notify(i18n.T("cli.tray.notify_pick"), sum.Message)
		}
	})
}

func (a *trayAdapter) ToggleWatchdog() {
	a.spawnQuiet(func() { a.svc.ToggleWatchdog() })
}

func (a *trayAdapter) TogglePause() {
	a.spawnQuiet(func() { a.svc.TogglePause() })
}

func (a *trayAdapter) ToggleAutoRestart() {
	a.spawnQuiet(func() { a.svc.ToggleAutoRestart() })
}

func (a *trayAdapter) ToggleNotifications() {
	a.spawnQuiet(func() { a.svc.ToggleNotifications() })
}

func (a *trayAdapter) ToggleAutoUpdate() {
	a.spawnQuiet(func() {
		if a.svc.ToggleAutoUpdate() {
			a.wakeUpdateLoop()
		}
	})
}

func (a *trayAdapter) RestartSpotify() {
	a.spawnQuiet(func() {
		if err := a.svc.RestartSpotify(a.ctx); err != nil {
			a.log.Printf("restart spotify error: %v", err)
			a.notify(i18n.T("cli.tray.notify_spotify"), i18n.Tf("cli.tray.notify_spotify_err", err))
			return
		}
		a.log.Printf("spotify restarted")
	})
}

func (a *trayAdapter) RemoveHosts() {
	a.spawnQuiet(func() {
		if err := a.svc.RemoveHosts(a.ctx, true); err != nil {
			a.log.Printf("remove hosts error: %v", err)
			if !errors.Is(err, elevate.ErrUACCancelled) {
				a.notify(i18n.T("cli.tray.notify_hosts"), i18n.Tf("cli.tray.notify_hosts_clean_e", err))
			}
			return
		}
		a.log.Printf("remove hosts completed")
		a.notify(i18n.T("cli.tray.notify_hosts"), i18n.T("cli.tray.notify_hosts_cleaned"))
	})
}

func (a *trayAdapter) RestoreHosts() {
	a.spawnQuiet(func() {
		if err := a.svc.RestoreHosts(a.ctx, true); err != nil {
			a.log.Printf("restore hosts error: %v", err)
			if !errors.Is(err, elevate.ErrUACCancelled) {
				a.notify(i18n.T("cli.tray.notify_hosts"), i18n.Tf("cli.tray.notify_hosts_rest_e", err))
			}
			return
		}
		a.log.Printf("restore hosts completed")
		msg := a.svc.Snapshot().StatusText
		if msg == "" {
			msg = i18n.T("cli.tray.notify_hosts_restored")
		}
		a.notify(i18n.T("cli.tray.notify_hosts"), msg)
	})
}

func (a *trayAdapter) ToggleAutostart() {
	if a.cfg.DryRun {
		a.notify(i18n.T("cli.step.dry_run"), i18n.T("cli.tray.notify_dry_autostart"))
		return
	}
	if !a.autostartBusy.CompareAndSwap(false, true) {
		return
	}
	started := a.spawn(func() {
		defer a.autostartBusy.Store(false)
		mode := "install"
		if a.autostart.Load() {
			mode = "uninstall"
		}
		if err := applyAutostartMode(a.ctx, mode, a.d); err != nil {
			a.log.Printf("autostart %s error: %v", mode, err)
			if !errors.Is(err, elevate.ErrUACCancelled) {
				a.notify(i18n.T("cli.tray.notify_autostart"), err.Error())
			}
			return
		}
		qCtx, qCancel := context.WithTimeout(a.ctx, autostartQueryTimeout)
		defer qCancel()
		installed, err := a.queryAutostart(qCtx)
		if err != nil {
			a.log.Printf("autostart query error: %v", err)
			a.notify(i18n.T("cli.tray.notify_autostart"), i18n.Tf("cli.tray.notify_autostart_q_e", err))
			return
		}
		a.autostart.Store(installed)
	})
	if !started {
		a.autostartBusy.Store(false)
	}
}

func (a *trayAdapter) ToggleLanguage() {
	a.spawn(func() {
		a.svc.ToggleLanguage()
		a.cfgMu.Lock()
		a.cfg.Lang = string(i18n.Current())
		if a.explicit == nil {
			a.explicit = make(map[string]bool)
		}
		a.explicit["lang"] = true
		a.cfgMu.Unlock()
	})
}

func (a *trayAdapter) Elevate() {
	a.spawn(func() {
		a.cfgMu.Lock()
		cfg := a.cfg
		explicit := maps.Clone(a.explicit)
		a.cfgMu.Unlock()
		cfg.Silent = false
		delete(explicit, "silent")
		args := buildForwardArgs(cfg, explicit, "--tray --from-elevation-restart")
		if err := a.d.relaunchWithArgs(args); err != nil {
			a.log.Printf("elevate error: %v", err)
			if !errors.Is(err, elevate.ErrUACCancelled) {
				a.notify(appName, i18n.Tf("cli.tray.notify_elevate_err", err))
			}
			return
		}
		a.Quit()
	})
}

func (a *trayAdapter) OpenDataDir() {
	a.spawn(func() {
		if err := a.openTarget(a.dataDir); err != nil {
			a.log.Printf("open data dir error: %v", err)
			a.notify(i18n.T("cli.tray.notify_datadir"), i18n.Tf("cli.tray.notify_datadir_err", err))
		}
	})
}

func (a *trayAdapter) OpenLog() {
	a.spawn(func() {
		if err := a.openTarget(a.logPath); err != nil {
			a.log.Printf("open log error: %v", err)
			a.notify(i18n.T("cli.tray.notify_log"), i18n.Tf("cli.tray.notify_log_err", err))
		}
	})
}

func (a *trayAdapter) Confirm(title, message string) bool {
	return tray.MessageBoxConfirm(title, message)
}

func (a *trayAdapter) Quit() {
	a.cancel()
	a.ctrlMu.RLock()
	ctrl := a.ctrl
	a.ctrlMu.RUnlock()
	if ctrl != nil {
		ctrl.Stop()
	}
}

func startTrayBackground(trayCtx context.Context, adapter *trayAdapter, wd *watchdog.Watchdog, ctrl *tray.Controller) {
	adapter.setController(ctrl)
	if adapter.d.configLoadErr != nil {
		adapter.notify(i18n.T("cli.tray.notify_config"), i18n.Tf("cli.tray.notify_config_err", adapter.d.configLoadErr))
	}
	if adapter.autostartBusy.CompareAndSwap(false, true) {
		if !adapter.spawn(func() {
			defer adapter.autostartBusy.Store(false)
			qCtx, qCancel := context.WithTimeout(adapter.ctx, autostartQueryTimeout)
			defer qCancel()
			installed, err := adapter.queryAutostart(qCtx)
			if err != nil {
				adapter.log.Printf("autostart query error: %v", err)
				return
			}
			adapter.autostart.Store(installed)
		}) {
			adapter.autostartBusy.Store(false)
		}
	}
	wd.Start(trayCtx)
	adapter.spawn(adapter.runAutoUpdateLoop)
	adapter.spawn(adapter.runPingRefreshLoop)
}

func openTrayLogger(cfg config, logPath string, loadErr error, stderr io.Writer) (*rotatingLog, func()) {
	var logger *rotatingLog
	if !cfg.DryRun {
		l, logErr := openRotatingLog(logPath, maxLogBytes)
		if logErr != nil {
			if stderr == nil {
				stderr = os.Stderr
			}
			_, _ = fmt.Fprintf(stderr, "warning: failed to open tray log %q: %v\n", logPath, logErr)
		} else {
			if stderr != nil {
				l.errOut = stderr
			}
			logger = l
		}
	}
	logger.Printf("starting tray v%s", appVersion)
	if loadErr != nil {
		logger.Printf("config.json load error (writes disabled): %v", loadErr)
	}
	if logger == nil {
		return nil, func() {}
	}
	return logger, logger.Close
}

func runTray(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, d deps) int {
	retry := time.Duration(0)
	if cfg.FromElevationRestart {
		retry = elevationMutexRetry
	}
	release, acquired, err := tray.AcquireSingleInstance(tray.DefaultMutexName, retry)
	if err != nil {
		return reportTrayError(nil, d, i18n.Tf("cli.tray.mutex_err", err))
	}
	if !acquired {
		if !cfg.Silent {
			tray.SignalExistingFlyout()
		}
		return 0
	}
	defer release()
	if !cfg.DryRun {
		if exe, exeErr := resolveExecutablePath(); exeErr == nil {
			cleanupOldBinaryWithRetry(ctx, exe, oldBinaryCleanupAttempts, oldBinaryCleanupInterval)
		}
	}
	logPath := logFilePath(d.baseDir)
	logger, closeLog := openTrayLogger(cfg, logPath, d.configLoadErr, d.stderr)
	defer closeLog()
	trayCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	adapter, wd := initTrayAdapter(trayCtx, cancel, cfg, explicit, appCfg, logPath, logger, d)
	opts := tray.RunOptions{
		FlyoutFactory: newTrayFlyoutFactory(adapter),
		OnPowerResume: adapter.onPowerResume,
		OpenOnStart:   !cfg.Silent,
	}
	err = tray.RunWithOptions(trayCtx, adapter, opts, func(ctrl *tray.Controller) { startTrayBackground(trayCtx, adapter, wd, ctrl) })
	adapter.setController(nil)
	cancel()
	wd.Stop()
	adapter.closeAndWait()
	if adapter.releaseChecker != nil {
		adapter.releaseChecker.Close()
	}
	if err != nil {
		return reportTrayError(logger, d, i18n.Tf("cli.tray.start_err", err))
	}
	return 0
}

func initTrayAdapter(ctx context.Context, cancel context.CancelFunc, cfg config, explicit map[string]bool, appCfg appcfg.Config, logPath string, logger *rotatingLog, d deps) (*trayAdapter, *watchdog.Watchdog) {
	if cancel == nil {
		ctx, cancel = context.WithCancel(ctx)
	}
	var checker *updater.ReleaseChecker
	if d.checkUpdate == nil {
		checker = updater.NewReleaseChecker()
		d.checkUpdate = makeReleaseCheckUpdateFunc(checker)
	}
	var adapter *trayAdapter
	svc := newWatchdogService(cfg, appCfg, d,
		func(_ watchdog.Snapshot) {
			if adapter != nil {
				adapter.refresh()
			}
		},
		func(title, msg string) {
			if adapter != nil {
				adapter.notify(title, msg)
			}
		},
		func(ev watchdog.Event) { logger.Printf("event [%s]: %s", strings.TrimSpace(ev.Level), ev.Message) },
	)
	wd := watchdog.NewWatchdog(svc, d.now)
	adapter = &trayAdapter{
		ctx: ctx, cancel: cancel, cfg: cfg, explicit: explicit,
		dataDir: d.baseDir, logPath: logPath, log: logger, svc: svc,
		releaseChecker: checker, updateWakeCh: make(chan struct{}, 1), d: d,
	}
	return adapter, wd
}

func reportTrayError(logger *rotatingLog, d deps, msg string) int {
	logger.Printf("tray error: %s", msg)
	tray.MessageBoxError(appName, msg)
	ui.RenderStepErr(d.stderr, d.theme, msg)
	return 1
}
