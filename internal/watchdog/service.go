package watchdog

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/sources"
	"github.com/Faboris1/Spotify-ipfinder/internal/spotify"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
)

const (
	maxPingHistory = 24
	maxEvents      = 30

	configFileName      = "config.json"
	ipsFileName         = "ips.txt"
	resultsFileName     = "results.txt"
	resultsJSONFileName = "results.json"

	eventInfo = "info"
	eventOK   = "ok"
	eventWarn = "warn"
	eventErr  = "err"
)

type i18nError string

func (e i18nError) Error() string { return i18n.T(string(e)) }

var errNeedsAdmin = i18nError("watchdog.err_needs_admin")

// Service owns application state, scan orchestration, hosts operations, and settings.
type Service struct {
	d      Deps
	scanMu sync.Mutex
	saveMu sync.Mutex

	mu             sync.Mutex
	cfg            config.Config
	snap           Snapshot
	scanning       bool
	lastSwitchOK   time.Time
	lastFailedScan time.Time
	wakeFn         func()
}

func applyDefaults(d Deps) Deps {
	d.Config = d.Config.Normalize()
	if d.HostsPath == "" {
		d.HostsPath = hosts.DefaultHostsPath
	}
	if d.Prober == nil {
		d.Prober = probe.New(probe.Options{
			Concurrency: d.Config.Concurrency,
			Timeout:     time.Duration(d.Config.TimeoutSec) * time.Second,
		})
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.FetchOnlineIPs == nil {
		d.FetchOnlineIPs = sources.FetchOnlineIPs
	}
	if d.FetchSmartCandidates == nil {
		d.FetchSmartCandidates = sources.FetchSmartCandidates
	}
	if d.FetchRegionalDomains == nil {
		d.FetchRegionalDomains = domains.FetchRegionalDomains
	}
	return applyDefaultIO(d)
}

func applyDefaultIO(d Deps) Deps {
	if d.LoadIPs == nil {
		d.LoadIPs = storage.LoadIPs
	}
	if d.SaveIPs == nil {
		d.SaveIPs = storage.SaveIPs
	}
	if d.WriteResults == nil {
		d.WriteResults = storage.WriteResults
	}
	if d.SaveResultsJSON == nil {
		d.SaveResultsJSON = storage.SaveResultsJSON
	}
	if d.LoadResultsJSON == nil {
		d.LoadResultsJSON = storage.LoadResultsJSON
	}
	if d.ReadStatus == nil {
		d.ReadStatus = hosts.ReadStatus
	}
	if d.RemoveManaged == nil && d.RemoveManagedResult == nil {
		d.RemoveManagedResult = hosts.RemoveManagedWithResult
		d.RemoveManaged = hosts.RemoveManaged
	}
	if d.RestoreHosts == nil {
		d.RestoreHosts = hosts.Restore
	}
	if d.FlushDNS == nil {
		d.FlushDNS = hosts.FlushDNS
	}
	if d.RestartSpotify == nil {
		d.RestartSpotify = spotify.Restart
	}
	if d.SpotifyRunning == nil {
		d.SpotifyRunning = spotify.IsRunning
	}
	if d.IsAdmin == nil {
		d.IsAdmin = elevate.IsAdmin
	}
	if d.SaveConfig == nil {
		d.SaveConfig = config.Save
	}
	return applyDefaultHostsMatchIO(d)
}

func applyDefaultHostsMatchIO(d Deps) Deps {
	if d.HostsAlreadyMatches == nil && d.HostsAlreadyMatchesDomainIPs == nil {
		d.HostsAlreadyMatchesDomainIPs = hosts.AlreadyMatchesDomainIPs
		d.HostsAlreadyMatches = hosts.AlreadyMatchesManaged
	}
	if d.UpdateHosts == nil && d.UpdateHostsDomainIPs == nil {
		d.UpdateHostsDomainIPs = hosts.UpdateWithDomainIPs
		d.UpdateHosts = hosts.UpdateWithOptions
	}
	return d
}

// NewService constructs a Service, loads cached results.json when present, and
// refreshes the current hosts status.
func NewService(d Deps) *Service {
	d = applyDefaults(d)
	initialState := StateStarting
	statusText := i18n.T("watchdog.status_init")
	if !d.Config.Watchdog.Enabled {
		initialState = StatePaused
		statusText = i18n.T("watchdog.status_disabled")
	}
	s := &Service{
		d:   d,
		cfg: d.Config,
		snap: Snapshot{
			State:                initialState,
			StatusText:           statusText,
			FailThreshold:        d.Config.Watchdog.FailThreshold,
			WatchdogEnabled:      d.Config.Watchdog.Enabled,
			AutoRestartSpotify:   d.Config.Watchdog.AutoRestartSpotify,
			AutoUpdateCheck:      d.Config.AutoUpdateCheck,
			NotificationsEnabled: d.Config.NotificationsEnabled,
			IsAdmin:              d.IsAdmin(),
		},
	}
	if d.DataDir != "" {
		cached, err := d.LoadResultsJSON(s.resultsJSONPath())
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				s.recordEvent(eventWarn, i18n.Tf("watchdog.event_results_json_load_err", err.Error()))
			}
		} else if len(cached.Results) > 0 {
			s.mu.Lock()
			s.snap.LastResults = cloneResults(cached.Results)
			s.mu.Unlock()
		}
	}
	s.refreshHostsStatus()
	return s
}

