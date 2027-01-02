package watchdog

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
)

type pingProber interface {
	MeasurePings(ctx context.Context, ips []string) map[string]time.Duration
}

// RefreshWorkingPings re-measures TCP connect RTT for cached working IPs and
// re-sorts LastResults without blocking full scans or altering hosts.
func (s *Service) RefreshWorkingPings(ctx context.Context, minAge time.Duration) bool {
	if ctx.Err() != nil || !s.pingMu.TryLock() {
		return false
	}
	defer s.pingMu.Unlock()

	ips, gen, concurrency, ok := s.preparePingRefresh(minAge)
	if !ok {
		return false
	}

	pings := s.measureWorkingPings(ctx, ips, concurrency)
	if ctx.Err() != nil {
		return false
	}

	if !s.applyPingResults(gen, pings) {
		return false
	}
	s.emitUpdate()
	return true
}

func (s *Service) preparePingRefresh(minAge time.Duration) ([]string, uint64, int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scanning {
		return nil, 0, 0, false
	}
	if minAge > 0 && !s.lastPingRefreshAt.IsZero() && s.d.Now().Sub(s.lastPingRefreshAt) < minAge {
		return nil, 0, 0, false
	}
	seen := make(map[string]struct{}, len(s.snap.LastResults))
	var ips []string
	for _, entry := range s.snap.LastResults {
		if !entry.Working || entry.IP == "" {
			continue
		}
		if _, dup := seen[entry.IP]; dup {
			continue
		}
		seen[entry.IP] = struct{}{}
		ips = append(ips, entry.IP)
	}
	if len(ips) == 0 {
		return nil, 0, 0, false
	}
	return ips, s.scanGen, max(1, s.cfg.Concurrency), true
}

func openSpotifyLightCheck() []domains.DomainCheck {
	light := domains.LightCheckDomains()
	for _, c := range light {
		if c.Host == "open.spotify.com" {
			return []domains.DomainCheck{c}
		}
	}
	if len(light) > 0 {
		return light[:1]
	}
	return nil
}

func (s *Service) measureWorkingPings(ctx context.Context, ips []string, concurrency int) map[string]time.Duration {
	if pp, ok := s.d.Prober.(pingProber); ok {
		return pp.MeasurePings(ctx, ips)
	}
	checks := openSpotifyLightCheck()
	jobs := make(chan int, len(ips))
	for i := range ips {
		jobs <- i
	}
	close(jobs)
	rtts := make([]time.Duration, len(ips))
	var wg sync.WaitGroup
	for range min(concurrency, len(ips)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				if ok, d := s.d.Prober.LightCheck(ctx, ips[idx], checks); ok && d > 0 {
					rtts[idx] = d
				}
			}
		}()
	}
	wg.Wait()
	out := make(map[string]time.Duration, len(ips))
	for i, d := range rtts {
		if d > 0 {
			out[ips[i]] = d
		}
	}
	return out
}

func (s *Service) applyPingResults(gen uint64, pings map[string]time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scanning || s.scanGen != gen {
		return false
	}
	for i := range s.snap.LastResults {
		e := &s.snap.LastResults[i]
		if !e.Working {
			continue
		}
		if d, ok := pings[e.IP]; ok && d > 0 {
			e.Latency = d
			e.LatencyFailed = false
		} else {
			e.Latency = 0
			e.LatencyFailed = true
		}
	}
	sortResultEntries(s.snap.LastResults)
	s.lastPingRefreshAt = s.d.Now()
	return true
}

func sortResultEntries(entries []storage.ResultEntry) {
	slices.SortFunc(entries, func(a, b storage.ResultEntry) int {
		if a.Working != b.Working {
			if a.Working {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(b.PassedCount, a.PassedCount); c != 0 {
			return c
		}
		if a.LatencyFailed != b.LatencyFailed {
			if a.LatencyFailed {
				return 1
			}
			return -1
		}
		if c := cmp.Compare(a.Latency, b.Latency); c != 0 {
			return c
		}
		return cmp.Compare(a.IP, b.IP)
	})
}
