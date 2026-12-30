package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/autostart"
	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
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

func (l *rotatingLog) rotateLocked() error {
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	if err := os.Rename(l.path, l.path+".1"); err == nil {
		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		l.file = f
		l.size = 0
		return nil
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
	ctx           context.Context
	cancel        context.CancelFunc
	cfg           config
	explicit      map[string]bool
	appCfg        appcfg.Config
	dataDir       string
	logPath       string
	log           *rotatingLog
	svc           *watchdog.Service
	autostart     atomic.Bool
	autostartBusy atomic.Bool
	spawnMu       sync.Mutex
	closing       bool
	wg            sync.WaitGroup
	ctrlMu        sync.RWMutex
	ctrl          *tray.Controller
	d             deps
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
		DomainCount: s.DomainCount, HasCovers: s.HasCovers, WatchdogEnabled: s.WatchdogEnabled,
		ManualPaused: s.ManualPaused, AutoRestartSpotify: s.AutoRestartSpotify,
		NotificationsEnabled: s.NotificationsEnabled, IsAdmin: s.IsAdmin,
		HasPending: s.PendingApply != nil, AutostartInstalled: autostartInstalled,
		LatestReleaseTag: s.LatestReleaseTag, LatestReleaseURL: s.LatestReleaseURL,
	}
	if s.PendingApply != nil {
		out.PendingIP = s.PendingApply.IP
	}
	for _, r := range s.LastResults {
		pingMs := 0
		if !r.LatencyFailed && r.Latency > 0 {
			pingMs = int(r.Latency / time.Millisecond)
		}
		hasCovers := false
		for _, dom := range r.PassedDomains {
			if dom == miscCDNHost {
				hasCovers = true
				break
			}
		}
		out.Choices = append(out.Choices, tray.IPChoice{
			IP: r.IP, Passed: r.PassedCount, Total: r.TotalDomains,
			PingMs: pingMs, Working: r.Working, HasCovers: hasCovers, Active: r.IP == s.ActiveIP,
		})
	}
	return out
}

func (a *trayAdapter) Snapshot() tray.StateSnapshot {
	return mapWatchdogToTray(a.svc.Snapshot(), a.autostart.Load())
}

func (a *trayAdapter) ScanNow() {
	a.spawn(func() {
		sum := a.svc.FullScanAndApply(a.ctx, "tray", true, true)
		a.log.Printf("scan: working=%d applied=%v pending=%v busy=%v msg=%s", sum.Working, sum.Applied, sum.Pending, sum.Busy, sum.Message)
		if sum.Busy || (!sum.Applied && !sum.Pending && sum.Message != "") {
			a.notify("Сканирование", sum.Message)
		}
	})
}

func (a *trayAdapter) LightCheck() {
	a.spawn(func() {
		ok, msg, lat := a.svc.RunLightCheck(a.ctx)
		a.log.Printf("light check: ok=%v latency=%s msg=%s", ok, lat.Round(time.Millisecond), msg)
		if !ok && msg != "" {
			a.notify("Проверка Spotify", msg)
		}
	})
}

func (a *trayAdapter) ApplyPending() {
	a.spawn(func() {
		ok, msg := a.svc.ApplyPending(a.ctx)
		a.log.Printf("apply pending: ok=%v msg=%s", ok, msg)
		if msg != "" {
			a.notify("Применение IP", msg)
		}
	})
}

