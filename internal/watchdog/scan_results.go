package watchdog

import (
	"slices"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
)

var coverFallbackDomains = []string{"misc.scdn.co", "i.scdn.co"}

func selectCoverOverrides(working []probe.IPResult) (map[string]string, string) {
	if len(working) < 2 {
		return nil, ""
	}
	var overrides map[string]string
	for _, dom := range coverFallbackDomains {
		if hasDomainFold(working[0].PassedDomains, dom) {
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

func hasDomainFold(domainsList []string, domain string) bool {
	for _, d := range domainsList {
		if strings.EqualFold(d, domain) {
			return true
		}
	}
	return false
}

func findFallbackIPForDomain(candidates []probe.IPResult, domain string) string {
	for _, r := range candidates {
		if hasDomainFold(r.PassedDomains, domain) {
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

func (s *Service) persistScanOutputs(now time.Time, elapsed time.Duration, cfg config.Config, existing, workingIPs []string, localLoadOK bool, entries []storage.ResultEntry, totalDomains int) {
	if s.d.DataDir == "" {
		return
	}
	if elapsed < 0 {
		elapsed = 0
	}
	if err := s.d.WriteResults(s.resultsPath(), now, entries, totalDomains, cfg.MinPassedDomains); err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_results_txt_err", err.Error()))
	}
	if err := s.d.SaveResultsJSON(s.resultsJSONPath(), storage.ResultsSnapshot{
		Timestamp:    now,
		ElapsedSec:   elapsed.Seconds(),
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
