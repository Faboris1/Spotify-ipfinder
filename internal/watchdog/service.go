package watchdog

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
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

var (
	errNeedsAdmin              = i18nError("watchdog.err_needs_admin")
	errProtectedBackupDirUnset = i18nError("elev.err.backup_dir_unset")
)

// Service owns application state, scan orchestration, hosts operations, and settings.
type Service struct {
	d      Deps
	scanMu sync.Mutex
	saveMu sync.Mutex
	pingMu sync.Mutex

	mu                sync.Mutex
	cfg               config.Config
	snap              Snapshot
	domainIPs         map[string]string
	scanning          bool
	scanGen           uint64
	updateGen         uint64
	lastPingRefreshAt time.Time
	lastSwitchOK      time.Time
	lastFailedScan    time.Time
	wakeFn            func()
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
	d = applyDefaultStorageIO(d)
	d = applyDefaultSystemIO(d)
	return applyDefaultHostsMatchIO(d)
}

func applyDefaultStorageIO(d Deps) Deps {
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
	if d.SaveConfig == nil {
		d.SaveConfig = config.Save
	}
	return d
}

func applyDefaultSystemIO(d Deps) Deps {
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
	return d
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
		s.loadCachedResults()
	}
	s.refreshHostsStatus()
	return s
}

func (s *Service) loadCachedResults() {
	cached, err := s.d.LoadResultsJSON(s.resultsJSONPath())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.recordEvent(eventWarn, i18n.Tf("watchdog.event_results_json_load_err", err.Error()))
		}
		return
	}
	if len(cached.Results) > 0 {
		s.mu.Lock()
		s.snap.LastResults = cloneResults(cached.Results)
		s.mu.Unlock()
	}
}

func (s *Service) configPath() string      { return filepath.Join(s.d.DataDir, configFileName) }
func (s *Service) ipsPath() string         { return filepath.Join(s.d.DataDir, ipsFileName) }
func (s *Service) resultsPath() string     { return filepath.Join(s.d.DataDir, resultsFileName) }
func (s *Service) resultsJSONPath() string { return filepath.Join(s.d.DataDir, resultsJSONFileName) }

var (
	ensureProtectedBackupDir = hosts.EnsureProtectedDir
	isProcessElevated        = winutil.IsElevated
)

func (s *Service) backupDir() string {
	prot := strings.TrimSpace(s.d.ProtectedBackupDir)
	if prot != "" && s.d.IsAdmin() {
		return prot
	}
	if s.d.RequireProtectedBackupDir && s.d.IsAdmin() && isProcessElevated() {
		return ""
	}
	return s.d.DataDir
}

func (s *Service) ensureBackupDirProtected() (string, error) {
	prot := strings.TrimSpace(s.d.ProtectedBackupDir)
	if s.d.IsAdmin() && isProcessElevated() {
		if prot == "" {
			if s.d.RequireProtectedBackupDir {
				return "", errProtectedBackupDirUnset
			}
			return s.backupDir(), nil
		}
		if err := ensureProtectedBackupDir(prot); err != nil {
			return "", err
		}
		return prot, nil
	}
	return s.backupDir(), nil
}

func durationToPingMs(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return max(1, int(d.Round(time.Millisecond).Milliseconds()))
}

func (s *Service) beginBusyOp() func() {
	s.mu.Lock()
	s.scanning = true
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.scanning = false
		s.mu.Unlock()
		s.wake()
	}
}

// SetWakeFunc registers a callback used to interrupt the background Watchdog
// loop immediately when service state changes.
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
	if len(s.snap.Events) < maxEvents {
		s.snap.Events = append(s.snap.Events, ev)
		return ev
	}
	copy(s.snap.Events, s.snap.Events[1:])
	s.snap.Events[len(s.snap.Events)-1] = ev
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