func (s *Service) configPath() string      { return filepath.Join(s.d.DataDir, configFileName) }
func (s *Service) ipsPath() string         { return filepath.Join(s.d.DataDir, ipsFileName) }
func (s *Service) resultsPath() string     { return filepath.Join(s.d.DataDir, resultsFileName) }
func (s *Service) resultsJSONPath() string { return filepath.Join(s.d.DataDir, resultsJSONFileName) }
func (s *Service) origBackupPath() string  { return filepath.Join(s.d.DataDir, hosts.OrigBackupName) }

// SetWakeFunc registers a callback invoked whenever state changes require the
// background Watchdog loop to wake up immediately.
func (s *Service) SetWakeFunc(fn func()) {
	s.mu.Lock()
	s.wakeFn = fn
	s.mu.Unlock()
}

// Snapshot returns a race-free deep copy of the current service state.
func (s *Service) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneSnapshot(s.snap)
}

func cloneSnapshot(in Snapshot) Snapshot {
	out := in
	out.PingHistory = slices.Clone(in.PingHistory)
	out.Events = slices.Clone(in.Events)
	out.LastResults = cloneResults(in.LastResults)
	if in.PendingApply != nil {
		p := *in.PendingApply
		p.PassedDomains = slices.Clone(in.PendingApply.PassedDomains)
		p.DomainOverrides = maps.Clone(in.PendingApply.DomainOverrides)
		out.PendingApply = &p
	}
	return out
}

func cloneResults(in []storage.ResultEntry) []storage.ResultEntry {
	if in == nil {
		return nil
	}
	out := make([]storage.ResultEntry, len(in))
	for i, r := range in {
		r.PassedDomains = slices.Clone(r.PassedDomains)
		r.FailedDomains = slices.Clone(r.FailedDomains)
		out[i] = r
	}
	return out
}

func (s *Service) appendEventLocked(level, msg string) Event {
	ev := Event{At: s.d.Now(), Level: level, Message: msg}
	s.snap.Events = append(s.snap.Events, ev)
	if len(s.snap.Events) > maxEvents {
		s.snap.Events = slices.Clone(s.snap.Events[len(s.snap.Events)-maxEvents:])
	}
	return ev
}

func (s *Service) dispatchEvent(ev Event) {
	if s.d.OnEvent != nil {
		s.d.OnEvent(ev)
	}
}

func (s *Service) recordEvent(level, msg string) {
	s.mu.Lock()
	ev := s.appendEventLocked(level, msg)
	s.mu.Unlock()
	s.dispatchEvent(ev)
}

func (s *Service) emitUpdate() {
	if s.d.OnUpdate == nil {
		return
	}
	s.d.OnUpdate(s.Snapshot())
}

func (s *Service) notify(title, message string) {
	if s.d.OnNotify == nil {
		return
	}
	s.mu.Lock()
	enabled := s.cfg.NotificationsEnabled
	s.mu.Unlock()
	if enabled {
		s.d.OnNotify(title, message)
	}
}

