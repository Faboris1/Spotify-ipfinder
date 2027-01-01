package watchdog

import (
	"context"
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

func (s *Service) origBackupPath() string {
	bdir := s.backupDir()
	if bdir == "" {
		return ""
	}
	return filepath.Join(bdir, hosts.OrigBackupName)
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
	}
}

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
	st, err := s.d.ReadStatus(s.d.HostsPath, s.backupDir())
	if err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_hosts_read_err", err.Error()))
		return
	}
	s.mu.Lock()
	s.snap.ActiveIP = st.IP
	s.snap.DomainCount = len(st.Domains)
	s.snap.HasCovers = st.HasLikedCover
	if !st.Active {
		s.snap.CoverFallbackIP = ""
		s.domainIPs = nil
	} else {
		s.domainIPs = maps.Clone(st.DomainIPs)
		s.snap.CoverFallbackIP = coverFallbackFromDomainIPs(st.IP, st.DomainIPs)
	}
	s.mu.Unlock()
}

type lightCheckOverrideProber interface {
	LightCheckWithOverrides(ctx context.Context, ip string, checks []domains.DomainCheck, overrides map[string]string) (bool, time.Duration)
}

// RunLightCheck probes the lightweight Spotify domain set (including misc.scdn.co
// and geo-block checks) against the active hosts IP (or system DNS if none).
func (s *Service) RunLightCheck(ctx context.Context) (bool, string, time.Duration) {
	s.refreshHostsStatus()
	s.mu.Lock()
	ip := s.snap.ActiveIP
	overrides := maps.Clone(s.domainIPs)
	s.mu.Unlock()

	var (
		ok      bool
		latency time.Duration
	)
	if op, has := s.d.Prober.(lightCheckOverrideProber); has {
		ok, latency = op.LightCheckWithOverrides(ctx, ip, domains.LightCheckDomains(), overrides)
	} else {
		ok, latency = s.d.Prober.LightCheck(ctx, ip, domains.LightCheckDomains())
	}
	if latency > 0 {
		ms := durationToPingMs(latency)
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
		ms := durationToPingMs(latency)
		s.recordEvent(eventOK, i18n.Tf("watchdog.event_quick_ok", target, ms))
	} else {
		s.recordEvent(eventWarn, i18n.T("watchdog.event_quick_fail"))
	}
	s.emitUpdate()
	return ok, ip, latency
}

func (s *Service) removeManagedEntries(managed []string) (bool, error) {
	bdir, err := s.ensureBackupDirProtected()
	if err != nil {
		return false, err
	}
	if s.d.RemoveManagedResult != nil {
		return s.d.RemoveManagedResult(s.d.HostsPath, bdir, managed)
	}
	if s.d.RemoveManaged == nil {
		return false, i18nError("watchdog.err_remove_unavailable")
	}
	return true, s.d.RemoveManaged(s.d.HostsPath, bdir, managed)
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
	if !s.scanMu.TryLock() {
		return i18nError("watchdog.msg_busy_op")
	}
	defer s.scanMu.Unlock()
	defer s.beginBusyOp()()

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
	if !s.scanMu.TryLock() {
		return i18nError("watchdog.msg_busy_op")
	}
	defer s.scanMu.Unlock()
	defer s.beginBusyOp()()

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
	bdir, err := s.ensureBackupDirProtected()
	if err != nil {
		return false, "", err
	}
	if bdir == "" {
		return false, "", errProtectedBackupDirUnset
	}
	origPath := filepath.Join(bdir, hosts.OrigBackupName)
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
	s.snap.CoverFallbackIP = ""
	s.domainIPs = nil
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

// RecordUpdateError appends an error event for update failures and emits a snapshot update.
func (s *Service) RecordUpdateError(msg string) {
	s.recordEvent(eventErr, msg)
	s.emitUpdate()
}

// ClearLatestRelease clears any cached release tag/URL and emits an update if changed.
func (s *Service) ClearLatestRelease() {
	s.mu.Lock()
	s.updateGen++
	changed := s.snap.LatestReleaseTag != "" || s.snap.LatestReleaseURL != ""
	s.snap.LatestReleaseTag = ""
	s.snap.LatestReleaseURL = ""
	s.mu.Unlock()
	if changed {
		s.emitUpdate()
	}
}

func (s *Service) commitUpdateInfo(gen uint64, info UpdateInfo, now time.Time) (isNew bool, stale bool, ev *Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.updateGen != gen {
		return false, true, nil
	}
	s.snap.UpdateCheckedAt = now
	if !info.Available || info.LatestTag == "" {
		s.snap.LatestReleaseTag = ""
		s.snap.LatestReleaseURL = ""
		return false, false, nil
	}
	isNew = info.LatestTag != s.snap.LatestReleaseTag
	s.snap.LatestReleaseTag = info.LatestTag
	s.snap.LatestReleaseURL = info.ReleaseURL
	if isNew {
		e := s.appendEventLocked(eventInfo, i18n.Tf("watchdog.event_update_available", info.LatestTag))
		ev = &e
	}
	return isNew, false, ev
}

// CheckForUpdate checks for a newer release, records it in Snapshot, clears
// stale release info when no update is available, and notifies once per tag
// when notify is true and NotificationsEnabled is set.
func (s *Service) CheckForUpdate(ctx context.Context, notify bool) (UpdateInfo, error) {
	if s.d.CheckUpdate == nil {
		return UpdateInfo{}, nil
	}
	s.mu.Lock()
	s.updateGen++
	gen := s.updateGen
	s.mu.Unlock()

	info, err := s.d.CheckUpdate(ctx)
	if err != nil {
		return UpdateInfo{}, err
	}
	isNew, stale, ev := s.commitUpdateInfo(gen, info, s.d.Now())
	if stale {
		return info, nil
	}
	if ev != nil {
		s.dispatchEvent(*ev)
	}
	s.emitUpdate()
	if notify && isNew && ctx.Err() == nil {
		s.notify(i18n.T("watchdog.notify_title"), i18n.Tf("watchdog.notify_update", info.LatestTag))
	}
	return info, nil
}
