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
)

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

func (s *Service) nextCheckAtLocked(now time.Time, intervalSec int) time.Time {
	if !s.cfg.Watchdog.Enabled || s.snap.ManualPaused {
		return time.Time{}
	}
	return now.Add(time.Duration(intervalSec) * time.Second)
}

func (s *Service) storePending(best probe.IPResult, overrides map[string]string, now time.Time, notify bool, text string) {
	pending := newPendingApply(best, overrides, now)
	s.mu.Lock()
	s.snap.PendingApply = pending
	s.snap.State = StateNeedsApply
	s.snap.StatusText = text
	s.snap.NextCheckAt = s.nextCheckAtLocked(now, s.cfg.Watchdog.IntervalSec)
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
		enabled := s.cfg.Watchdog.Enabled
		paused := s.snap.ManualPaused
		s.mu.Unlock()
		if !enabled {
			return ScanSummary{BestIP: best.IP, Message: i18n.T("watchdog.status_disabled")}
		}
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
	if err := ctx.Err(); err != nil {
		return ScanSummary{BestIP: best.IP, Message: err.Error()}
	}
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
	if cerr := ctx.Err(); cerr != nil {
		return ScanSummary{BestIP: best.IP, Message: cerr.Error()}
	}
	now := s.d.Now()
	msg := i18n.Tf("watchdog.event_hosts_update_err", err.Error())
	pending := newPendingApply(best, overrides, now)
	s.mu.Lock()
	s.snap.PendingApply = pending
	s.snap.State = StateError
	s.snap.StatusText = msg
	s.snap.NextCheckAt = s.nextCheckAtLocked(now, s.cfg.Watchdog.IntervalSec)
	ev := s.appendEventLocked(eventErr, msg)
	s.mu.Unlock()
	s.dispatchEvent(ev)
	if notify {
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
	autoRestart, ev := s.commitApplySuccessLocked(now, reason, msg, best.Latency, overrides, changed)
	s.dispatchEvent(ev)

	if changed && autoRestart {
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

func (s *Service) commitApplySuccessLocked(now time.Time, reason, msg string, latency time.Duration, overrides map[string]string, changed bool) (bool, Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if changed || reason == "watchdog" {
		s.lastSwitchOK = now
	}
	s.snap.PendingApply = nil
	if changed {
		s.snap.CoverFallbackIP = primaryCoverOverrideIP(overrides)
	}
	if latency > 0 {
		s.snap.LastPingMs = durationToPingMs(latency)
	}
	s.snap.Failures = 0
	s.snap.StatusText = msg
	if !s.cfg.Watchdog.Enabled || s.snap.ManualPaused {
		s.snap.State = StatePaused
		s.snap.NextCheckAt = time.Time{}
	} else {
		s.snap.State = StateOK
		s.snap.NextCheckAt = s.nextCheckAtLocked(now, s.cfg.Watchdog.IntervalSec)
	}
	ev := s.appendEventLocked(eventOK, msg)
	return s.cfg.Watchdog.AutoRestartSpotify, ev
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

func (s *Service) coverOverridesFromCached(primary probe.IPResult) map[string]string {
	s.mu.Lock()
	last := cloneResults(s.snap.LastResults)
	s.mu.Unlock()
	if len(last) == 0 {
		return nil
	}
	candidates := make([]probe.IPResult, 1, len(last)+1)
	candidates[0] = primary
	for _, r := range last {
		if !r.Working || r.IP == "" || r.IP == primary.IP {
			continue
		}
		candidates = append(candidates, probe.IPResult{
			IP:            r.IP,
			PassedDomains: r.PassedDomains,
			PassedCount:   r.PassedCount,
			TotalDomains:  r.TotalDomains,
			Latency:       r.Latency,
		})
	}
	overrides, _ := selectCoverOverrides(candidates)
	return overrides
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

	res, err := s.d.Prober.CheckSingleIP(ctx, ip, s.buildScanChecks(ctx, cfg))
	if err != nil {
		return s.handleSpecificIPError(ctx, ip, err)
	}
	if err := ctx.Err(); err != nil {
		return ScanSummary{BestIP: ip, Message: err.Error()}
	}
	return s.applyVerifiedSpecificIP(ctx, res, cfg, allowUAC)
}

func (s *Service) applyVerifiedSpecificIP(ctx context.Context, res probe.IPResult, cfg config.Config, allowUAC bool) ScanSummary {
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
	overrides := s.coverOverridesFromCached(res)
	applied := s.applyIP(ctx, "manual", res, overrides, cfg, allowUAC, false)
	summary.HostsChanged = applied.HostsChanged
	summary.Applied = applied.Applied
	summary.Pending = applied.Pending
	summary.NeedsAdmin = applied.NeedsAdmin
	summary.Message = applied.Message
	s.wake()
	return summary
}

func (s *Service) handleSpecificIPError(ctx context.Context, ip string, err error) ScanSummary {
	msg := i18n.Tf("watchdog.event_ip_check_err", err.Error())
	var ev *Event
	s.mu.Lock()
	if ctx.Err() == nil {
		s.snap.State = StateError
		s.snap.StatusText = msg
		e := s.appendEventLocked(eventErr, msg)
		ev = &e
	}
	s.mu.Unlock()
	if ev != nil {
		s.dispatchEvent(*ev)
		s.notify(i18n.T("watchdog.notify_title"), msg)
	}
	return ScanSummary{BestIP: ip, Message: msg}
}
