package watchdog

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
)

// FullScanAndApply performs a single-flight candidate fetch, Stage 1 filter,
// full domain probe, report persistence, and optional hosts application.
func (s *Service) FullScanAndApply(ctx context.Context, reason string, allowUAC bool, notify bool) ScanSummary {
	if !s.scanMu.TryLock() {
		return ScanSummary{Busy: true, Message: "Сканирование уже выполняется"}
	}
	defer s.scanMu.Unlock()

	cfg := s.beginScan(reason)
	defer s.endScan()

	candidates, existingIPs, localLoadOK := s.gatherCandidates(ctx, cfg)
	if len(candidates) == 0 {
		return s.finishFailedScan(reason, cfg, "Нет кандидатов IP для проверки", notify)
	}

	alive, err := s.d.Prober.CheckStage1(ctx, candidates)
	if err != nil {
		return s.finishCancelledOrErr(ctx, err, len(candidates))
	}
	if err := ctx.Err(); err != nil {
		return s.finishCancelledOrErr(ctx, err, len(candidates))
	}
	if len(alive) == 0 {
		return s.finishFailedScan(reason, cfg, "Ни один IP не прошёл быструю проверку", notify)
	}

	checks := domains.DefaultDomains(cfg.ExtraCDN)
	results, err := s.d.Prober.FullCheck(ctx, alive, checks)
	if err != nil {
		return s.finishCancelledOrErr(ctx, err, len(candidates))
	}
	if err := ctx.Err(); err != nil {
		return s.finishCancelledOrErr(ctx, err, len(candidates))
	}
	return s.processScanResults(ctx, reason, cfg, existingIPs, candidates, localLoadOK, checks, results, allowUAC, notify)
}

func (s *Service) beginScan(reason string) config.Config {
	msg := "Запущено сканирование IP"
	if reason == "watchdog" {
		msg = "Запущена автоматическая проверка IP"
	}
	s.mu.Lock()
	cfg := s.cfg
	s.scanning = true
	s.snap.State = StateScanning
	s.snap.StatusText = "Поиск рабочего IP..."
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
		s.snap.StatusText = "Мониторинг отключён"
	case s.snap.ManualPaused:
		s.snap.State = StatePaused
		s.snap.StatusText = "На паузе"
	case s.snap.PendingApply != nil:
		s.snap.State = StateNeedsApply
		s.snap.StatusText = "IP ожидает применения"
	default:
		s.snap.State = StateError
		if s.snap.StatusText == "" || s.snap.StatusText == "Поиск рабочего IP..." {
			s.snap.StatusText = "Сканирование прервано"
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
			s.recordEvent(eventWarn, "Не удалось прочитать ips.txt: "+err.Error())
		} else {
			localLoadOK = true
			existing = loaded
			for _, ip := range loaded {
				add(ip)
			}
		}
	}
	st, err := s.d.ReadStatus(s.d.HostsPath, s.d.DataDir)
	if err != nil {
		s.recordEvent(eventWarn, "Не удалось прочитать hosts: "+err.Error())
	} else if st.Active && st.IP != "" {
		add(st.IP)
	}
	if s.d.FetchOnlineIPs != nil {
		online, warnings := s.d.FetchOnlineIPs(ctx, cfg.ListURLs, nil, 0)
		for _, w := range warnings {
			if w != "" {
				s.recordEvent(eventWarn, w)
			}
		}
		for _, ip := range online {
			add(ip)
		}
	}
	return candidates, existing, localLoadOK
}

