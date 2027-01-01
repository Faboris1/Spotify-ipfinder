package watchdog

import (
	"context"
	"slices"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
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
	bestMs := durationToPingMs(best.Latency)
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
	switch {
	case !s.cfg.Watchdog.Enabled:
		s.snap.State = StatePaused
		s.snap.StatusText = i18n.T("watchdog.status_disabled")
		s.snap.NextCheckAt = time.Time{}
	case s.snap.ManualPaused:
		s.snap.State = StatePaused
		s.snap.StatusText = i18n.T("watchdog.status_paused")
		s.snap.NextCheckAt = time.Time{}
	case prevState == StatePaused || prevState == StateNeedsApply || prevState == StateCooldown:
		s.snap.State = prevState
		s.snap.StatusText = prevStatus
	case s.snap.ActiveIP != "":
		s.snap.State = StateOK
		if prevStatus != "" && !isScanningStatus(prevStatus) {
			s.snap.StatusText = prevStatus
		} else {
			s.snap.StatusText = discoverMsg
		}
	default:
		s.snap.State = StateStarting
		s.snap.StatusText = discoverMsg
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
	if reason == "watchdog" {
		s.lastFailedScan = now
		s.snap.NextCheckAt = now.Add(time.Duration(cfg.Watchdog.FailedScanCooldownSec) * time.Second)
	}
	s.snap.State = StateError
	s.snap.StatusText = msg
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
