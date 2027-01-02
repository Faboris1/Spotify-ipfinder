package watchdog

import (
	"context"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
)

type scanProbeOutcome struct {
	startedAt   time.Time
	existing    []string
	candidates  []string
	localLoadOK bool
	checks      []domains.DomainCheck
	results     []probe.IPResult
	early       *ScanSummary
}

func (s *Service) buildScanChecks(ctx context.Context, cfg config.Config) []domains.DomainCheck {
	checks := domains.DefaultDomains(cfg.ExtraCDN)
	if s.d.FetchRegionalDomains != nil {
		checks = domains.MergeRegionalChecks(checks, s.d.FetchRegionalDomains(ctx, nil))
	}
	return checks
}

func (s *Service) runScanProbes(ctx context.Context, reason string, cfg config.Config, notify bool) scanProbeOutcome {
	startedAt := s.d.Now()
	candidates, existingIPs, localLoadOK := s.gatherCandidates(ctx, cfg)
	if len(candidates) == 0 {
		sum := s.finishFailedScan(reason, cfg, 0, i18n.T("watchdog.msg_no_candidates"), notify)
		return scanProbeOutcome{early: &sum}
	}
	alive, early := s.runStage1Probe(ctx, reason, cfg, candidates, notify)
	if early != nil {
		return scanProbeOutcome{early: early}
	}
	checks := s.buildScanChecks(ctx, cfg)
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
		startedAt:   startedAt,
		existing:    existingIPs,
		candidates:  candidates,
		localLoadOK: localLoadOK,
		checks:      checks,
		results:     results,
	}
}

func (s *Service) runStage1Probe(ctx context.Context, reason string, cfg config.Config, candidates []string, notify bool) ([]string, *ScanSummary) {
	alive, err := s.d.Prober.CheckStage1(ctx, candidates)
	if err != nil {
		sum := s.finishCancelledOrErr(ctx, err, len(candidates))
		return nil, &sum
	}
	if err := ctx.Err(); err != nil {
		sum := s.finishCancelledOrErr(ctx, err, len(candidates))
		return nil, &sum
	}
	if len(alive) == 0 {
		sum := s.finishFailedScan(reason, cfg, len(candidates), i18n.T("watchdog.msg_no_alive"), notify)
		return nil, &sum
	}
	return alive, nil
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
	return s.processScanResults(ctx, reason, cfg, out, allowUAC, notify)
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
	s.persistScanOutputs(now, now.Sub(out.startedAt), cfg, out.existing, workingIPs, out.localLoadOK, entries, len(out.checks))
	s.recordScanEntries(now, entries)

	summary := ScanSummary{Scanned: len(out.candidates), Working: len(working), Results: out.results}
	if len(working) == 0 {
		summary.Message = s.finishFailedScan(reason, cfg, len(out.candidates), i18n.T("watchdog.msg_no_working"), false).Message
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
		if s.snap.State != StatePaused {
			e := s.appendEventLocked(eventWarn, s.snap.StatusText)
			ev = &e
		}
	}
	s.mu.Unlock()
	if ev != nil {
		s.dispatchEvent(*ev)
	}
	s.emitUpdate()
	s.wake()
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
	existing, localLoadOK = s.addLocalCandidates(add)
	s.addHostsCandidates(add)
	online, onlineWarn, smart, smartWarn := s.fetchRemoteCandidates(ctx, cfg)
	s.recordCappedWarnings(onlineWarn, 5)
	for _, ip := range online {
		add(ip)
	}
	s.recordCappedWarnings(smartWarn, 5)
	for _, ip := range smart {
		add(ip)
	}
	return candidates, existing, localLoadOK
}

func (s *Service) addLocalCandidates(add func(string)) ([]string, bool) {
	if s.d.DataDir == "" {
		return nil, false
	}
	loaded, err := s.d.LoadIPs(s.ipsPath())
	if err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_ips_read_err", err.Error()))
		return nil, false
	}
	for _, ip := range loaded {
		add(ip)
	}
	return loaded, true
}

