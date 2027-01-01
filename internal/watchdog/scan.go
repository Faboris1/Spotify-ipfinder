package watchdog

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
)

type scanProbeOutcome struct {
	existing    []string
	candidates  []string
	localLoadOK bool
	checks      []domains.DomainCheck
	results     []probe.IPResult
	early       *ScanSummary
}

func (s *Service) runScanProbes(ctx context.Context, reason string, cfg config.Config, notify bool) scanProbeOutcome {
	candidates, existingIPs, localLoadOK := s.gatherCandidates(ctx, cfg)
	if len(candidates) == 0 {
		sum := s.finishFailedScan(reason, cfg, i18n.T("watchdog.msg_no_candidates"), notify)
		return scanProbeOutcome{early: &sum}
	}

	alive, err := s.d.Prober.CheckStage1(ctx, candidates)
	if err != nil {
		sum := s.finishCancelledOrErr(ctx, err, len(candidates))
		return scanProbeOutcome{early: &sum}
	}
	if err := ctx.Err(); err != nil {
		sum := s.finishCancelledOrErr(ctx, err, len(candidates))
		return scanProbeOutcome{early: &sum}
	}
	if len(alive) == 0 {
		sum := s.finishFailedScan(reason, cfg, i18n.T("watchdog.msg_no_alive"), notify)
		return scanProbeOutcome{early: &sum}
	}

	checks := domains.DefaultDomains(cfg.ExtraCDN)
	if s.d.FetchRegionalDomains != nil {
		checks = domains.MergeRegionalChecks(checks, s.d.FetchRegionalDomains(ctx, nil))
	}
	results, err := s.d.Prober.FullCheck(ctx, alive, checks)
	if err != nil {
		sum := s.finishCancelledOrErr(ctx, err, len(candidates))
		return scanProbeOutcome{early: &sum}
	}
	if err := ctx.Err(); err != nil {
		sum := s.finishCancelledOrErr(ctx, err, len(candidates))
		return scanProbeOutcome{early: &sum}
	}
	return scanProbeOutcome{
		existing:    existingIPs,
		candidates:  candidates,
		localLoadOK: localLoadOK,
		checks:      checks,
		results:     results,
	}
}

// FullScanAndApply performs a single-flight candidate fetch, Stage 1 filter,
// full domain probe, report persistence, and optional hosts application.
func (s *Service) FullScanAndApply(ctx context.Context, reason string, allowUAC bool, notify bool) ScanSummary {
	if !s.scanMu.TryLock() {
		return ScanSummary{Busy: true, Message: i18n.T("watchdog.msg_busy_scan")}
	}
	defer s.scanMu.Unlock()

	cfg := s.beginScan(reason)
	defer s.endScan()

	out := s.runScanProbes(ctx, reason, cfg, notify)
	if out.early != nil {
		return *out.early
	}
	return s.processScanResults(ctx, reason, cfg, out.existing, out.candidates, out.localLoadOK, out.checks, out.results, allowUAC, notify)
}

// FullScanOnly discovers and persists working IPs without modifying hosts,
// setting PendingApply, or restarting Spotify.
func (s *Service) FullScanOnly(ctx context.Context, reason string) ScanSummary {
	if !s.scanMu.TryLock() {
		return ScanSummary{Busy: true, Message: i18n.T("watchdog.msg_busy_scan")}
	}
	defer s.scanMu.Unlock()

	s.mu.Lock()
	prevState, prevStatus := s.snap.State, s.snap.StatusText
	s.mu.Unlock()

	cfg := s.beginScan(reason)
	defer s.endScan()

	out := s.runScanProbes(ctx, reason, cfg, false)
	if out.early != nil {
		return *out.early
	}
	return s.finishDiscoverResults(reason, cfg, prevState, prevStatus, out)
}

func (s *Service) recordScanEntries(now time.Time, entries []storage.ResultEntry) {
	s.mu.Lock()
	s.scanGen++
	s.snap.LastResults = cloneResults(entries)
	s.lastPingRefreshAt = now
	s.mu.Unlock()
}

