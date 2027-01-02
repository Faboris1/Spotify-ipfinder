package main

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/tray"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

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
	if a.isDryRun() {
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
			a.autostart.Store(mode == "install")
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
		lang := a.svc.ToggleLanguage()
		a.cfgMu.Lock()
		a.cfg.Lang = string(lang)
		if a.explicit == nil {
			a.explicit = make(map[string]bool)
		}
		a.explicit["lang"] = true
		a.cfgMu.Unlock()
	})
}

func (a *trayAdapter) forwardTrayArgs() []string {
	a.cfgMu.Lock()
	cfg := a.cfg
	explicit := maps.Clone(a.explicit)
	a.cfgMu.Unlock()
	cfg.Silent = false
	delete(explicit, "silent")
	if cfg.DataDir == "" && strings.TrimSpace(a.dataDir) != "" && !winutil.IsUNCPath(a.dataDir) {
		cfg.DataDir = a.dataDir
	}
	return buildForwardArgs(cfg, explicit, "--tray --from-elevation-restart")
}

func (a *trayAdapter) Elevate() {
	if !a.elevateBusy.CompareAndSwap(false, true) {
		return
	}
	started := a.spawn(func() {
		defer a.elevateBusy.Store(false)
		args := a.forwardTrayArgs()
		if err := a.d.relaunchWithArgs(args); err != nil {
			a.log.Printf("elevate error: %v", err)
			if !errors.Is(err, elevate.ErrUACCancelled) {
				a.notify(appName, i18n.Tf("cli.tray.notify_elevate_err", err))
			}
			return
		}
		a.Quit()
	})
	if !started {
		a.elevateBusy.Store(false)
	}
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
