package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
}

func logFilePath(dataDir string) string {
	return filepath.Join(dataDir, trayLogDirName, trayLogFileName)
}

func openRotatingLog(path string, maxSize int64) (*rotatingLog, error) {
	if maxSize <= 0 {
		maxSize = maxLogBytes
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	var size int64
	if info, statErr := f.Stat(); statErr == nil {
		size = info.Size()
	}
	return &rotatingLog{path: path, maxSize: maxSize, file: f, size: size}, nil
}

func (l *rotatingLog) Printf(format string, args ...any) {
	if l == nil {
		return
	}
	line := fmt.Sprintf("%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, args...))
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return
	}
	if l.size+int64(len(line)) > l.maxSize {
		_ = l.file.Close()
		l.file = nil
		_ = os.Rename(l.path, l.path+".1")
		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return
		}
		l.file = f
		l.size = 0
	}
	n, _ := l.file.WriteString(line)
	l.size += int64(n)
}

func (l *rotatingLog) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}

type trayAdapter struct {
	ctx       context.Context
	cancel    context.CancelFunc
	cfg       config
	dataDir   string
	logPath   string
	log       *rotatingLog
	svc       *watchdog.Service
	autostart atomic.Bool
	wg        sync.WaitGroup
	ctrlMu    sync.RWMutex
	ctrl      *tray.Controller
	d         deps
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

func (a *trayAdapter) spawn(fn func()) {
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		fn()
		a.refresh()
	}()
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
	a.spawn(func() { a.svc.FullScanAndApply(a.ctx, "tray", true, true) })
}
func (a *trayAdapter) LightCheck()   { a.spawn(func() { a.svc.RunLightCheck(a.ctx) }) }
func (a *trayAdapter) ApplyPending() { a.spawn(func() { a.svc.ApplyPending(a.ctx) }) }
func (a *trayAdapter) PickIP(ip string) {
	a.spawn(func() { a.svc.ApplySpecificIP(a.ctx, ip, true) })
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
func (a *trayAdapter) RestartSpotify() { a.spawn(func() { _ = a.svc.RestartSpotify(a.ctx) }) }
func (a *trayAdapter) RemoveHosts()    { a.spawn(func() { _ = a.svc.RemoveHosts(a.ctx, true) }) }
func (a *trayAdapter) RestoreHosts()   { a.spawn(func() { _ = a.svc.RestoreHosts(a.ctx, true) }) }

func (a *trayAdapter) ToggleAutostart() {
	a.spawn(func() {
		mode := "install"
		if a.autostart.Load() {
			mode = "uninstall"
		}
		if err := applyAutostartMode(a.ctx, mode, a.d); err != nil {
			if !errors.Is(err, elevate.ErrUACCancelled) {
				a.notify("Автозапуск", err.Error())
			}
			return
		}
		a.autostart.Store(mode == "install")
	})
}

func (a *trayAdapter) Elevate() {
	a.spawn(func() {
		args := append([]string{"--tray", "--from-elevation-restart"}, forwardDataDirArgs(a.cfg)...)
		if err := a.d.relaunchWithArgs(args); err != nil {
			a.notify("Spotify-ipfinder", fmt.Sprintf("Не удалось перезапустить с правами администратора: %v", err))
			return
		}
		a.Quit()
	})
}

func (a *trayAdapter) CheckUpdate() {
	a.spawn(func() {
		info, err := a.svc.CheckForUpdate(a.ctx)
		if err != nil {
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

func (a *trayAdapter) OpenDataDir() { _ = tray.OpenTarget(a.dataDir) }
func (a *trayAdapter) OpenLog()     { _ = tray.OpenTarget(a.logPath) }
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
	adapter.spawn(func() {
		qCtx, qCancel := context.WithTimeout(trayCtx, autostartQueryTimeout)
		defer qCancel()
		adapter.autostart.Store(autostart.IsInstalled(qCtx))
	})
	wd.Start(trayCtx)
	adapter.spawn(func() {
		timer := time.NewTimer(trayUpdateCheckDelay)
		defer timer.Stop()
		select {
		case <-trayCtx.Done():
			return
		case <-timer.C:
			_, _ = adapter.svc.CheckForUpdate(trayCtx)
		}
	})
}

func runTray(ctx context.Context, cfg config, appCfg appcfg.Config, d deps) int {
	retry := time.Duration(0)
	if cfg.FromElevationRestart {
		retry = elevationMutexRetry
	}
	release, acquired := tray.AcquireSingleInstance(tray.DefaultMutexName, retry)
	if !acquired {
		return 0
	}
	defer release()

	var logger *rotatingLog
	logPath := logFilePath(d.baseDir)
	if !cfg.DryRun {
		if l, err := openRotatingLog(logPath, maxLogBytes); err == nil {
			logger = l
			defer logger.Close()
		}
	}
	logger.Printf("starting tray v%s (dataDir=%s)", appVersion, d.baseDir)

	trayCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var adapter *trayAdapter
	svc := newWatchdogService(cfg, appCfg, d, func(_ watchdog.Snapshot) {
		if adapter != nil {
			adapter.refresh()
		}
	}, func(title, msg string) {
		if adapter != nil {
			adapter.notify(title, msg)
		}
	})
	wd := watchdog.NewWatchdog(svc, d.now)
	svc.SetWakeFunc(wd.Wake)
	adapter = &trayAdapter{
		ctx: trayCtx, cancel: cancel, cfg: cfg, dataDir: d.baseDir, logPath: logPath,
		log: logger, svc: svc, d: d,
	}
	err := tray.Run(trayCtx, adapter, func(ctrl *tray.Controller) {
		startTrayBackground(trayCtx, adapter, wd, ctrl)
	})
	cancel()
	wd.Stop()
	adapter.wg.Wait()
	if err != nil {
		logger.Printf("tray exited with error: %v", err)
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка запуска трея: %v", err))
		return 1
	}
	return 0
}