func (s *Service) wake() {
	s.mu.Lock()
	fn := s.wakeFn
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (s *Service) refreshHostsStatus() {
	st, err := s.d.ReadStatus(s.d.HostsPath, s.d.DataDir)
	if err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_hosts_read_err", err.Error()))
		return
	}
	s.mu.Lock()
	s.snap.ActiveIP = st.IP
	s.snap.DomainCount = len(st.Domains)
	s.snap.HasCovers = st.HasLikedCover
	s.mu.Unlock()
}

// RunLightCheck probes the lightweight Spotify domain set (including misc.scdn.co
// and geo-block checks) against the active hosts IP (or system DNS if none).
func (s *Service) RunLightCheck(ctx context.Context) (bool, string, time.Duration) {
	s.refreshHostsStatus()
	s.mu.Lock()
	ip := s.snap.ActiveIP
	s.mu.Unlock()

	ok, latency := s.d.Prober.LightCheck(ctx, ip, domains.LightCheckDomains())
	if latency > 0 {
		ms := max(1, int(latency.Round(time.Millisecond).Milliseconds()))
		s.mu.Lock()
		s.snap.LastPingMs = ms
		s.snap.PingHistory = append(s.snap.PingHistory, ms)
		if len(s.snap.PingHistory) > maxPingHistory {
			s.snap.PingHistory = slices.Clone(s.snap.PingHistory[len(s.snap.PingHistory)-maxPingHistory:])
		}
		s.mu.Unlock()
	}
	s.emitUpdate()
	return ok, ip, latency
}

// RunManualLightCheck performs a lightweight check and records a concise Activity event.
func (s *Service) RunManualLightCheck(ctx context.Context) (bool, string, time.Duration) {
	ok, ip, latency := s.RunLightCheck(ctx)
	if ok {
		target := ip
		if target == "" {
			target = "DNS"
		}
		ms := int(latency.Round(time.Millisecond).Milliseconds())
		if latency > 0 && ms < 1 {
			ms = 1
		}
		s.recordEvent(eventOK, i18n.Tf("watchdog.event_quick_ok", target, ms))
	} else {
		s.recordEvent(eventWarn, i18n.T("watchdog.event_quick_fail"))
	}
	s.emitUpdate()
	return ok, ip, latency
}

func (s *Service) removeManagedEntries(managed []string) (bool, error) {
	if s.d.RemoveManagedResult != nil {
		return s.d.RemoveManagedResult(s.d.HostsPath, s.d.DataDir, managed)
	}
	if s.d.RemoveManaged == nil {
		return false, i18nError("watchdog.err_remove_unavailable")
	}
	return true, s.d.RemoveManaged(s.d.HostsPath, s.d.DataDir, managed)
}

func (s *Service) flushDNSIfEnabled(ctx context.Context, cfg config.Config) {
	if !cfg.FlushDNSOnChange || s.d.FlushDNS == nil {
		return
	}
	if err := s.d.FlushDNS(ctx); err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_dns_flush_err", err.Error()))
	}
}

// RemoveHosts removes managed Spotify entries from hosts and pauses the watchdog
// so it does not immediately overwrite the user's choice.
func (s *Service) RemoveHosts(ctx context.Context, allowUAC bool) error {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	managed := domains.AllManagedHosts(true)

	var (
		changed = true
		err     error
	)
	if s.d.IsAdmin() {
		changed, err = s.removeManagedEntries(managed)
		if err == nil && changed {
			s.flushDNSIfEnabled(ctx, cfg)
		}
	} else if allowUAC && s.d.ElevatedRemove != nil {
		err = s.d.ElevatedRemove(ctx, managed)
	} else {
		err = errNeedsAdmin
	}
	if err != nil {
		s.recordEvent(eventErr, i18n.Tf("watchdog.event_hosts_remove_err", err.Error()))
		s.emitUpdate()
		return err
	}
	msg := i18n.T("watchdog.msg_removed_paused")
	if !changed {
		msg = i18n.T("watchdog.msg_removed_none_paused")
	}
	s.pauseAfterHostsAction(msg)
	return nil
}

