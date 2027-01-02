package watchdog

import (
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

func (s *Service) persistConfig() {
	if s.d.DataDir == "" || s.d.SaveConfig == nil {
		return
	}
	if s.d.ConfigCorrupt {
		s.recordEvent(eventWarn, i18n.T("watchdog.event_config_corrupt"))
		return
	}
	s.saveMu.Lock()
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	err := s.d.SaveConfig(s.configPath(), cfg)
	s.saveMu.Unlock()
	if err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_config_save_err", err.Error()))
	}
}

func (s *Service) setWatchdogEnabledLocked(enabled bool) {
	s.cfg.Watchdog.Enabled = enabled
	s.snap.WatchdogEnabled = enabled
	if !enabled {
		s.snap.Failures = 0
		s.snap.NextCheckAt = time.Time{}
		if !s.scanning && s.snap.State != StateNeedsApply {
			s.snap.State = StatePaused
			s.snap.StatusText = i18n.T("watchdog.status_disabled")
		}
	} else if s.snap.State == StatePaused {
		if s.snap.ManualPaused {
			s.snap.StatusText = i18n.T("watchdog.status_paused")
		} else {
			s.snap.State = StateStarting
			s.snap.StatusText = i18n.T("watchdog.status_enabled")
			s.snap.NextCheckAt = time.Time{}
		}
	}
}

// SetWatchdogEnabled enables or disables background monitoring and persists config.
func (s *Service) SetWatchdogEnabled(enabled bool) {
	s.mu.Lock()
	s.setWatchdogEnabledLocked(enabled)
	s.mu.Unlock()
	s.persistConfig()
	s.emitUpdate()
	s.wake()
}

// ToggleWatchdog atomically toggles background monitoring under s.mu and persists off-lock.
func (s *Service) ToggleWatchdog() bool {
	s.mu.Lock()
	next := !s.cfg.Watchdog.Enabled
	s.setWatchdogEnabledLocked(next)
	s.mu.Unlock()
	s.persistConfig()
	s.emitUpdate()
	s.wake()
	return next
}

func (s *Service) setManualPausedLocked(paused bool) {
	s.snap.ManualPaused = paused
	if paused {
		s.snap.Failures = 0
		s.snap.NextCheckAt = time.Time{}
		if !s.scanning && s.snap.State != StateNeedsApply {
			s.snap.State = StatePaused
			s.snap.StatusText = i18n.T("watchdog.status_paused")
		}
	} else if s.snap.WatchdogEnabled && s.snap.State == StatePaused {
		s.snap.State = StateStarting
		s.snap.StatusText = i18n.T("watchdog.status_resumed")
		s.snap.NextCheckAt = time.Time{}
	}
}

// SetManualPaused pauses or resumes monitoring for the current session.
func (s *Service) SetManualPaused(paused bool) {
	s.mu.Lock()
	s.setManualPausedLocked(paused)
	s.mu.Unlock()
	s.emitUpdate()
	s.wake()
}

// TogglePause atomically toggles session pause under s.mu.
func (s *Service) TogglePause() bool {
	s.mu.Lock()
	next := !s.snap.ManualPaused
	s.setManualPausedLocked(next)
	s.mu.Unlock()
	s.emitUpdate()
	s.wake()
	return next
}

// SetAutoRestartSpotify toggles automatic Spotify restarts after hosts changes.
func (s *Service) SetAutoRestartSpotify(enabled bool) {
	s.setBoolSetting(func(next bool) {
		s.cfg.Watchdog.AutoRestartSpotify = next
		s.snap.AutoRestartSpotify = next
	}, enabled)
}

// ToggleAutoRestart atomically toggles automatic Spotify restarts under s.mu and persists off-lock.
func (s *Service) ToggleAutoRestart() bool {
	return s.toggleBoolSetting(func() bool {
		next := !s.cfg.Watchdog.AutoRestartSpotify
		s.cfg.Watchdog.AutoRestartSpotify = next
		s.snap.AutoRestartSpotify = next
		return next
	})
}

// SetAutoUpdateCheck toggles automatic update checks and persists config.
func (s *Service) SetAutoUpdateCheck(enabled bool) {
	s.setBoolSetting(func(next bool) {
		s.cfg.AutoUpdateCheck = next
		s.snap.AutoUpdateCheck = next
	}, enabled)
}