func (s *Service) finishDiscoverResults(reason string, cfg config.Config, prevState State, prevStatus string, out scanProbeOutcome) ScanSummary {
	now := s.d.Now()
	entries, workingIPs, working := toResultEntries(out.results, cfg.MinPassedDomains)
	s.persistScanOutputs(now, cfg, out.existing, workingIPs, out.localLoadOK, entries, len(out.checks))
	s.recordScanEntries(now, entries)

	summary := ScanSummary{Scanned: len(out.candidates), Working: len(working), Results: out.results}
	if len(working) == 0 {
		summary.Message = s.finishFailedScan(reason, cfg, i18n.T("watchdog.msg_no_working"), false).Message
		return summary
	}

	best := working[0]
	bestMs := max(0, int(best.Latency.Round(time.Millisecond).Milliseconds()))
	discoverMsg := i18n.Tf("watchdog.event_discover_done", len(working), best.IP, bestMs)
	s.restoreAfterDiscover(prevState, prevStatus, discoverMsg)

	summary.BestIP = best.IP
	summary.BestPassed = best.PassedCount
	summary.BestTotal = best.TotalDomains
	summary.BestPing = best.Latency
	summary.Message = discoverMsg
	return summary
}

func (s *Service) restoreAfterDiscover(prevState State, prevStatus, discoverMsg string) {
	s.mu.Lock()
	switch prevState {
	case StatePaused, StateNeedsApply, StateCooldown:
		s.snap.State = prevState
		s.snap.StatusText = prevStatus
	default:
		if s.snap.ActiveIP != "" {
			s.snap.State = StateOK
			if prevStatus != "" && !isScanningStatus(prevStatus) {
				s.snap.StatusText = prevStatus
			} else {
				s.snap.StatusText = discoverMsg
			}
		} else {
			s.snap.State = StateStarting
			s.snap.StatusText = discoverMsg
		}
	}
	ev := s.appendEventLocked(eventOK, discoverMsg)
	s.mu.Unlock()
	s.dispatchEvent(ev)
	s.emitUpdate()
}

func isScanningStatus(status string) bool {
	return status == "" ||
		status == i18n.For(i18n.LangRU, "watchdog.status_scanning") ||
		status == i18n.For(i18n.LangEN, "watchdog.status_scanning")
}

func (s *Service) beginScan(reason string) config.Config {
	msg := i18n.T("watchdog.event_scan_manual")
	if reason == "watchdog" {
		msg = i18n.T("watchdog.event_scan_auto")
	}
	s.mu.Lock()
	cfg := s.cfg
	s.scanning = true
	s.snap.State = StateScanning
	s.snap.StatusText = i18n.T("watchdog.status_scanning")
	ev := s.appendEventLocked(eventInfo, msg)
	s.mu.Unlock()
	s.dispatchEvent(ev)
	s.emitUpdate()
	return cfg
}

func (s *Service) endScan() {
	var ev *Event
	s.mu.Lock()
	s.scanning = false
	if s.snap.State == StateScanning {
		s.restoreFromScanningLocked()
		e := s.appendEventLocked(eventWarn, s.snap.StatusText)
		ev = &e
	}
	s.mu.Unlock()
	if ev != nil {
		s.dispatchEvent(*ev)
	}
	s.emitUpdate()
}

func (s *Service) restoreFromScanningLocked() {
	switch {
	case !s.cfg.Watchdog.Enabled:
		s.snap.State = StatePaused
		s.snap.StatusText = i18n.T("watchdog.status_disabled")
	case s.snap.ManualPaused:
		s.snap.State = StatePaused
		s.snap.StatusText = i18n.T("watchdog.status_paused")
	case s.snap.PendingApply != nil:
		s.snap.State = StateNeedsApply
		s.snap.StatusText = i18n.T("watchdog.status_pending")
	default:
		s.snap.State = StateError
		if isScanningStatus(s.snap.StatusText) {
			s.snap.StatusText = i18n.T("watchdog.status_interrupted")
		}
	}
}