func (s *Service) addHostsCandidates(add func(string)) {
	st, err := s.d.ReadStatus(s.d.HostsPath, s.backupDir())
	if err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_hosts_read_err", err.Error()))
		return
	}
	if st.Active && st.IP != "" {
		add(st.IP)
	}
}

func (s *Service) fetchRemoteCandidates(ctx context.Context, cfg config.Config) (online, onlineWarn, smart, smartWarn []string) {
	if s.d.FetchOnlineIPs == nil && s.d.FetchSmartCandidates == nil {
		return nil, nil, nil, nil
	}
	if s.d.FetchOnlineIPs != nil && s.d.FetchSmartCandidates != nil {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			online, onlineWarn = s.d.FetchOnlineIPs(ctx, cfg.ListURLs, nil, 0)
		}()
		go func() {
			defer wg.Done()
			smart, smartWarn = s.d.FetchSmartCandidates(ctx, nil)
		}()
		wg.Wait()
		return online, onlineWarn, smart, smartWarn
	}
	if s.d.FetchOnlineIPs != nil {
		online, onlineWarn = s.d.FetchOnlineIPs(ctx, cfg.ListURLs, nil, 0)
	}
	if s.d.FetchSmartCandidates != nil {
		smart, smartWarn = s.d.FetchSmartCandidates(ctx, nil)
	}
	return online, onlineWarn, smart, smartWarn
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

func (s *Service) finishFailedScan(reason string, cfg config.Config, scanned int, msg string, notify bool) ScanSummary {
	now := s.d.Now()
	var ev Event
	paused := false
	s.mu.Lock()
	switch {
	case !s.cfg.Watchdog.Enabled:
		paused = true
		s.snap.State = StatePaused
		s.snap.StatusText = i18n.T("watchdog.status_disabled")
		s.snap.NextCheckAt = time.Time{}
	case s.snap.ManualPaused:
		paused = true
		s.snap.State = StatePaused
		s.snap.StatusText = i18n.T("watchdog.status_paused")
		s.snap.NextCheckAt = time.Time{}
	default:
		if reason == "watchdog" {
			s.lastFailedScan = now
			s.snap.NextCheckAt = now.Add(failedScanCooldownDur(cfg))
		}
		s.snap.State = StateError
		s.snap.StatusText = msg
	}
	ev = s.appendEventLocked(eventWarn, msg)
	s.mu.Unlock()
	s.dispatchEvent(ev)
	if notify && !paused {
		s.notify(i18n.T("watchdog.notify_title"), msg)
	}
	return ScanSummary{Scanned: scanned, Message: msg}
}

func (s *Service) processScanResults(
	ctx context.Context,
	reason string,
	cfg config.Config,
	out scanProbeOutcome,
	allowUAC, notify bool,
) ScanSummary {
	now := s.d.Now()
	entries, workingIPs, working := toResultEntries(out.results, cfg.MinPassedDomains)
	s.persistScanOutputs(now, now.Sub(out.startedAt), cfg, out.existing, workingIPs, out.localLoadOK, entries, len(out.checks))
	s.recordScanEntries(now, entries)

	summary := ScanSummary{Scanned: len(out.candidates), Working: len(working), Results: out.results}
	if len(working) == 0 {
		summary.Message = s.finishFailedScan(reason, cfg, len(out.candidates), i18n.T("watchdog.msg_no_working"), notify).Message
		return summary
	}
	return s.applyOrStoreBest(ctx, reason, cfg, now, working, summary, allowUAC, notify)
}

func (s *Service) applyOrStoreBest(
	ctx context.Context,
	reason string,
	cfg config.Config,
	now time.Time,
	working []probe.IPResult,
	summary ScanSummary,
	allowUAC, notify bool,
) ScanSummary {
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
