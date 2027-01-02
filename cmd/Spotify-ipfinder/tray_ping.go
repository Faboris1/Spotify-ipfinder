package main

import (
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

const (
	trayPingBgInterval = 5 * time.Minute
	trayPingBgMinAge   = 4 * time.Minute
	trayPingOpenMinAge = 25 * time.Second
)

type pingPollConfig struct {
	bgInterval time.Duration
	bgMinAge   time.Duration
	openMinAge time.Duration
}

func (a *trayAdapter) effectivePingPollConfig() pingPollConfig {
	c := a.pingPollCfg
	if c.bgInterval <= 0 {
		c.bgInterval = trayPingBgInterval
	}
	if c.bgMinAge <= 0 {
		c.bgMinAge = trayPingBgMinAge
	}
	if c.openMinAge <= 0 {
		c.openMinAge = trayPingOpenMinAge
	}
	return c
}

// ScanOnly runs a discovery-only scan without modifying hosts or restarting Spotify.
func (a *trayAdapter) ScanOnly() {
	a.spawnQuiet(func() {
		sum := a.svc.FullScanOnly(a.ctx, "tray-servers")
		a.log.Printf("scan only: working=%d busy=%v msg=%s", sum.Working, sum.Busy, sum.Message)
		if sum.Busy && sum.Message != "" {
			a.notify(i18n.T("cli.tray.notify_scan"), sum.Message)
		}
	})
}

func (a *trayAdapter) triggerPingRefresh(minAge time.Duration) {
	if a.ctx != nil && a.ctx.Err() != nil {
		return
	}
	if !a.pingRefreshBusy.CompareAndSwap(false, true) {
		return
	}
	started := a.spawnQuiet(func() {
		defer a.pingRefreshBusy.Store(false)
		if a.svc.RefreshWorkingPings(a.ctx, minAge) {
			a.log.Printf("ping refresh: updated working IPs (minAge=%s)", minAge)
		}
	})
	if !started {
		a.pingRefreshBusy.Store(false)
	}
}

// OnServersShown triggers a non-blocking debounced ping refresh when the IPs tab opens.
func (a *trayAdapter) OnServersShown() {
	cfg := a.effectivePingPollConfig()
	a.triggerPingRefresh(cfg.openMinAge)
}

func (a *trayAdapter) runPingRefreshLoop() {
	cfg := a.effectivePingPollConfig()
	ticker := time.NewTicker(cfg.bgInterval)
	defer ticker.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
			if a.ctx.Err() != nil {
				return
			}
			snap := a.svc.Snapshot()
			if !snap.WatchdogEnabled || snap.ManualPaused {
				continue
			}
			if !a.pingRefreshBusy.CompareAndSwap(false, true) {
				continue
			}
			a.runBackgroundPingRefresh(cfg.bgMinAge)
		}
	}
}

func (a *trayAdapter) runBackgroundPingRefresh(minAge time.Duration) {
	defer a.pingRefreshBusy.Store(false)
	if a.svc.RefreshWorkingPings(a.ctx, minAge) {
		a.log.Printf("ping refresh (bg): updated working IPs")
	}
}