func (s *Service) gatherCandidates(ctx context.Context, cfg config.Config) (candidates, existing []string, localLoadOK bool) {
	seen := make(map[string]struct{})
	add := func(ip string) {
		if ip == "" {
			return
		}
		if _, dup := seen[ip]; dup {
			return
		}
		seen[ip] = struct{}{}
		candidates = append(candidates, ip)
	}

	if s.d.DataDir != "" {
		loaded, err := s.d.LoadIPs(s.ipsPath())
		if err != nil {
			s.recordEvent(eventWarn, i18n.Tf("watchdog.event_ips_read_err", err.Error()))
		} else {
			localLoadOK = true
			existing = loaded
			for _, ip := range loaded {
				add(ip)
			}
		}
	}
	st, err := s.d.ReadStatus(s.d.HostsPath, s.backupDir())
	if err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_hosts_read_err", err.Error()))
	} else if st.Active && st.IP != "" {
		add(st.IP)
	}
	if s.d.FetchOnlineIPs != nil {
		online, warnings := s.d.FetchOnlineIPs(ctx, cfg.ListURLs, nil, 0)
		s.recordCappedWarnings(warnings, 0)
		for _, ip := range online {
			add(ip)
		}
	}
	if s.d.FetchSmartCandidates != nil {
		smart, warnings := s.d.FetchSmartCandidates(ctx, nil)
		s.recordCappedWarnings(warnings, 5)
		for _, ip := range smart {
			add(ip)
		}
	}
	return candidates, existing, localLoadOK
}

func (s *Service) recordCappedWarnings(warnings []string, limit int) {
	recorded := 0
	for _, w := range warnings {
		if w == "" {
			continue
		}
		s.recordEvent(eventWarn, w)
		recorded++
		if limit > 0 && recorded >= limit {
			break
		}
	}
}

func (s *Service) finishCancelledOrErr(ctx context.Context, err error, scanned int) ScanSummary {
	msg := err.Error()
	var ev *Event
	s.mu.Lock()
	if ctx.Err() == nil {
		s.snap.State = StateError
		s.snap.StatusText = msg
		e := s.appendEventLocked(eventErr, i18n.Tf("watchdog.event_scan_err", msg))
		ev = &e
	}
	s.mu.Unlock()
	if ev != nil {
		s.dispatchEvent(*ev)
	}
	return ScanSummary{Scanned: scanned, Message: msg}
}

func (s *Service) finishFailedScan(reason string, cfg config.Config, msg string, notify bool) ScanSummary {
	now := s.d.Now()
	s.mu.Lock()
	s.lastFailedScan = now
	s.snap.State = StateError
	s.snap.StatusText = msg
	if reason == "watchdog" {
		s.snap.NextCheckAt = now.Add(time.Duration(cfg.Watchdog.FailedScanCooldownSec) * time.Second)
	}
	ev := s.appendEventLocked(eventWarn, msg)
	s.mu.Unlock()
	s.dispatchEvent(ev)
	if notify {
		s.notify(i18n.T("watchdog.notify_title"), msg)
	}
	return ScanSummary{Message: msg}
}

func (s *Service) processScanResults(
	ctx context.Context,
	reason string,
	cfg config.Config,
	existing, candidates []string,
	localLoadOK bool,
	checks []domains.DomainCheck,
	results []probe.IPResult,
	allowUAC, notify bool,
) ScanSummary {
	now := s.d.Now()
	entries, workingIPs, working := toResultEntries(results, cfg.MinPassedDomains)
	s.persistScanOutputs(now, cfg, existing, workingIPs, localLoadOK, entries, len(checks))
	s.recordScanEntries(now, entries)

	summary := ScanSummary{Scanned: len(candidates), Working: len(working), Results: results}
	if len(working) == 0 {
		summary.Message = s.finishFailedScan(reason, cfg, i18n.T("watchdog.msg_no_working"), notify).Message
		return summary
	}

	best := working[0]
	overrides, coverIP := selectCoverOverrides(working)
	if coverIP != "" {
		s.recordEvent(eventInfo, i18n.Tf("watchdog.event_cover_fallback", coverIP))
	}
	summary.BestIP = best.IP
	summary.BestPassed = best.PassedCount
	summary.BestTotal = best.TotalDomains
	summary.BestPing = best.Latency

	if reason == "watchdog" && !cfg.Watchdog.AutoApplyHosts {
		s.storePending(best, overrides, now, notify, i18n.T("watchdog.status_pending_auto_off"))
		summary.Pending = true
		summary.Message = i18n.Tf("watchdog.msg_found_pending", best.IP, best.PassedCount, best.TotalDomains)
		return summary
	}

	applied := s.applyIP(ctx, reason, best, overrides, cfg, allowUAC, notify)
	summary.HostsChanged = applied.HostsChanged
	summary.Applied = applied.Applied
	summary.Pending = applied.Pending
	summary.NeedsAdmin = applied.NeedsAdmin
	summary.Message = applied.Message
	return summary
}