func (s *Service) finishCancelledOrErr(ctx context.Context, err error, scanned int) ScanSummary {
	msg := err.Error()
	var ev *Event
	s.mu.Lock()
	if ctx.Err() == nil {
		s.snap.State = StateError
		s.snap.StatusText = msg
		e := s.appendEventLocked(eventErr, "Ошибка сканирования: "+msg)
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
		s.notify("Spotify-ipfinder", msg)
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

	s.mu.Lock()
	s.snap.LastResults = cloneResults(entries)
	s.mu.Unlock()

	summary := ScanSummary{Scanned: len(candidates), Working: len(working), Results: results}
	if len(working) == 0 {
		summary.Message = s.finishFailedScan(reason, cfg, "Рабочие IP не найдены", notify).Message
		return summary
	}

	best := working[0]
	summary.BestIP = best.IP
	summary.BestPassed = best.PassedCount
	summary.BestTotal = best.TotalDomains
	summary.BestPing = best.Latency

	if reason == "watchdog" && !cfg.Watchdog.AutoApplyHosts {
		s.storePending(best, now, notify, "Найден рабочий IP (автоприменение выключено)")
		summary.Pending = true
		summary.Message = fmt.Sprintf("Найден IP %s (%d/%d) — ожидает применения", best.IP, best.PassedCount, best.TotalDomains)
		return summary
	}

	applied := s.applyIP(ctx, best, cfg, allowUAC, notify)
	summary.HostsChanged = applied.HostsChanged
	summary.Applied = applied.Applied
	summary.Pending = applied.Pending
	summary.NeedsAdmin = applied.NeedsAdmin
	summary.Message = applied.Message
	return summary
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
		s.recordEvent(eventWarn, "Не удалось записать results.txt: "+err.Error())
	}
	if err := s.d.SaveResultsJSON(s.resultsJSONPath(), storage.ResultsSnapshot{
		Timestamp:    now,
		TotalDomains: totalDomains,
		MinPass:      cfg.MinPassedDomains,
		Results:      entries,
	}); err != nil {
		s.recordEvent(eventWarn, "Не удалось сохранить results.json: "+err.Error())
	}
	if len(workingIPs) == 0 {
		return
	}
	if !localLoadOK {
		s.recordEvent(eventWarn, "ips.txt не обновлён: не удалось прочитать текущий список")
		return
	}
	if err := s.d.SaveIPs(s.ipsPath(), existing, workingIPs, cfg.PruneDead); err != nil {
		s.recordEvent(eventWarn, "Не удалось сохранить ips.txt: "+err.Error())
	}
}

func newPendingApply(best probe.IPResult, now time.Time) *PendingApply {
	return &PendingApply{
		IP:            best.IP,
		PassedDomains: slices.Clone(best.PassedDomains),
		PassedCount:   best.PassedCount,
		TotalDomains:  best.TotalDomains,
		Latency:       best.Latency,
		FoundAt:       now,
	}
}

func (s *Service) storePending(best probe.IPResult, now time.Time, notify bool, text string) {
	pending := newPendingApply(best, now)
	s.mu.Lock()
	s.snap.PendingApply = pending
	s.snap.State = StateNeedsApply
	s.snap.StatusText = text
	s.snap.NextCheckAt = now.Add(time.Duration(s.cfg.Watchdog.IntervalSec) * time.Second)
	ev := s.appendEventLocked(eventWarn, fmt.Sprintf("Ожидает применения: %s (%d/%d)", best.IP, best.PassedCount, best.TotalDomains))
	s.mu.Unlock()
	s.dispatchEvent(ev)
	if notify {
		s.notify("Spotify-ipfinder", fmt.Sprintf("Найден рабочий IP %s (%d/%d). Нажмите «Применить».", best.IP, best.PassedCount, best.TotalDomains))
	}
}

func (s *Service) applyIP(ctx context.Context, best probe.IPResult, cfg config.Config, allowUAC, notify bool) ScanSummary {
	managed := domains.AllManagedHosts(cfg.ExtraCDN)
	isAdmin := s.d.IsAdmin()
	var (
		changed bool
		err     error
	)
	if isAdmin {
		changed, err = s.d.UpdateHosts(s.d.HostsPath, s.d.DataDir, best.IP, best.PassedDomains, managed, cfg.KeepBackups, false)
	} else if allowUAC && s.d.ElevatedApply != nil {
		changed, err = s.d.ElevatedApply(ctx, best.IP, best.PassedDomains, managed)
	} else {
		s.storePending(best, s.d.Now(), notify, "Требуются права администратора для применения IP")
		return ScanSummary{BestIP: best.IP, Pending: true, NeedsAdmin: true, Message: "Ожидает подтверждения администратора"}
	}

	if err != nil {
		return s.handleApplyError(best, err, notify)
	}
	return s.finishApplySuccess(ctx, best, cfg, isAdmin, changed, notify)
}

