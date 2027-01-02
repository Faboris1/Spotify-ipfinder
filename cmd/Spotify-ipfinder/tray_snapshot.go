package main

import (
	"slices"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/tray"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

func durationToPingMs(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return max(1, int(d.Round(time.Millisecond).Milliseconds()))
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