var coverFallbackDomains = []string{"misc.scdn.co", "i.scdn.co"}

func selectCoverOverrides(working []probe.IPResult) (map[string]string, string) {
	if len(working) < 2 {
		return nil, ""
	}
	bestPassed := make(map[string]struct{}, len(working[0].PassedDomains))
	for _, d := range working[0].PassedDomains {
		bestPassed[d] = struct{}{}
	}
	var overrides map[string]string
	for _, dom := range coverFallbackDomains {
		if _, ok := bestPassed[dom]; ok {
			continue
		}
		if ip := findFallbackIPForDomain(working[1:], dom); ip != "" {
			if overrides == nil {
				overrides = make(map[string]string)
			}
			overrides[dom] = ip
		}
	}
	return overrides, primaryCoverOverrideIP(overrides)
}

func findFallbackIPForDomain(candidates []probe.IPResult, domain string) string {
	for _, r := range candidates {
		if slices.Contains(r.PassedDomains, domain) {
			return r.IP
		}
	}
	return ""
}

func primaryCoverOverrideIP(overrides map[string]string) string {
	for _, dom := range coverFallbackDomains {
		if ip := overrides[dom]; ip != "" {
			return ip
		}
	}
	return ""
}

func coverFallbackFromDomainIPs(primaryIP string, domainIPs map[string]string) string {
	if primaryIP == "" || len(domainIPs) == 0 {
		return ""
	}
	for _, dom := range coverFallbackDomains {
		if ip := domainIPs[dom]; ip != "" && ip != primaryIP {
			return ip
		}
	}
	return ""
}

func toResultEntries(results []probe.IPResult, minPass int) ([]storage.ResultEntry, []string, []probe.IPResult) {
	entries := make([]storage.ResultEntry, 0, len(results))
	var workingIPs []string
	var working []probe.IPResult
	for _, r := range results {
		ok := r.PassedCount >= minPass
		entries = append(entries, storage.ResultEntry{
			IP:            r.IP,
			PassedCount:   r.PassedCount,
			TotalDomains:  r.TotalDomains,
			Latency:       r.Latency,
			LatencyFailed: r.LatencyFailed,
			Working:       ok,
			PassedDomains: slices.Clone(r.PassedDomains),
			FailedDomains: slices.Clone(r.FailedDomains),
		})
		if ok {
			workingIPs = append(workingIPs, r.IP)
			working = append(working, r)
		}
	}
	return entries, workingIPs, working
}

func (s *Service) persistScanOutputs(now time.Time, cfg config.Config, existing, workingIPs []string, localLoadOK bool, entries []storage.ResultEntry, totalDomains int) {
	if s.d.DataDir == "" {
		return
	}
	if err := s.d.WriteResults(s.resultsPath(), now, entries, totalDomains, cfg.MinPassedDomains); err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_results_txt_err", err.Error()))
	}
	if err := s.d.SaveResultsJSON(s.resultsJSONPath(), storage.ResultsSnapshot{
		Timestamp:    now,
		TotalDomains: totalDomains,
		MinPass:      cfg.MinPassedDomains,
		Results:      entries,
	}); err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_results_json_err", err.Error()))
	}
	if len(workingIPs) == 0 {
		return
	}
	if !localLoadOK {
		s.recordEvent(eventWarn, i18n.T("watchdog.event_ips_skip"))
		return
	}
	if err := s.d.SaveIPs(s.ipsPath(), existing, workingIPs, cfg.PruneDead); err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_ips_save_err", err.Error()))
	}
}