// ToggleAutoUpdate atomically toggles automatic update checks under s.mu and persists off-lock.
func (s *Service) ToggleAutoUpdate() bool {
	return s.toggleBoolSetting(func() bool {
		next := !s.cfg.AutoUpdateCheck
		s.cfg.AutoUpdateCheck = next
		s.snap.AutoUpdateCheck = next
		return next
	})
}

// SetNotificationsEnabled toggles user notifications and persists config.
func (s *Service) SetNotificationsEnabled(enabled bool) {
	s.setBoolSetting(func(next bool) {
		s.cfg.NotificationsEnabled = next
		s.snap.NotificationsEnabled = next
	}, enabled)
}

// ToggleNotifications atomically toggles user notifications under s.mu and persists off-lock.
func (s *Service) ToggleNotifications() bool {
	return s.toggleBoolSetting(func() bool {
		next := !s.cfg.NotificationsEnabled
		s.cfg.NotificationsEnabled = next
		s.snap.NotificationsEnabled = next
		return next
	})
}

func (s *Service) setBoolSetting(mutate func(bool), val bool) {
	s.mu.Lock()
	mutate(val)
	s.mu.Unlock()
	s.persistConfig()
	s.emitUpdate()
}

func (s *Service) toggleBoolSetting(mutate func() bool) bool {
	s.mu.Lock()
	next := mutate()
	s.mu.Unlock()
	s.persistConfig()
	s.emitUpdate()
	return next
}

// ToggleLanguage atomically switches between RU and EN under s.mu, emits an
// event, persists config, and notifies snapshot listeners.
func (s *Service) ToggleLanguage() i18n.Lang {
	s.mu.Lock()
	lang := i18n.Toggle()
	s.cfg.Language = string(lang)
	s.relocalizeStatusLocked()
	ev := s.appendEventLocked(eventInfo, i18n.Tf("ui.lang.saved", i18n.DisplayName(lang)))
	s.mu.Unlock()
	s.finishLanguageChange(ev)
	return lang
}

func (s *Service) relocalizeStatusLocked() {
	switch s.snap.State {
	case StateStarting:
		s.snap.StatusText = i18n.T("watchdog.status_init")
	case StateOK:
		s.snap.StatusText = i18n.Tf("watchdog.status_ok", okTarget(s.snap.ActiveIP), s.snap.LastPingMs)
	case StateSuspect:
		s.snap.StatusText = i18n.Tf("watchdog.status_suspect", s.snap.Failures, s.snap.FailThreshold)
	case StateOffline:
		s.snap.StatusText = i18n.T("watchdog.status_offline")
	case StateScanning:
		s.snap.StatusText = i18n.T("watchdog.status_scanning")
	case StateCooldown:
		s.snap.StatusText = relocalizeByKey(s.snap.StatusText, "watchdog.status_cooldown_switch", "watchdog.status_cooldown_fail")
	case StatePaused:
		s.snap.StatusText = i18n.T(pausedStatusKey(s.cfg.Watchdog.Enabled))
	case StateNeedsApply:
		s.snap.StatusText = relocalizeByKey(s.snap.StatusText, "watchdog.status_pending",
			"watchdog.status_pending_auto_off", "watchdog.status_needs_admin", "watchdog.status_uac_cancelled")
	case StateError:
		// Preserve dynamic error message as-is across language toggles.
	}
}

func okTarget(activeIP string) string {
	if activeIP == "" {
		return "DNS"
	}
	return activeIP
}

func pausedStatusKey(enabled bool) string {
	if !enabled {
		return "watchdog.status_disabled"
	}
	return "watchdog.status_paused"
}

func relocalizeByKey(text, fallback string, candidates ...string) string {
	if key := matchLocalizedKey(text, candidates...); key != "" {
		return i18n.T(key)
	}
	return i18n.T(fallback)
}

func matchLocalizedKey(text string, keys ...string) string {
	for _, k := range keys {
		if text == i18n.For(i18n.LangRU, k) || text == i18n.For(i18n.LangEN, k) {
			return k
		}
	}
	return ""
}

func (s *Service) finishLanguageChange(ev Event) {
	s.dispatchEvent(ev)
	s.persistConfig()
	s.emitUpdate()
}
