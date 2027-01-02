package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/autostart"
	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/flyout"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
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

type trayAdapter struct {
	ctx                   context.Context
	cancel                context.CancelFunc
	dryRun                bool
	cfgMu                 sync.Mutex
	cfg                   config
	explicit              map[string]bool
	dataDir               string
	logPath               string
	log                   *rotatingLog
	svc                   *watchdog.Service
	autostart             atomic.Bool
	autostartBusy         atomic.Bool
	elevateBusy           atomic.Bool
	checkUpdateBusy       atomic.Bool
	updateBusy            atomic.Bool
	updateMu              sync.RWMutex
	updateState           string
	updateProgress        int
	updateError           string
	updateHooks           trayUpdateHooks
	releaseChecker        *updater.ReleaseChecker
	updateWakeCh          chan struct{}
	updateLoopHook        func()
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

func (a *trayAdapter) isDryRun() bool {
	if a.dryRun {
		return true
	}
	a.cfgMu.Lock()
	dr := a.cfg.DryRun
	a.cfgMu.Unlock()
	return dr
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
	if a.svc != nil && !a.svc.Snapshot().NotificationsEnabled {
		if a.log != nil {
			a.log.Printf("notify (muted): %s — %s", title, msg)
		}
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
	adapter.spawnQuiet(adapter.runPingRefreshLoop)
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

func acquireTrayInstance(ctx context.Context, cfg config, d deps) (func(), bool, int) {
	retry := time.Duration(0)
	if cfg.FromElevationRestart {
		retry = elevationMutexRetry
	}
	release, acquired, err := tray.AcquireSingleInstanceContext(ctx, tray.DefaultMutexName, retry)
	if err != nil {
		return nil, false, reportTrayError(nil, d, i18n.Tf("cli.tray.mutex_err", err))
	}
	if !acquired {
		if !cfg.Silent {
			tray.SignalExistingFlyout()
		}
		return nil, false, 0
	}
	return release, true, 0
}

func runTray(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, d deps) int {
	flyout.EnableDPIAwareness()
	release, acquired, code := acquireTrayInstance(ctx, cfg, d)
	if !acquired {
		return code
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
	err := tray.RunWithOptions(trayCtx, adapter, opts, func(ctrl *tray.Controller) { startTrayBackground(trayCtx, adapter, wd, ctrl) })
	shutdownTray(adapter, cancel, wd)
	if err != nil {
		return reportTrayError(logger, d, i18n.Tf("cli.tray.start_err", err))
	}
	return 0
}

func shutdownTray(adapter *trayAdapter, cancel context.CancelFunc, wd *watchdog.Watchdog) {
	adapter.setController(nil)
	cancel()
	wd.Stop()
	adapter.closeAndWait()
	if adapter.releaseChecker != nil {
		adapter.releaseChecker.Close()
	}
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
	var adapterRef atomic.Pointer[trayAdapter]
	svc := newWatchdogService(cfg, appCfg, d,
		func(_ watchdog.Snapshot) {
			if a := adapterRef.Load(); a != nil {
				a.refresh()
			}
		},
		func(title, msg string) {
			if a := adapterRef.Load(); a != nil {
				a.notify(title, msg)
			}
		},
		func(ev watchdog.Event) { logger.Printf("event [%s]: %s", strings.TrimSpace(ev.Level), ev.Message) },
	)
	wd := watchdog.NewWatchdog(svc, d.now)
	adapter := &trayAdapter{
		ctx: ctx, cancel: cancel, dryRun: cfg.DryRun, cfg: cfg, explicit: explicit,
		dataDir: d.baseDir, logPath: logPath, log: logger, svc: svc,
		releaseChecker: checker, updateWakeCh: make(chan struct{}, 1), d: d,
	}
	adapterRef.Store(adapter)
	return adapter, wd
}

func reportTrayError(logger *rotatingLog, d deps, msg string) int {
	logger.Printf("tray error: %s", msg)
	tray.MessageBoxError(appName, msg)
	ui.RenderStepErr(d.stderr, d.theme, msg)
	return 1
}