// RestoreHosts restores the original hosts backup (or removes managed entries
// when the original backup does not exist) and pauses the watchdog.
func (s *Service) RestoreHosts(ctx context.Context, allowUAC bool) error {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()

	msg := i18n.T("watchdog.msg_restored_paused")
	var err error
	if s.d.IsAdmin() {
		var changed bool
		changed, msg, err = s.restoreHostsAdmin()
		if err == nil && changed {
			s.flushDNSIfEnabled(ctx, cfg)
		}
	} else if allowUAC && s.d.ElevatedRestore != nil {
		err = s.d.ElevatedRestore(ctx)
	} else {
		err = errNeedsAdmin
	}
	if err != nil {
		s.recordEvent(eventErr, i18n.Tf("watchdog.event_hosts_restore_err", err.Error()))
		s.emitUpdate()
		return err
	}
	s.pauseAfterHostsAction(msg)
	return nil
}

func (s *Service) restoreHostsAdmin() (bool, string, error) {
	origPath := s.origBackupPath()
	info, statErr := os.Lstat(origPath)
	if statErr == nil {
		if !info.Mode().IsRegular() {
			return false, "", i18nError("watchdog.err_backup_not_regular")
		}
		if err := s.d.RestoreHosts(s.d.HostsPath, origPath); err != nil {
			return false, "", err
		}
		return true, i18n.T("watchdog.msg_restored_paused"), nil
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		return false, "", statErr
	}
	changed, err := s.removeManagedEntries(domains.AllManagedHosts(true))
	if err != nil {
		return false, "", err
	}
	if !changed {
		return false, i18n.T("watchdog.msg_restored_none_paused"), nil
	}
	return true, i18n.T("watchdog.msg_restored_removed_paused"), nil
}

func (s *Service) pauseAfterHostsAction(msg string) {
	s.refreshHostsStatus()
	s.mu.Lock()
	s.snap.ManualPaused = true
	s.snap.PendingApply = nil
	s.snap.Failures = 0
	s.snap.NextCheckAt = time.Time{}
	s.snap.State = StatePaused
	s.snap.StatusText = msg
	ev := s.appendEventLocked(eventInfo, msg)
	s.mu.Unlock()
	s.dispatchEvent(ev)
	s.emitUpdate()
	s.wake()
}

// RestartSpotify delegates to the configured Spotify restart implementation.
func (s *Service) RestartSpotify(ctx context.Context) error {
	if s.d.RestartSpotify == nil {
		return i18nError("watchdog.err_restart_unavailable")
	}
	err := s.d.RestartSpotify(ctx)
	if err != nil {
		s.recordEvent(eventErr, i18n.Tf("watchdog.event_spotify_restart_err", err.Error()))
	} else {
		s.recordEvent(eventInfo, i18n.T("watchdog.event_spotify_restarted"))
	}
	s.emitUpdate()
	return err
}

// CheckForUpdate checks for a newer release, records it in Snapshot, and notifies once per tag.
func (s *Service) CheckForUpdate(ctx context.Context) (UpdateInfo, error) {
	if s.d.CheckUpdate == nil {
		return UpdateInfo{}, nil
	}
	info, err := s.d.CheckUpdate(ctx)
	if err != nil {
		return UpdateInfo{}, err
	}
	if !info.Available || info.LatestTag == "" {
		return info, nil
	}
	var ev *Event
	s.mu.Lock()
	isNew := info.LatestTag != s.snap.LatestReleaseTag
	s.snap.LatestReleaseTag = info.LatestTag
	s.snap.LatestReleaseURL = info.ReleaseURL
	if isNew {
		e := s.appendEventLocked(eventInfo, i18n.Tf("watchdog.event_update_available", info.LatestTag))
		ev = &e
	}
	s.mu.Unlock()
	if ev != nil {
		s.dispatchEvent(*ev)
	}
	if isNew {
		s.emitUpdate()
		s.notify(i18n.T("watchdog.notify_title"), i18n.Tf("watchdog.notify_update", info.LatestTag))
	}
	return info, nil
}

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

// SetWatchdogEnabled enables or disables background monitoring and persists config.
func (s *Service) SetWatchdogEnabled(enabled bool) {
	s.mu.Lock()
	s.cfg.Watchdog.Enabled = enabled
	s.snap.WatchdogEnabled = enabled
	if !enabled {
		s.snap.Failures = 0
		s.snap.NextCheckAt = time.Time{}
		if !s.scanning && s.snap.State != StateNeedsApply {
			s.snap.State = StatePaused
			s.snap.StatusText = i18n.T("watchdog.status_disabled")
		}
	} else if !s.snap.ManualPaused && s.snap.State == StatePaused {
		s.snap.State = StateStarting
		s.snap.StatusText = i18n.T("watchdog.status_enabled")
		s.snap.NextCheckAt = time.Time{}
	}
	s.mu.Unlock()
	s.persistConfig()
	s.emitUpdate()
	s.wake()
}