func newPendingApply(best probe.IPResult, overrides map[string]string, now time.Time) *PendingApply {
	return &PendingApply{
		IP:              best.IP,
		PassedDomains:   slices.Clone(best.PassedDomains),
		DomainOverrides: maps.Clone(overrides),
		PassedCount:     best.PassedCount,
		TotalDomains:    best.TotalDomains,
		Latency:         best.Latency,
		FoundAt:         now,
	}
}

func (s *Service) storePending(best probe.IPResult, overrides map[string]string, now time.Time, notify bool, text string) {
	pending := newPendingApply(best, overrides, now)
	s.mu.Lock()
	s.snap.PendingApply = pending
	s.snap.State = StateNeedsApply
	s.snap.StatusText = text
	s.snap.NextCheckAt = now.Add(time.Duration(s.cfg.Watchdog.IntervalSec) * time.Second)
	ev := s.appendEventLocked(eventWarn, i18n.Tf("watchdog.event_pending", best.IP, best.PassedCount, best.TotalDomains))
	s.mu.Unlock()
	s.dispatchEvent(ev)
	if notify {
		s.notify(i18n.T("watchdog.notify_title"), i18n.Tf("watchdog.notify_pending", best.IP, best.PassedCount, best.TotalDomains))
	}
}

func (s *Service) hostsMatches(ip string, passed []string, overrides map[string]string, managed []string) bool {
	if len(overrides) > 0 && s.d.HostsAlreadyMatchesDomainIPs != nil {
		return s.d.HostsAlreadyMatchesDomainIPs(s.d.HostsPath, ip, passed, overrides, managed)
	}
	if s.d.HostsAlreadyMatches != nil {
		return s.d.HostsAlreadyMatches(s.d.HostsPath, ip, passed, managed)
	}
	if s.d.HostsAlreadyMatchesDomainIPs != nil {
		return s.d.HostsAlreadyMatchesDomainIPs(s.d.HostsPath, ip, passed, overrides, managed)
	}
	return false
}

func (s *Service) updateHosts(ip string, passed []string, overrides map[string]string, managed []string, keep int, force bool) (bool, error) {
	bdir, err := s.ensureBackupDirProtected()
	if err != nil {
		return false, err
	}
	if len(overrides) > 0 && s.d.UpdateHostsDomainIPs != nil {
		return s.d.UpdateHostsDomainIPs(s.d.HostsPath, bdir, ip, passed, overrides, managed, keep, force)
	}
	if s.d.UpdateHosts != nil {
		return s.d.UpdateHosts(s.d.HostsPath, bdir, ip, passed, managed, keep, force)
	}
	if s.d.UpdateHostsDomainIPs != nil {
		return s.d.UpdateHostsDomainIPs(s.d.HostsPath, bdir, ip, passed, overrides, managed, keep, force)
	}
	return false, i18nError("watchdog.err_updater_unavailable")
}

func (s *Service) elevatedApply(ctx context.Context, ip string, passed []string, overrides map[string]string, managed []string) (bool, error) {
	if len(overrides) > 0 && s.d.ElevatedApplyDomainIPs != nil {
		return s.d.ElevatedApplyDomainIPs(ctx, ip, passed, overrides, managed)
	}
	if s.d.ElevatedApply != nil {
		return s.d.ElevatedApply(ctx, ip, passed, managed)
	}
	if s.d.ElevatedApplyDomainIPs != nil {
		return s.d.ElevatedApplyDomainIPs(ctx, ip, passed, overrides, managed)
	}
	return false, errNeedsAdmin
}

