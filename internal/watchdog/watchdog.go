package watchdog

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

// Watchdog runs periodic lightweight health checks against Service and triggers
// full scans when connectivity fails past the configured threshold.
type Watchdog struct {
	svc    *Service
	clock  func() time.Time
	wakeCh chan struct{}

	mu      sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
	running bool
}

// NewWatchdog creates a Watchdog bound to svc and registers its Wake hook.
func NewWatchdog(svc *Service, clock func() time.Time) *Watchdog {
	if clock == nil {
		clock = svc.d.Now
	}
	w := &Watchdog{
		svc:    svc,
		clock:  clock,
		wakeCh: make(chan struct{}, 1),
	}
	svc.SetWakeFunc(w.Wake)
	return w
}

// Wake interrupts the Watchdog sleep so config or pause toggles take effect immediately.
func (w *Watchdog) Wake() {
	select {
	case w.wakeCh <- struct{}{}:
	default:
	}
}

// Start launches the background monitoring loop. Calling Start while already
// running is a no-op.
func (w *Watchdog) Start(ctx context.Context) {
	w.mu.Lock()
	if w.running {
		w.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	w.cancel = cancel
	w.done = done
	w.running = true
	w.mu.Unlock()

	go func() {
		defer close(done)
		defer cancel()
		defer func() {
			w.mu.Lock()
			w.running = false
			w.mu.Unlock()
		}()
		defer func() {
			if r := recover(); r != nil {
				w.svc.recordEvent(eventErr, i18n.Tf("watchdog.event_panic", r))
				w.svc.emitUpdate()
			}
		}()
		w.loop(runCtx)
	}()
}

// Stop cancels the monitoring loop and waits for it to exit.
func (w *Watchdog) Stop() {
	w.mu.Lock()
	cancel := w.cancel
	done := w.done
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (w *Watchdog) loop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		wait := w.nextWait()
		if wait < 0 {
			select {
			case <-ctx.Done():
				return
			case <-w.wakeCh:
			}
			continue
		}
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-w.wakeCh:
				timer.Stop()
				continue
			case <-timer.C:
			}
		}
		w.Tick(ctx)
	}
}

func (w *Watchdog) nextWait() time.Duration {
	now := w.clock()
	w.svc.mu.Lock()
	defer w.svc.mu.Unlock()
	if !w.svc.cfg.Watchdog.Enabled || w.svc.snap.ManualPaused || w.svc.scanning {
		return -1
	}
	if w.svc.snap.NextCheckAt.IsZero() {
		return 0
	}
	d := w.svc.snap.NextCheckAt.Sub(now)
	if d <= 0 {
		return 0
	}
	return d
}

// Tick executes a single watchdog evaluation step honoring enabled, pause,
// scanning, nextCheckAt, offline guard, fail threshold, and cooldown policies.
func (w *Watchdog) Tick(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	now := w.clock()
	if !w.shouldRun(now) {
		return
	}

	ok, ip, latency := w.svc.RunLightCheck(ctx)
	if ctx.Err() != nil {
		return
	}
	if ok {
		w.handlePass(ctx, w.clock(), ip, latency)
		return
	}

	online := w.svc.d.Prober.InternetAvailable(ctx, domains.InternetProbeURLs())
	if ctx.Err() != nil {
		return
	}
	if !online {
		w.handleOffline(ctx, w.clock())
		return
	}
	w.handleFailure(ctx, w.clock())
}

func (w *Watchdog) activeLocked(ctx context.Context) bool {
	return w.svc.cfg.Watchdog.Enabled && !w.svc.snap.ManualPaused && !w.svc.scanning && ctx.Err() == nil
}

func (w *Watchdog) shouldRun(now time.Time) bool {
	w.svc.mu.Lock()
	defer w.svc.mu.Unlock()
	if !w.svc.cfg.Watchdog.Enabled || w.svc.snap.ManualPaused || w.svc.scanning {
		return false
	}
	return w.svc.snap.NextCheckAt.IsZero() || !now.Before(w.svc.snap.NextCheckAt)
}

func (w *Watchdog) checkClearPending(ctx context.Context, ip string) ([]string, map[string]string, bool) {
	if ip == "" || (w.svc.d.HostsAlreadyMatches == nil && w.svc.d.HostsAlreadyMatchesDomainIPs == nil) {
		return nil, nil, false
	}
	w.svc.mu.Lock()
	pending := w.svc.snap.PendingApply
	if !w.activeLocked(ctx) || pending == nil || pending.IP != ip {
		w.svc.mu.Unlock()
		return nil, nil, false
	}
	pendingDomains := slices.Clone(pending.PassedDomains)
	pendingOverrides := maps.Clone(pending.DomainOverrides)
	extraCDN := w.svc.cfg.ExtraCDN
	w.svc.mu.Unlock()

	if !w.svc.hostsMatches(ip, pendingDomains, pendingOverrides, domains.AllManagedHosts(extraCDN)) {
		return nil, nil, false
	}
	return pendingDomains, pendingOverrides, true
}

