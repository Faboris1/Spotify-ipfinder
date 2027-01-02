package sources

import (
	"fmt"
	"sync"
	"time"
)

var (
	smartDNSBackoff = []time.Duration{
		5 * time.Minute,
		15 * time.Minute,
		30 * time.Minute,
		60 * time.Minute,
	}
	smartDNSNow = time.Now

	smartBreakerMu sync.Mutex
	smartBreakers  = make(map[string]smartEndpointState)
)

type smartEndpointState struct {
	failures     int
	epoch        uint64
	openUntil    time.Time
	lastCooldown time.Duration
}

func isSmartEndpointOpen(endpoint string, now time.Time) bool {
	_, open := snapshotSmartEndpoint(endpoint, now)
	return open
}

func snapshotSmartEndpoint(endpoint string, now time.Time) (uint64, bool) {
	smartBreakerMu.Lock()
	st := smartBreakers[endpoint]
	smartBreakerMu.Unlock()
	return st.epoch, !st.openUntil.IsZero() && now.Before(st.openUntil)
}

func recordSmartEndpointSuccess(endpoint string) {
	smartBreakerMu.Lock()
	st := smartBreakers[endpoint]
	st.failures = 0
	st.openUntil = time.Time{}
	st.lastCooldown = 0
	st.epoch++
	smartBreakers[endpoint] = st
	smartBreakerMu.Unlock()
}

func recordSmartEndpointFailure(endpoint string, expectedEpoch uint64, now time.Time) time.Duration {
	smartBreakerMu.Lock()
	defer smartBreakerMu.Unlock()
	st := smartBreakers[endpoint]
	if st.epoch != expectedEpoch {
		if st.lastCooldown > 0 {
			return st.lastCooldown
		}
		return max(st.openUntil.Sub(now), 0)
	}
	idx := min(st.failures, len(smartDNSBackoff)-1)
	cooldown := smartDNSBackoff[idx]
	st.failures = min(st.failures+1, len(smartDNSBackoff))
	st.openUntil = now.Add(cooldown)
	st.lastCooldown = cooldown
	st.epoch++
	smartBreakers[endpoint] = st
	return cooldown
}

func formatCooldown(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return d.String()
}