func (s *Service) handleApplyError(best probe.IPResult, err error, notify bool) ScanSummary {
	if errors.Is(err, elevate.ErrUACCancelled) {
		s.storePending(best, s.d.Now(), notify, "UAC отменён — IP ожидает применения")
		return ScanSummary{BestIP: best.IP, Pending: true, NeedsAdmin: true, Message: "Запрос прав администратора отменён"}
	}
	now := s.d.Now()
	msg := "Ошибка обновления hosts: " + err.Error()
	pending := newPendingApply(best, now)
	s.mu.Lock()
	s.snap.PendingApply = pending
	s.snap.State = StateError
	s.snap.StatusText = msg
	s.snap.NextCheckAt = now.Add(time.Duration(s.cfg.Watchdog.IntervalSec) * time.Second)
	ev := s.appendEventLocked(eventErr, msg)
	s.mu.Unlock()
	s.dispatchEvent(ev)
	s.notify("Spotify-ipfinder", msg)
	return ScanSummary{BestIP: best.IP, Pending: true, NeedsAdmin: !s.d.IsAdmin(), Message: msg}
}

func (s *Service) finishApplySuccess(ctx context.Context, best probe.IPResult, cfg config.Config, isAdmin, changed, notify bool) ScanSummary {
	if changed && isAdmin {
		s.flushDNSIfEnabled(ctx, cfg)
	}
	s.refreshHostsStatus()

	now := s.d.Now()
	msg := fmt.Sprintf("Применён IP %s (%d/%d)", best.IP, best.PassedCount, best.TotalDomains)
	if !changed {
		msg = fmt.Sprintf("IP %s уже активен в hosts (%d/%d)", best.IP, best.PassedCount, best.TotalDomains)
	}

	s.mu.Lock()
	if changed {
		s.lastSwitchOK = now
	}
	s.snap.PendingApply = nil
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
	if notify {
		s.notify("Spotify-ipfinder", msg)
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
		s.recordEvent(eventWarn, "Не удалось перезапустить Spotify: "+err.Error())
		return
	}
	s.recordEvent(eventInfo, "Spotify перезапущен")
}

// ApplyPending applies the currently stored PendingApply IP, prompting for UAC
// when non-admin and ElevatedApply is configured.
func (s *Service) ApplyPending(ctx context.Context) (bool, string) {
	if !s.scanMu.TryLock() {
		return false, "Операция уже выполняется"
	}
	defer s.scanMu.Unlock()

	s.mu.Lock()
	pending := s.snap.PendingApply
	cfg := s.cfg
	if pending == nil {
		s.mu.Unlock()
		return false, "Нет отложенного IP для применения"
	}
	s.scanning = true
	best := probe.IPResult{
		IP:            pending.IP,
		PassedDomains: slices.Clone(pending.PassedDomains),
		PassedCount:   pending.PassedCount,
		TotalDomains:  pending.TotalDomains,
		Latency:       pending.Latency,
	}
	s.mu.Unlock()
	defer s.endScan()

	res := s.applyIP(ctx, best, cfg, true, false)
	s.wake()
	return res.Applied, res.Message
}

// ApplySpecificIP verifies ip with CheckSingleIP and applies it using the same
// admin, UAC, and pending-apply rules as FullScanAndApply.
func (s *Service) ApplySpecificIP(ctx context.Context, ip string, allowUAC bool) ScanSummary {
	if !s.scanMu.TryLock() {
		return ScanSummary{Busy: true, Message: "Операция уже выполняется"}
	}
	defer s.scanMu.Unlock()

	s.mu.Lock()
	cfg := s.cfg
	s.scanning = true
	s.mu.Unlock()
	defer s.endScan()

	res, err := s.d.Prober.CheckSingleIP(ctx, ip, domains.DefaultDomains(cfg.ExtraCDN))
	if err != nil {
		msg := "Ошибка проверки IP: " + err.Error()
		s.mu.Lock()
		s.snap.State = StateError
		s.snap.StatusText = msg
		ev := s.appendEventLocked(eventErr, msg)
		s.mu.Unlock()
		s.dispatchEvent(ev)
		s.notify("Spotify-ipfinder", msg)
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
		msg := fmt.Sprintf("IP %s прошёл только %d/%d доменов (минимум %d)", res.IP, res.PassedCount, res.TotalDomains, cfg.MinPassedDomains)
		s.recordEvent(eventWarn, msg)
		summary.Message = msg
		return summary
	}
	summary.Working = 1
	applied := s.applyIP(ctx, res, cfg, allowUAC, false)
	summary.HostsChanged = applied.HostsChanged
	summary.Applied = applied.Applied
	summary.Pending = applied.Pending
	summary.NeedsAdmin = applied.NeedsAdmin
	summary.Message = applied.Message
	s.wake()
	return summary
}