// SetManualPaused pauses or resumes monitoring for the current session.
func (s *Service) SetManualPaused(paused bool) {
	s.mu.Lock()
	s.snap.ManualPaused = paused
	if paused {
		s.snap.Failures = 0
		s.snap.NextCheckAt = time.Time{}
		if !s.scanning {
			s.snap.State = StatePaused
			s.snap.StatusText = i18n.T("watchdog.status_paused")
		}
	} else if s.snap.WatchdogEnabled && s.snap.State == StatePaused {
		s.snap.State = StateStarting
		s.snap.StatusText = i18n.T("watchdog.status_resumed")
		s.snap.NextCheckAt = time.Time{}
	}
	s.mu.Unlock()
	s.emitUpdate()
	s.wake()
}

// SetAutoRestartSpotify toggles automatic Spotify restarts after hosts changes.
func (s *Service) SetAutoRestartSpotify(enabled bool) {
	s.mu.Lock()
	s.cfg.Watchdog.AutoRestartSpotify = enabled
	s.snap.AutoRestartSpotify = enabled
	s.mu.Unlock()
	s.persistConfig()
	s.emitUpdate()
}

// SetAutoUpdateCheck toggles automatic update checks and persists config.
func (s *Service) SetAutoUpdateCheck(enabled bool) {
	s.mu.Lock()
	s.cfg.AutoUpdateCheck = enabled
	s.snap.AutoUpdateCheck = enabled
	s.mu.Unlock()
	s.persistConfig()
	s.emitUpdate()
}

// SetNotificationsEnabled toggles user notifications and persists config.
func (s *Service) SetNotificationsEnabled(enabled bool) {
	s.mu.Lock()
	s.cfg.NotificationsEnabled = enabled
	s.snap.NotificationsEnabled = enabled
	s.mu.Unlock()
	s.persistConfig()
	s.emitUpdate()
}

// SetLanguage switches the active UI language, emits an event, persists config,
// and notifies snapshot listeners.
func (s *Service) SetLanguage(lang i18n.Lang) {
	lang = i18n.Normalize(string(lang))
	s.mu.Lock()
	i18n.Set(lang)
	s.cfg.Language = string(lang)
	s.relocalizeStatusLocked()
	ev := s.appendEventLocked(eventInfo, i18n.Tf("ui.lang.saved", i18n.DisplayName(lang)))
	s.mu.Unlock()
	s.finishLanguageChange(ev)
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
		target := s.snap.ActiveIP
		if target == "" {
			target = "DNS"
		}
		s.snap.StatusText = i18n.Tf("watchdog.status_ok", target, s.snap.LastPingMs)
	case StateSuspect:
		s.snap.StatusText = i18n.Tf("watchdog.status_suspect", s.snap.Failures, s.snap.FailThreshold)
	case StateOffline:
		s.snap.StatusText = i18n.T("watchdog.status_offline")
	case StateScanning:
		s.snap.StatusText = i18n.T("watchdog.status_scanning")
	case StateCooldown:
		key := matchLocalizedKey(s.snap.StatusText, "watchdog.status_cooldown_fail")
		if key == "" {
			key = "watchdog.status_cooldown_switch"
		}
		s.snap.StatusText = i18n.T(key)
	case StatePaused:
		if !s.cfg.Watchdog.Enabled {
			s.snap.StatusText = i18n.T("watchdog.status_disabled")
		} else {
			s.snap.StatusText = i18n.T("watchdog.status_paused")
		}
	case StateNeedsApply:
		key := matchLocalizedKey(s.snap.StatusText,
			"watchdog.status_pending_auto_off",
			"watchdog.status_needs_admin",
			"watchdog.status_uac_cancelled",
		)
		if key == "" {
			key = "watchdog.status_pending"
		}
		s.snap.StatusText = i18n.T(key)
	}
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
