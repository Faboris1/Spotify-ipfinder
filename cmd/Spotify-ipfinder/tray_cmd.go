package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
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
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

const (
	maxLogBytes           = 2 << 20
	trayLogDirName        = "logs"
	trayLogFileName       = "spotify-ipfinder.log"
	elevationMutexRetry   = 20 * time.Second
	trayUpdateCheckDelay  = 5 * time.Second
	autostartQueryTimeout = 5 * time.Second
)

type rotatingLog struct {
	mu      sync.Mutex
	path    string
	maxSize int64
	file    *os.File
	size    int64
	closed  bool
}

func logFilePath(dataDir string) string {
	return filepath.Join(dataDir, trayLogDirName, trayLogFileName)
}

func openRegularAppend(path string) (*os.File, int64, error) {
	linfo, lerr := os.Lstat(path)
	if lerr == nil {
		if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
			return nil, 0, fmt.Errorf("лог-файл %q является ссылкой или нерегулярным файлом", path)
		}
	} else if !errors.Is(lerr, os.ErrNotExist) {
		return nil, 0, lerr
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, 0, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	if !finfo.Mode().IsRegular() || (lerr == nil && !os.SameFile(linfo, finfo)) {
		_ = f.Close()
		return nil, 0, fmt.Errorf("лог-файл %q изменён во время открытия", path)
	}
	return f, finfo.Size(), nil
}

func openRotatingLog(path string, maxSize int64) (*rotatingLog, error) {
	if maxSize <= 0 {
		maxSize = maxLogBytes
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, size, err := openRegularAppend(path)
	if err != nil {
		return nil, err
	}
	return &rotatingLog{path: path, maxSize: maxSize, file: f, size: size}, nil
}

func checkBackupRegularOrAbsent(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("лог-файл %q является ссылкой или нерегулярным файлом", path)
	}
	return nil
}

func (l *rotatingLog) rotateLocked() error {
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	backup := l.path + ".1"
	if err := checkBackupRegularOrAbsent(backup); err == nil {
		if err := os.Rename(l.path, backup); err == nil {
			f, openErr := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
			if openErr == nil {
				l.file = f
				l.size = 0
				return nil
			}
		}
	}
	f, size, err := openRegularAppend(l.path)
	if err != nil {
		return err
	}
	l.file = f
	l.size = size
	return nil
}

func (l *rotatingLog) Printf(format string, args ...any) {
	if l == nil {
		return
	}
	clean := ui.SanitizeText(fmt.Sprintf(format, args...))
	line := fmt.Sprintf("%s %s\n", time.Now().Format(time.RFC3339), clean)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if l.file == nil {
		f, size, err := openRegularAppend(l.path)
		if err != nil {
			return
		}
		l.file = f
		l.size = size
	}
	if l.size+int64(len(line)) > l.maxSize {
		if err := l.rotateLocked(); err != nil {
			return
		}
	}
	if n, err := l.file.WriteString(line); err == nil {
		l.size += int64(n)
	}
}

func (l *rotatingLog) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}

