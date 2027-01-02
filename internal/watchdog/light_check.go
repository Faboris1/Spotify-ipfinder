package watchdog

import (
	"context"
	"maps"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

type lightCheckOverrideProber interface {
	LightCheckWithOverrides(ctx context.Context, ip string, checks []domains.DomainCheck, overrides map[string]string) (bool, time.Duration)
}

// RunLightCheck probes the lightweight Spotify domain set (including misc.scdn.co
// and geo-block checks) against the active hosts IP (or system DNS if none).
func (s *Service) RunLightCheck(ctx context.Context) (bool, string, time.Duration) {
	return s.runLightCheck(ctx, true)
}

func (s *Service) runLightCheck(ctx context.Context, emit bool) (bool, string, time.Duration) {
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
		s.recordPingSample(durationToPingMs(latency))
	}
	if emit {
		s.emitUpdate()
	}
	return ok, ip, latency
}

func (s *Service) recordPingSample(ms int) {
	s.mu.Lock()
	s.snap.LastPingMs = ms
	if len(s.snap.PingHistory) < maxPingHistory {
		s.snap.PingHistory = append(s.snap.PingHistory, ms)
	} else {
		copy(s.snap.PingHistory, s.snap.PingHistory[1:])
		s.snap.PingHistory[len(s.snap.PingHistory)-1] = ms
	}
	s.mu.Unlock()
}

// RunManualLightCheck performs a lightweight check and records a concise Activity event.
func (s *Service) RunManualLightCheck(ctx context.Context) (bool, string, time.Duration) {
	ok, ip, latency := s.runLightCheck(ctx, false)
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
