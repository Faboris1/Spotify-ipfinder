package watchdog

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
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

var errNeedsAdmin = errors.New("требуются права администратора")

// Service owns application state, scan orchestration, hosts operations, and settings.
type Service struct {
	d      Deps
	scanMu sync.Mutex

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
	if d.UpdateHosts == nil {
		d.UpdateHosts = hosts.UpdateWithOptions
	}
	if d.RemoveManaged == nil {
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
	return d
}

// NewService constructs a Service, loads cached results.json when present, and
// refreshes the current hosts status.
func NewService(d Deps) *Service {
	d = applyDefaults(d)
	initialState := StateStarting
	statusText := "Инициализация"
	if !d.Config.Watchdog.Enabled {
		initialState = StatePaused
		statusText = "Мониторинг отключён"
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
			NotificationsEnabled: d.Config.NotificationsEnabled,
			IsAdmin:              d.IsAdmin(),
		},
	}
	if d.DataDir != "" {
		if cached, err := d.LoadResultsJSON(s.resultsJSONPath()); err == nil && len(cached.Results) > 0 {
			s.snap.LastResults = cloneResults(cached.Results)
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

func (s *Service) addEventLocked(level, msg string) {
	ev := Event{At: s.d.Now(), Level: level, Message: msg}
	s.snap.Events = append(s.snap.Events, ev)
	if len(s.snap.Events) > maxEvents {
		s.snap.Events = slices.Clone(s.snap.Events[len(s.snap.Events)-maxEvents:])
	}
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

// RemoveHosts removes managed Spotify entries from hosts and pauses the watchdog
// so it does not immediately overwrite the user's choice.
func (s *Service) RemoveHosts(ctx context.Context, allowUAC bool) error {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	managed := domains.AllManagedHosts(cfg.ExtraCDN)

	var err error
	if s.d.IsAdmin() {
		err = s.d.RemoveManaged(s.d.HostsPath, s.d.DataDir, managed)
		if err == nil && cfg.FlushDNSOnChange && s.d.FlushDNS != nil {
			_ = s.d.FlushDNS(ctx)
		}
	} else if allowUAC && s.d.ElevatedRemove != nil {
		err = s.d.ElevatedRemove(ctx, managed)
	} else {
		err = errNeedsAdmin
	}
	if err != nil {
		return err
	}
	s.pauseAfterHostsAction("Записи удалены из hosts — мониторинг на паузе")
	return nil
}

// RestoreHosts restores the original hosts backup and pauses the watchdog.
func (s *Service) RestoreHosts(ctx context.Context, allowUAC bool) error {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()

	var err error
	if s.d.IsAdmin() {
		err = s.d.RestoreHosts(s.d.HostsPath, s.origBackupPath())
		if err == nil && cfg.FlushDNSOnChange && s.d.FlushDNS != nil {
			_ = s.d.FlushDNS(ctx)
		}
	} else if allowUAC && s.d.ElevatedRestore != nil {
		err = s.d.ElevatedRestore(ctx)
	} else {
		err = errNeedsAdmin
	}
	if err != nil {
		return err
	}
	s.pauseAfterHostsAction("Файл hosts восстановлен — мониторинг на паузе")
	return nil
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
	s.addEventLocked(eventInfo, msg)
	s.mu.Unlock()
	s.emitUpdate()
	s.wake()
}

// RestartSpotify delegates to the configured Spotify restart implementation.
func (s *Service) RestartSpotify(ctx context.Context) error {
	if s.d.RestartSpotify == nil {
		return errors.New("перезапуск Spotify недоступен")
	}
	err := s.d.RestartSpotify(ctx)
	s.mu.Lock()
	if err != nil {
		s.addEventLocked(eventErr, "Не удалось перезапустить Spotify: "+err.Error())
	} else {
		s.addEventLocked(eventInfo, "Spotify перезапущен")
	}
	s.mu.Unlock()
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
	s.mu.Lock()
	isNew := info.LatestTag != s.snap.LatestReleaseTag
	s.snap.LatestReleaseTag = info.LatestTag
	s.snap.LatestReleaseURL = info.ReleaseURL
	if isNew {
		s.addEventLocked(eventInfo, "Доступно обновление: "+info.LatestTag)
	}
	s.mu.Unlock()
	if isNew {
		s.emitUpdate()
		s.notify("Spotify-ipfinder", "Доступно обновление "+info.LatestTag)
	}
	return info, nil
}

func (s *Service) persistConfig(cfg config.Config) {
	if s.d.DataDir == "" || s.d.SaveConfig == nil {
		return
	}
	if err := s.d.SaveConfig(s.configPath(), cfg); err != nil {
		s.mu.Lock()
		s.addEventLocked(eventWarn, "Не удалось сохранить настройки: "+err.Error())
		s.mu.Unlock()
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
			s.snap.StatusText = "Мониторинг отключён"
		}
	} else if !s.snap.ManualPaused && s.snap.State == StatePaused {
		s.snap.State = StateStarting
		s.snap.StatusText = "Мониторинг включён"
		s.snap.NextCheckAt = time.Time{}
	}
	cfg := s.cfg
	s.mu.Unlock()
	s.persistConfig(cfg)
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
			s.snap.StatusText = "На паузе"
		}
	} else if s.snap.WatchdogEnabled && s.snap.State == StatePaused {
		s.snap.State = StateStarting
		s.snap.StatusText = "Мониторинг возобновлён"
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
	cfg := s.cfg
	s.mu.Unlock()
	s.persistConfig(cfg)
	s.emitUpdate()
}

// SetNotificationsEnabled toggles user notifications and persists config.
func (s *Service) SetNotificationsEnabled(enabled bool) {
	s.mu.Lock()
	s.cfg.NotificationsEnabled = enabled
	s.snap.NotificationsEnabled = enabled
	cfg := s.cfg
	s.mu.Unlock()
	s.persistConfig(cfg)
	s.emitUpdate()
}