type trayAdapter struct {
	ctx            context.Context
	cancel         context.CancelFunc
	cfgMu          sync.Mutex
	cfg            config
	explicit       map[string]bool
	appCfg         appcfg.Config
	dataDir        string
	logPath        string
	log            *rotatingLog
	svc            *watchdog.Service
	autostart      atomic.Bool
	autostartBusy  atomic.Bool
	updateBusy     atomic.Bool
	updateMu       sync.RWMutex
	updateState    string
	updateProgress int
	updateError    string
	updateHooks    trayUpdateHooks
	quickBusy      atomic.Bool
	quickMu        sync.RWMutex
	quickState     string
	quickPingMs    int
	quickSeq       uint64
	spawnMu        sync.Mutex
	closing        bool
	wg             sync.WaitGroup
	ctrlMu         sync.RWMutex
	ctrl           *tray.Controller
	d              deps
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
	a.spawnMu.Lock()
	if a.closing {
		a.spawnMu.Unlock()
		return false
	}
	a.wg.Add(1)
	a.spawnMu.Unlock()
	go func() {
		defer a.wg.Done()
		fn()
		a.refresh()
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
		if s.PendingApply.Latency > 0 {
			out.PendingPingMs = int(s.PendingApply.Latency / time.Millisecond)
		}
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
			pingMs = int(r.Latency / time.Millisecond)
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
	a.spawn(func() {
		sum := a.svc.FullScanAndApply(a.ctx, "tray", true, true)
		a.log.Printf("scan: working=%d applied=%v pending=%v busy=%v msg=%s", sum.Working, sum.Applied, sum.Pending, sum.Busy, sum.Message)
		if sum.Busy || (!sum.Applied && !sum.Pending && sum.Message != "") {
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
		ok, msg, lat := a.svc.RunManualLightCheck(a.ctx)
		a.log.Printf("light check: ok=%v latency=%s msg=%s", ok, lat.Round(time.Millisecond), msg)
		if ok {
			ms := int(lat.Round(time.Millisecond).Milliseconds())
			if lat > 0 && ms < 1 {
				ms = 1
			}
			a.setQuickState("ok", ms)
			return
		}
		a.setQuickState("fail", 0)
		a.notify(i18n.T("cli.tray.notify_check"), i18n.T("watchdog.event_quick_fail"))
	})
	if !started {
		a.quickBusy.Store(false)
	}
}

func (a *trayAdapter) ApplyPending() {
	a.spawn(func() {
		ok, msg := a.svc.ApplyPending(a.ctx)
		a.log.Printf("apply pending: ok=%v msg=%s", ok, msg)
		if msg != "" {
			a.notify(i18n.T("cli.tray.notify_apply"), msg)
		}
	})
}

func (a *trayAdapter) PickIP(ip string) {
	a.spawn(func() {
		sum := a.svc.ApplySpecificIP(a.ctx, ip, true)
		a.log.Printf("pick ip %s: applied=%v msg=%s", ip, sum.Applied, sum.Message)
		if sum.Message != "" {
			a.notify(i18n.T("cli.tray.notify_pick"), sum.Message)
		}
	})
}

func (a *trayAdapter) ToggleWatchdog() {
	a.svc.SetWatchdogEnabled(!a.svc.Snapshot().WatchdogEnabled)
	a.refresh()
}

func (a *trayAdapter) TogglePause() {
	a.svc.SetManualPaused(!a.svc.Snapshot().ManualPaused)
	a.refresh()
}

func (a *trayAdapter) ToggleAutoRestart() {
	a.svc.SetAutoRestartSpotify(!a.svc.Snapshot().AutoRestartSpotify)
	a.refresh()
}

func (a *trayAdapter) ToggleNotifications() {
	a.svc.SetNotificationsEnabled(!a.svc.Snapshot().NotificationsEnabled)
	a.refresh()
}

func (a *trayAdapter) ToggleAutoUpdate() {
	a.svc.SetAutoUpdateCheck(!a.svc.Snapshot().AutoUpdateCheck)
	a.refresh()
}

func (a *trayAdapter) RestartSpotify() {
	a.spawn(func() {
		if err := a.svc.RestartSpotify(a.ctx); err != nil {
			a.log.Printf("restart spotify error: %v", err)
			a.notify(i18n.T("cli.tray.notify_spotify"), i18n.Tf("cli.tray.notify_spotify_err", err))
			return
		}
		a.log.Printf("spotify restarted")
	})
}

func (a *trayAdapter) RemoveHosts() {
	a.spawn(func() {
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
	a.spawn(func() {
		if err := a.svc.RestoreHosts(a.ctx, true); err != nil {
			a.log.Printf("restore hosts error: %v", err)
			if !errors.Is(err, elevate.ErrUACCancelled) {
				a.notify(i18n.T("cli.tray.notify_hosts"), i18n.Tf("cli.tray.notify_hosts_rest_e", err))
			}
			return
		}
		a.log.Printf("restore hosts completed")
		a.notify(i18n.T("cli.tray.notify_hosts"), i18n.T("cli.tray.notify_hosts_restored"))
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
	a.cfgMu.Lock()
	next := a.svc.ToggleLanguage()
	a.cfg.Lang = string(next)
	if a.explicit == nil {
		a.explicit = make(map[string]bool)
	}
	a.explicit["lang"] = true
	a.cfgMu.Unlock()
	a.refresh()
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
			a.notify(appName, i18n.Tf("cli.tray.notify_elevate_err", err))
			return
		}
		a.Quit()
	})
}

func (a *trayAdapter) CheckUpdate() {
	a.spawn(func() {
		if snap := a.svc.Snapshot(); snap.LatestReleaseURL != "" && snap.LatestReleaseTag != "" {
			if err := a.openTarget(snap.LatestReleaseURL); err != nil {
				a.log.Printf("open update url error: %v", err)
				a.notify(i18n.T("cli.tray.notify_updates"), i18n.Tf("cli.tray.notify_update_open_e", err))
			}
			return
		}
		info, err := a.svc.CheckForUpdate(a.ctx)
		if err != nil {
			a.log.Printf("update check error: %v", err)
			a.notify(i18n.T("cli.tray.notify_updates"), i18n.Tf("cli.tray.notify_update_err", err))
			return
		}
		if info.Available {
			a.notify(i18n.T("cli.tray.notify_update_avail"), info.LatestTag)
		} else {
			a.notify(i18n.T("cli.tray.notify_updates"), i18n.Tf("cli.tray.notify_update_latest", appVersion))
		}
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
	adapter.spawn(func() {
		qCtx, qCancel := context.WithTimeout(trayCtx, autostartQueryTimeout)
		defer qCancel()
		installed, err := adapter.queryAutostart(qCtx)
		if err != nil {
			adapter.log.Printf("autostart query error: %v", err)
			return
		}
		adapter.autostart.Store(installed)
	})
	wd.Start(trayCtx)
	if !adapter.appCfg.AutoUpdateCheck {
		return
	}
	adapter.spawn(func() {
		timer := time.NewTimer(trayUpdateCheckDelay)
		defer timer.Stop()
		select {
		case <-trayCtx.Done():
			return
		case <-timer.C:
			if _, err := adapter.svc.CheckForUpdate(trayCtx); err != nil {
				adapter.log.Printf("startup update check error: %v", err)
			}
		}
	})
}

func openTrayLogger(cfg config, logPath string, loadErr error) (*rotatingLog, func()) {
	var logger *rotatingLog
	if !cfg.DryRun {
		if l, logErr := openRotatingLog(logPath, maxLogBytes); logErr == nil {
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
	logPath := logFilePath(d.baseDir)
	logger, closeLog := openTrayLogger(cfg, logPath, d.configLoadErr)
	defer closeLog()
	trayCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	adapter, wd := initTrayAdapter(trayCtx, cfg, explicit, appCfg, logPath, logger, d)
	opts := tray.RunOptions{
		FlyoutFactory: newTrayFlyoutFactory(adapter),
		OpenOnStart:   !cfg.Silent,
	}
	err = tray.RunWithOptions(trayCtx, adapter, opts, func(ctrl *tray.Controller) { startTrayBackground(trayCtx, adapter, wd, ctrl) })
	adapter.setController(nil)
	cancel()
	wd.Stop()
	adapter.closeAndWait()
	if err != nil {
		return reportTrayError(logger, d, i18n.Tf("cli.tray.start_err", err))
	}
	return 0
}

func initTrayAdapter(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, logPath string, logger *rotatingLog, d deps) (*trayAdapter, *watchdog.Watchdog) {
	var adapter *trayAdapter
	ctx, cancel := context.WithCancel(ctx)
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
	svc.SetWakeFunc(wd.Wake)
	adapter = &trayAdapter{
		ctx: ctx, cancel: cancel, cfg: cfg, explicit: explicit, appCfg: appCfg,
		dataDir: d.baseDir, logPath: logPath, log: logger, svc: svc, d: d,
	}
	return adapter, wd
}

func reportTrayError(logger *rotatingLog, d deps, msg string) int {
	logger.Printf("tray error: %s", msg)
	tray.MessageBoxError(appName, msg)
	ui.RenderStepErr(d.stderr, d.theme, msg)
	return 1
}