func (w *Watchdog) handlePass(ctx context.Context, now time.Time, ip string, latency time.Duration) {
	pendingDomains, pendingOverrides, clearPending := w.checkClearPending(ctx, ip)

	var ev *Event
	w.svc.mu.Lock()
	if !w.activeLocked(ctx) {
		w.svc.mu.Unlock()
		return
	}
	if clearPending && w.svc.snap.PendingApply != nil &&
		w.svc.snap.PendingApply.IP == ip &&
		slices.Equal(w.svc.snap.PendingApply.PassedDomains, pendingDomains) &&
		maps.Equal(w.svc.snap.PendingApply.DomainOverrides, pendingOverrides) {
		w.svc.snap.PendingApply = nil
	}
	prev := w.svc.snap.State
	w.svc.snap.Failures = 0
	w.svc.snap.State = StateOK
	target := ip
	if target == "" {
		target = "DNS"
	}
	w.svc.snap.StatusText = i18n.Tf("watchdog.status_ok", target, durationToPingMs(latency))
	w.svc.snap.NextCheckAt = now.Add(time.Duration(w.svc.cfg.Watchdog.IntervalSec) * time.Second)
	if prev != StateOK {
		e := w.svc.appendEventLocked(eventOK, i18n.Tf("watchdog.event_recovered", target))
		ev = &e
	}
	w.svc.mu.Unlock()
	if ev != nil {
		w.svc.dispatchEvent(*ev)
	}
	w.svc.emitUpdate()
}

func (w *Watchdog) handleOffline(ctx context.Context, now time.Time) {
	var ev *Event
	w.svc.mu.Lock()
	if !w.activeLocked(ctx) {
		w.svc.mu.Unlock()
		return
	}
	prev := w.svc.snap.State
	w.svc.snap.Failures = 0
	w.svc.snap.State = StateOffline
	w.svc.snap.StatusText = i18n.T("watchdog.status_offline")
	w.svc.snap.NextCheckAt = now.Add(time.Duration(w.svc.cfg.Watchdog.OfflineRetrySec) * time.Second)
	if prev != StateOffline {
		e := w.svc.appendEventLocked(eventWarn, i18n.T("watchdog.event_offline"))
		ev = &e
	}
	w.svc.mu.Unlock()
	if ev != nil {
		w.svc.dispatchEvent(*ev)
	}
	w.svc.emitUpdate()
}

func (w *Watchdog) handleFailure(ctx context.Context, now time.Time) {
	w.svc.mu.Lock()
	if !w.activeLocked(ctx) {
		w.svc.mu.Unlock()
		return
	}
	cfg := w.svc.cfg
	threshold := max(1, cfg.Watchdog.FailThreshold)
	if w.svc.snap.Failures < threshold {
		w.svc.snap.Failures++
	}
	failures := w.svc.snap.Failures
	if failures < threshold {
		w.svc.snap.State = StateSuspect
		w.svc.snap.StatusText = i18n.Tf("watchdog.status_suspect", failures, threshold)
		w.svc.snap.NextCheckAt = now.Add(time.Duration(cfg.Watchdog.RetryOnFailSec) * time.Second)
		ev := w.svc.appendEventLocked(eventWarn, w.svc.snap.StatusText)
		w.svc.mu.Unlock()
		w.svc.dispatchEvent(ev)
		w.svc.emitUpdate()
		return
	}
	if ev, inCD := w.enterCooldownLocked(now, cfg); inCD {
		w.svc.mu.Unlock()
		if ev != nil {
			w.svc.dispatchEvent(*ev)
		}
		w.svc.emitUpdate()
		return
	}
	w.svc.mu.Unlock()

	summary := w.svc.FullScanAndApply(ctx, "watchdog", cfg.Watchdog.AutoPromptUAC, true)
	w.schedulePostScan(ctx, w.clock(), cfg, summary)
}

func failedScanCooldownDur(cfg config.Config) time.Duration {
	sec := max(cfg.Watchdog.FailedScanCooldownSec, cfg.Watchdog.RetryOnFailSec)
	if sec < 1 {
		sec = 1
	}
	return time.Duration(sec) * time.Second
}

func (w *Watchdog) schedulePostScan(ctx context.Context, now time.Time, cfg config.Config, summary ScanSummary) {
	if ctx.Err() != nil {
		return
	}
	w.svc.mu.Lock()
	if !w.activeLocked(ctx) {
		w.svc.mu.Unlock()
		return
	}
	if w.svc.snap.NextCheckAt.IsZero() || !w.svc.snap.NextCheckAt.After(now) {
		switch {
		case summary.Busy:
			w.svc.snap.NextCheckAt = now.Add(time.Duration(max(1, cfg.Watchdog.RetryOnFailSec)) * time.Second)
		case summary.Applied || summary.Pending:
			w.svc.snap.NextCheckAt = now.Add(time.Duration(max(1, cfg.Watchdog.IntervalSec)) * time.Second)
		default:
			w.svc.snap.NextCheckAt = now.Add(failedScanCooldownDur(cfg))
		}
	}
	w.svc.mu.Unlock()
	w.svc.emitUpdate()
}

func (w *Watchdog) enterCooldownLocked(now time.Time, cfg config.Config) (*Event, bool) {
	if cd := time.Duration(cfg.Watchdog.CooldownSec) * time.Second; cd > 0 && !w.svc.lastSwitchOK.IsZero() {
		if until := w.svc.lastSwitchOK.Add(cd); now.Before(until) {
			return w.setCooldownLocked(until, i18n.T("watchdog.status_cooldown_switch")), true
		}
	}
	if cd := time.Duration(cfg.Watchdog.FailedScanCooldownSec) * time.Second; cd > 0 && !w.svc.lastFailedScan.IsZero() {
		if until := w.svc.lastFailedScan.Add(cd); now.Before(until) {
			return w.setCooldownLocked(until, i18n.T("watchdog.status_cooldown_fail")), true
		}
	}
	return nil, false
}

func (w *Watchdog) setCooldownLocked(until time.Time, msg string) *Event {
	prev := w.svc.snap.State
	w.svc.snap.State = StateCooldown
	w.svc.snap.StatusText = msg
	w.svc.snap.NextCheckAt = until
	if prev != StateCooldown {
		ev := w.svc.appendEventLocked(eventInfo, msg)
		return &ev
	}
	return nil
}