func (a *trayAdapter) PickIP(ip string) {
	a.spawn(func() {
		sum := a.svc.ApplySpecificIP(a.ctx, ip, true)
		a.log.Printf("pick ip %s: applied=%v msg=%s", ip, sum.Applied, sum.Message)
		if sum.Message != "" {
			a.notify("Выбор IP", sum.Message)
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

func (a *trayAdapter) RestartSpotify() {
	a.spawn(func() {
		if err := a.svc.RestartSpotify(a.ctx); err != nil {
			a.log.Printf("restart spotify error: %v", err)
			a.notify("Spotify", fmt.Sprintf("Не удалось перезапустить: %v", err))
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
				a.notify("Файл hosts", fmt.Sprintf("Ошибка очистки: %v", err))
			}
			return
		}
		a.log.Printf("remove hosts completed")
		a.notify("Файл hosts", "Управляемые записи Spotify обработаны")
	})
}

func (a *trayAdapter) RestoreHosts() {
	a.spawn(func() {
		if err := a.svc.RestoreHosts(a.ctx, true); err != nil {
			a.log.Printf("restore hosts error: %v", err)
			if !errors.Is(err, elevate.ErrUACCancelled) {
				a.notify("Файл hosts", fmt.Sprintf("Ошибка восстановления: %v", err))
			}
			return
		}
		a.log.Printf("restore hosts completed")
		a.notify("Файл hosts", "Файл hosts восстановлен")
	})
}

func (a *trayAdapter) ToggleAutostart() {
	if a.cfg.DryRun {
		a.notify("Режим --dry-run", "автозапуск не изменён")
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
				a.notify("Автозапуск", err.Error())
			}
			return
		}
		qCtx, qCancel := context.WithTimeout(a.ctx, autostartQueryTimeout)
		defer qCancel()
		installed, err := a.queryAutostart(qCtx)
		if err != nil {
			a.log.Printf("autostart query error: %v", err)
			a.notify("Автозапуск", fmt.Sprintf("Ошибка проверки статуса: %v", err))
			return
		}
		a.autostart.Store(installed)
	})
	if !started {
		a.autostartBusy.Store(false)
	}
}

func (a *trayAdapter) Elevate() {
	a.spawn(func() {
		args := buildForwardArgs(a.cfg, a.explicit, "--tray --from-elevation-restart")
		if err := a.d.relaunchWithArgs(args); err != nil {
			a.notify("Spotify-ipfinder", fmt.Sprintf("Не удалось перезапустить с правами администратора: %v", err))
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
				a.notify("Обновления", fmt.Sprintf("Не удалось открыть ссылку: %v", err))
			}
			return
		}
		info, err := a.svc.CheckForUpdate(a.ctx)
		if err != nil {
			a.log.Printf("update check error: %v", err)
			a.notify("Обновления", fmt.Sprintf("Ошибка проверки: %v", err))
			return
		}
		if info.Available {
			a.notify("Доступно обновление", info.LatestTag)
		} else {
			a.notify("Обновления", "Установлена актуальная версия v"+appVersion)
		}
	})
}

func (a *trayAdapter) OpenDataDir() {
	if err := a.openTarget(a.dataDir); err != nil {
		a.log.Printf("open data dir error: %v", err)
		a.notify("Каталог данных", fmt.Sprintf("Не удалось открыть каталог: %v", err))
	}
}

func (a *trayAdapter) OpenLog() {
	if err := a.openTarget(a.logPath); err != nil {
		a.log.Printf("open log error: %v", err)
		a.notify("Журнал", fmt.Sprintf("Не удалось открыть журнал: %v", err))
	}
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
		adapter.notify("Конфигурация", fmt.Sprintf("Ошибка чтения config.json (запись отключена): %v", adapter.d.configLoadErr))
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
		return reportTrayError(nil, d, fmt.Sprintf("Не удалось создать мьютекс экземпляра: %v", err))
	}
	if !acquired {
		return 0
	}
	defer release()
	logPath := logFilePath(d.baseDir)
	logger, closeLog := openTrayLogger(cfg, logPath, d.configLoadErr)
	defer closeLog()
	trayCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	adapter, wd := initTrayAdapter(trayCtx, cfg, explicit, appCfg, logPath, logger, d)
	err = tray.Run(trayCtx, adapter, func(ctrl *tray.Controller) { startTrayBackground(trayCtx, adapter, wd, ctrl) })
	adapter.setController(nil)
	cancel()
	wd.Stop()
	adapter.closeAndWait()
	if err != nil {
		return reportTrayError(logger, d, fmt.Sprintf("Ошибка запуска трея: %v", err))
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