func (s *Service) applyIP(ctx context.Context, reason string, best probe.IPResult, overrides map[string]string, cfg config.Config, allowUAC, notify bool) ScanSummary {
	if reason == "watchdog" {
		s.mu.Lock()
		paused := s.snap.ManualPaused
		s.mu.Unlock()
		if paused {
			return ScanSummary{BestIP: best.IP, Message: i18n.T("watchdog.status_paused")}
		}
	}
	managed := domains.AllManagedHosts(cfg.ExtraCDN)
	isAdmin := s.d.IsAdmin()
	if !isAdmin && s.hostsMatches(best.IP, best.PassedDomains, overrides, managed) {
		return s.finishApplySuccess(ctx, reason, best, overrides, cfg, isAdmin, false, notify)
	}
	var (
		changed bool
		err     error
	)
	if isAdmin {
		changed, err = s.updateHosts(best.IP, best.PassedDomains, overrides, managed, cfg.KeepBackups, false)
	} else if allowUAC && (s.d.ElevatedApply != nil || s.d.ElevatedApplyDomainIPs != nil) {
		changed, err = s.elevatedApply(ctx, best.IP, best.PassedDomains, overrides, managed)
	} else {
		s.storePending(best, overrides, s.d.Now(), notify, i18n.T("watchdog.status_needs_admin"))
		return ScanSummary{BestIP: best.IP, Pending: true, NeedsAdmin: true, Message: i18n.T("watchdog.msg_needs_admin_confirm")}
	}

	if err != nil {
		return s.handleApplyError(ctx, best, overrides, err, notify)
	}
	return s.finishApplySuccess(ctx, reason, best, overrides, cfg, isAdmin, changed, notify)
}

func (s *Service) handleApplyError(ctx context.Context, best probe.IPResult, overrides map[string]string, err error, notify bool) ScanSummary {
	if errors.Is(err, elevate.ErrUACCancelled) {
		s.storePending(best, overrides, s.d.Now(), notify, i18n.T("watchdog.status_uac_cancelled"))
		return ScanSummary{BestIP: best.IP, Pending: true, NeedsAdmin: true, Message: i18n.T("watchdog.msg_uac_cancelled")}
	}
	now := s.d.Now()
	msg := i18n.Tf("watchdog.event_hosts_update_err", err.Error())
	pending := newPendingApply(best, overrides, now)
	s.mu.Lock()
	s.snap.PendingApply = pending
	s.snap.State = StateError
	s.snap.StatusText = msg
	s.snap.NextCheckAt = now.Add(time.Duration(s.cfg.Watchdog.IntervalSec) * time.Second)
	ev := s.appendEventLocked(eventErr, msg)
	s.mu.Unlock()
	s.dispatchEvent(ev)
	if notify && ctx.Err() == nil {
		s.notify(i18n.T("watchdog.notify_title"), msg)
	}
	return ScanSummary{BestIP: best.IP, Pending: true, NeedsAdmin: !s.d.IsAdmin(), Message: msg}
}

func (s *Service) finishApplySuccess(ctx context.Context, reason string, best probe.IPResult, overrides map[string]string, cfg config.Config, isAdmin, changed, notify bool) ScanSummary {
	if changed && isAdmin {
		s.flushDNSIfEnabled(ctx, cfg)
	}
	s.refreshHostsStatus()

	now := s.d.Now()
	msg := i18n.Tf("watchdog.msg_applied", best.IP, best.PassedCount, best.TotalDomains)
	if !changed {
		msg = i18n.Tf("watchdog.msg_already_active", best.IP, best.PassedCount, best.TotalDomains)
	}

	s.mu.Lock()
	if changed || reason == "watchdog" {
		s.lastSwitchOK = now
	}
	s.snap.PendingApply = nil
	s.snap.CoverFallbackIP = primaryCoverOverrideIP(overrides)
	s.snap.Failures = 0
	s.snap.State = StateOK
	s.snap.StatusText = msg
	s.snap.NextCheckAt = now.Add(time.Duration(cfg.Watchdog.IntervalSec) * time.Second)
	ev := s.appendEventLocked(eventOK, msg)
	s.mu.Unlock()
	s.dispatchEvent(ev)

	if changed && cfg.Watchdog.AutoRestartSpotify {
		s.maybeAutoRestartSpotify(ctx)
	}
	if notify && ctx.Err() == nil {
		s.notify(i18n.T("watchdog.notify_title"), msg)
	}
	return ScanSummary{
		BestIP:       best.IP,
		BestPassed:   best.PassedCount,
		BestTotal:    best.TotalDomains,
		BestPing:     best.Latency,
		HostsChanged: changed,
		Applied:      true,
		Message:      msg,
	}
}

