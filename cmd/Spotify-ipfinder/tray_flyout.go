package main

import (
	"slices"

	"github.com/Faboris1/Spotify-ipfinder/internal/flyout"
	"github.com/Faboris1/Spotify-ipfinder/internal/tray"
)

func mapTrayToFlyout(s tray.StateSnapshot) flyout.Snapshot {
	return flyout.Snapshot{
		State:                s.State,
		StatusText:           s.StatusText,
		ActiveIP:             s.ActiveIP,
		DomainCount:          s.DomainCount,
		HasCovers:            s.HasCovers,
		CoverFallbackIP:      s.CoverFallbackIP,
		LastPingMs:           s.LastPingMs,
		PingHistory:          slices.Clone(s.PingHistory),
		NextCheckAt:          s.NextCheckAt,
		Failures:             s.Failures,
		FailThreshold:        s.FailThreshold,
		WatchdogEnabled:      s.WatchdogEnabled,
		ManualPaused:         s.ManualPaused,
		AutoRestartSpotify:   s.AutoRestartSpotify,
		NotificationsEnabled: s.NotificationsEnabled,
		AutoUpdateCheck:      s.AutoUpdateCheck,
		IsAdmin:              s.IsAdmin,
		HasPending:           s.HasPending,
		PendingIP:            s.PendingIP,
		PendingPassed:        s.PendingPassed,
		PendingTotal:         s.PendingTotal,
		PendingPingMs:        s.PendingPingMs,
		QuickCheckState:      s.QuickCheckState,
		QuickCheckPingMs:     s.QuickCheckPingMs,
		QuickCheckSeq:        s.QuickCheckSeq,
		AutostartInstalled:   s.AutostartInstalled,
		LatestReleaseTag:     s.LatestReleaseTag,
		LatestReleaseURL:     s.LatestReleaseURL,
		UpdateState:          s.UpdateState,
		UpdateProgress:       s.UpdateProgress,
		UpdateError:          s.UpdateError,
		Version:              s.Version,
		Lang:                 s.Lang,
		Events:               mapTrayEventsToFlyout(s.Events),
		Servers:              mapTrayChoicesToFlyout(s.Choices),
	}
}

func mapTrayEventsToFlyout(events []tray.Event) []flyout.EventItem {
	if len(events) == 0 {
		return nil
	}
	out := make([]flyout.EventItem, len(events))
	for i, ev := range events {
		out[i] = flyout.EventItem{
			At:      ev.At,
			Level:   ev.Level,
			Message: ev.Message,
		}
	}
	return out
}

func mapTrayChoicesToFlyout(choices []tray.IPChoice) []flyout.ServerItem {
	if len(choices) == 0 {
		return nil
	}
	out := make([]flyout.ServerItem, len(choices))
	for i, c := range choices {
		out[i] = flyout.ServerItem{
			IP:        c.IP,
			Passed:    c.Passed,
			Total:     c.Total,
			PingMs:    c.PingMs,
			Working:   c.Working,
			HasCovers: c.HasCovers,
			Active:    c.Active,
		}
	}
	return out
}

func buildFlyoutCallbacks(a *trayAdapter) flyout.Callbacks {
	return flyout.Callbacks{
		Snapshot:            func() flyout.Snapshot { return mapTrayToFlyout(a.Snapshot()) },
		OnShown:             a.onFlyoutShown,
		OnServersShown:      a.OnServersShown,
		ScanNow:             a.ScanNow,
		ScanOnly:            a.ScanOnly,
		LightCheck:          a.LightCheck,
		ApplyPending:        a.ApplyPending,
		PickIP:              a.PickIP,
		ToggleWatchdog:      a.ToggleWatchdog,
		TogglePause:         a.TogglePause,
		ToggleAutoRestart:   a.ToggleAutoRestart,
		ToggleNotifications: a.ToggleNotifications,
		ToggleAutoUpdate:    a.ToggleAutoUpdate,
		RestartSpotify:      a.RestartSpotify,
		RemoveHosts:         a.RemoveHosts,
		RestoreHosts:        a.RestoreHosts,
		ToggleAutostart:     a.ToggleAutostart,
		ToggleLanguage:      a.ToggleLanguage,
		Elevate:             a.Elevate,
		CheckUpdate:         a.CheckUpdate,
		InstallUpdate:       a.InstallUpdate,
		OpenDataDir:         a.OpenDataDir,
		OpenLog:             a.OpenLog,
		Confirm:             a.Confirm,
		Quit:                a.Quit,
	}
}

func newTrayFlyoutFactory(a *trayAdapter) func(ownerHwnd uintptr) tray.Flyout {
	return func(ownerHwnd uintptr) tray.Flyout {
		win, err := flyout.New(ownerHwnd, buildFlyoutCallbacks(a))
		if err != nil {
			a.log.Printf("flyout init error (falling back to menu): %v", err)
			return nil
		}
		return win
	}
}