func (s *Service) maybeAutoRestartSpotify(ctx context.Context) {
	if s.d.RestartSpotify == nil {
		return
	}
	if s.d.SpotifyRunning != nil && !s.d.SpotifyRunning() {
		return
	}
	err := s.d.RestartSpotify(ctx)
	if err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_spotify_restart_err", err.Error()))
		return
	}
	s.recordEvent(eventInfo, i18n.T("watchdog.event_spotify_restarted"))
}

// ApplyPending applies the currently stored PendingApply IP, prompting for UAC
// when non-admin and ElevatedApply is configured.
func (s *Service) ApplyPending(ctx context.Context) (bool, string) {
	if !s.scanMu.TryLock() {
		return false, i18n.T("watchdog.msg_busy_op")
	}
	defer s.scanMu.Unlock()

	s.mu.Lock()
	pending := s.snap.PendingApply
	cfg := s.cfg
	if pending == nil {
		s.mu.Unlock()
		return false, i18n.T("watchdog.msg_no_pending")
	}
	s.scanning = true
	best := probe.IPResult{
		IP:            pending.IP,
		PassedDomains: slices.Clone(pending.PassedDomains),
		PassedCount:   pending.PassedCount,
		TotalDomains:  pending.TotalDomains,
		Latency:       pending.Latency,
	}
	overrides := maps.Clone(pending.DomainOverrides)
	s.mu.Unlock()
	defer s.endScan()

	res := s.applyIP(ctx, "manual", best, overrides, cfg, true, false)
	s.wake()
	return res.Applied, res.Message
}

// ApplySpecificIP verifies ip with CheckSingleIP and applies it using the same
// admin, UAC, and pending-apply rules as FullScanAndApply.
func (s *Service) ApplySpecificIP(ctx context.Context, ip string, allowUAC bool) ScanSummary {
	if !s.scanMu.TryLock() {
		return ScanSummary{Busy: true, Message: i18n.T("watchdog.msg_busy_op")}
	}
	defer s.scanMu.Unlock()

	s.mu.Lock()
	cfg := s.cfg
	s.scanning = true
	s.mu.Unlock()
	defer s.endScan()

	res, err := s.d.Prober.CheckSingleIP(ctx, ip, domains.DefaultDomains(cfg.ExtraCDN))
	if err != nil {
		msg := i18n.Tf("watchdog.event_ip_check_err", err.Error())
		s.mu.Lock()
		s.snap.State = StateError
		s.snap.StatusText = msg
		ev := s.appendEventLocked(eventErr, msg)
		s.mu.Unlock()
		s.dispatchEvent(ev)
		if ctx.Err() == nil {
			s.notify(i18n.T("watchdog.notify_title"), msg)
		}
		return ScanSummary{BestIP: ip, Message: msg}
	}
	summary := ScanSummary{
		Scanned:    1,
		BestIP:     res.IP,
		BestPassed: res.PassedCount,
		BestTotal:  res.TotalDomains,
		BestPing:   res.Latency,
		Results:    []probe.IPResult{res},
	}
	if res.PassedCount < cfg.MinPassedDomains {
		msg := i18n.Tf("watchdog.msg_below_threshold", res.IP, res.PassedCount, res.TotalDomains, cfg.MinPassedDomains)
		s.recordEvent(eventWarn, msg)
		summary.Message = msg
		return summary
	}
	summary.Working = 1
	applied := s.applyIP(ctx, "manual", res, nil, cfg, allowUAC, false)
	summary.HostsChanged = applied.HostsChanged
	summary.Applied = applied.Applied
	summary.Pending = applied.Pending
	summary.NeedsAdmin = applied.NeedsAdmin
	summary.Message = applied.Message
	s.wake()
	return summary
}
