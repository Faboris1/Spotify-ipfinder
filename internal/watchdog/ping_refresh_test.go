package watchdog

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
)

type pingCapableProber struct {
	fakeProber
	mu         sync.Mutex
	measureFn  func(ctx context.Context, ips []string) map[string]time.Duration
	measureIPs []string
	measureCnt int
}

func (p *pingCapableProber) MeasurePings(ctx context.Context, ips []string) map[string]time.Duration {
	p.mu.Lock()
	p.measureCnt++
	p.measureIPs = slices.Clone(ips)
	fn := p.measureFn
	p.mu.Unlock()
	if fn != nil {
		return fn(ctx, ips)
	}
	return nil
}

type fallbackPingProber struct {
	fakeProber
	mu      sync.Mutex
	pings   map[string]time.Duration
	calls   int
	domains []domains.DomainCheck
}

func (f *fallbackPingProber) LightCheck(_ context.Context, ip string, checks []domains.DomainCheck) (bool, time.Duration) {
	f.mu.Lock()
	f.calls++
	f.domains = slices.Clone(checks)
	d, ok := f.pings[ip]
	f.mu.Unlock()
	if !ok {
		return false, 0
	}
	return true, d
}

func TestFullScanOnlyDiscoversWithoutApplying(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	h := newHarness(t, nil)
	i18n.Set(i18n.LangEN)
	h.hostsStatus = hosts.Status{Active: false}
	h.svc.mu.Lock()
	h.svc.snap.ActiveIP = ""
	h.svc.snap.StatusText = ""
	h.svc.mu.Unlock()
	h.onlineIPs = []string{"198.51.100.1", "198.51.100.2"}
	h.prober.stage1Alive = []string{"198.51.100.1", "198.51.100.2"}
	h.prober.fullResults = []probe.IPResult{
		{IP: "198.51.100.1", PassedCount: 10, TotalDomains: 12, Latency: 25 * time.Millisecond, PassedDomains: []string{"open.spotify.com"}},
		{IP: "198.51.100.2", PassedCount: 9, TotalDomains: 12, Latency: 40 * time.Millisecond, PassedDomains: []string{"open.spotify.com"}},
	}

	var events []Event
	h.svc.d.OnEvent = func(ev Event) { events = append(events, ev) }

	sum := h.svc.FullScanOnly(context.Background(), "tray-servers")
	if sum.Busy || sum.Applied || sum.Pending || sum.HostsChanged {
		t.Fatalf("FullScanOnly must not apply/pending/change hosts: %+v", sum)
	}
	if sum.Scanned != 2 || sum.Working != 2 || sum.BestIP != "198.51.100.1" || sum.BestPassed != 10 || sum.BestTotal != 12 || sum.BestPing != 25*time.Millisecond {
		t.Fatalf("unexpected summary: %+v", sum)
	}
	wantMsg := i18n.Tf("watchdog.event_discover_done", 2, "198.51.100.1", 25)
	if sum.Message != wantMsg {
		t.Fatalf("Message = %q, want %q", sum.Message, wantMsg)
	}
	if h.updateCalls != 0 || h.elevApplyCalls != 0 || h.restartCalls != 0 {
		t.Fatalf("side effects forbidden: update=%d elev=%d restart=%d", h.updateCalls, h.elevApplyCalls, h.restartCalls)
	}
	if h.writeResCalls != 1 || h.saveJSONCalls != 1 || h.savedIPsCalls != 1 {
		t.Fatalf("expected persisted outputs: txt=%d json=%d ips=%d", h.writeResCalls, h.saveJSONCalls, h.savedIPsCalls)
	}
	snap := h.svc.Snapshot()
	if snap.State != StateStarting || snap.StatusText != wantMsg || snap.PendingApply != nil {
		t.Fatalf("unexpected post-scan snapshot: state=%s status=%q pending=%v", snap.State, snap.StatusText, snap.PendingApply)
	}
	if len(snap.LastResults) != 2 || snap.LastResults[0].IP != "198.51.100.1" {
		t.Fatalf("unexpected LastResults: %+v", snap.LastResults)
	}
	if h.svc.scanGen != 1 || !h.svc.lastPingRefreshAt.Equal(h.clock.Now()) {
		t.Fatalf("expected scanGen=1 and lastPingRefreshAt stamped, got gen=%d at=%v", h.svc.scanGen, h.svc.lastPingRefreshAt)
	}
	if len(events) == 0 || events[len(events)-1].Message != wantMsg || events[len(events)-1].Level != eventOK {
		t.Fatalf("expected final eventOK discover_done, got %+v", events)
	}
}

func TestFullScanOnlyRestoresPreScanState(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	cases := []struct {
		name       string
		preState   State
		preStatus  string
		activeIP   string
		wantState  State
		wantStatus string
	}{
		{"paused preserved", StatePaused, "paused by user", "", StatePaused, "paused by user"},
		{"needs apply preserved", StateNeedsApply, "pending IP", "", StateNeedsApply, "pending IP"},
		{"cooldown preserved", StateCooldown, "cooling down", "", StateCooldown, "cooling down"},
		{"active ok preserves non-scanning status", StateOK, "Working (198.51.100.9, 12 ms)", "198.51.100.9", StateOK, "Working (198.51.100.9, 12 ms)"},
		{"active ok replaces scanning status", StateScanning, i18n.For(i18n.LangEN, "watchdog.status_scanning"), "198.51.100.9", StateOK, "Found 1 working IPs (best: 198.51.100.1, 20 ms)"},
		{"no active ip becomes starting", StateError, "old err", "", StateStarting, "Found 1 working IPs (best: 198.51.100.1, 20 ms)"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			i18n.Set(i18n.LangEN)
			h.onlineIPs = []string{"198.51.100.1"}
			h.prober.stage1Alive = []string{"198.51.100.1"}
			h.prober.fullResults = []probe.IPResult{
				{IP: "198.51.100.1", PassedCount: 10, TotalDomains: 12, Latency: 20 * time.Millisecond},
			}
			h.svc.mu.Lock()
			h.svc.snap.State = tc.preState
			h.svc.snap.StatusText = tc.preStatus
			h.svc.snap.ActiveIP = tc.activeIP
			h.svc.mu.Unlock()

			h.svc.FullScanOnly(context.Background(), "tray-servers")
			snap := h.svc.Snapshot()
			if snap.State != tc.wantState || snap.StatusText != tc.wantStatus {
				t.Fatalf("got state=%s status=%q; want state=%s status=%q", snap.State, snap.StatusText, tc.wantState, tc.wantStatus)
			}
		})
	}
}

func TestFullScanOnlyEdgeCases(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	t.Run("busy scan returns Busy", func(t *testing.T) {
		h := newHarness(t, nil)
		i18n.Set(i18n.LangEN)
		h.svc.scanMu.Lock()
		defer h.svc.scanMu.Unlock()
		sum := h.svc.FullScanOnly(context.Background(), "tray-servers")
		if !sum.Busy || sum.Message != i18n.T("watchdog.msg_busy_scan") {
			t.Fatalf("got %+v", sum)
		}
	})

	t.Run("no candidates fails cleanly", func(t *testing.T) {
		h := newHarness(t, nil)
		i18n.Set(i18n.LangEN)
		h.hostsStatus = hosts.Status{Active: false}
		sum := h.svc.FullScanOnly(context.Background(), "tray-servers")
		if sum.Message != i18n.T("watchdog.msg_no_candidates") || h.svc.Snapshot().State != StateError {
			t.Fatalf("sum=%+v state=%s", sum, h.svc.Snapshot().State)
		}
	})

	t.Run("no alive fails cleanly", func(t *testing.T) {
		h := newHarness(t, nil)
		i18n.Set(i18n.LangEN)
		h.onlineIPs = []string{"198.51.100.1"}
		sum := h.svc.FullScanOnly(context.Background(), "tray-servers")
		if sum.Message != i18n.T("watchdog.msg_no_alive") || h.svc.Snapshot().State != StateError {
			t.Fatalf("sum=%+v state=%s", sum, h.svc.Snapshot().State)
		}
	})

	t.Run("no working fails cleanly without notify", func(t *testing.T) {
		h := newHarness(t, nil)
		i18n.Set(i18n.LangEN)
		var notified bool
		h.svc.d.OnNotify = func(_, _ string) { notified = true }
		h.onlineIPs = []string{"198.51.100.1"}
		h.prober.stage1Alive = []string{"198.51.100.1"}
		h.prober.fullResults = []probe.IPResult{
			{IP: "198.51.100.1", PassedCount: 1, TotalDomains: 12, Latency: 20 * time.Millisecond},
		}
		sum := h.svc.FullScanOnly(context.Background(), "tray-servers")
		if sum.Working != 0 || sum.Message != i18n.T("watchdog.msg_no_working") || notified || h.svc.Snapshot().State != StateError {
			t.Fatalf("sum=%+v notified=%v state=%s", sum, notified, h.svc.Snapshot().State)
		}
	})

	t.Run("stage1 error and cancellation", func(t *testing.T) {
		h := newHarness(t, nil)
		i18n.Set(i18n.LangEN)
		h.onlineIPs = []string{"198.51.100.1"}
		h.prober.stage1Err = errors.New("boom")
		sum := h.svc.FullScanOnly(context.Background(), "tray-servers")
		if sum.Message != "boom" || h.svc.Snapshot().State != StateError {
			t.Fatalf("sum=%+v state=%s", sum, h.svc.Snapshot().State)
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		h2 := newHarness(t, nil)
		i18n.Set(i18n.LangEN)
		h2.onlineIPs = []string{"198.51.100.1"}
		h2.prober.stage1Err = context.Canceled
		sum2 := h2.svc.FullScanOnly(ctx, "tray-servers")
		if sum2.Message != context.Canceled.Error() || h2.svc.Snapshot().State == StateScanning {
			t.Fatalf("sum2=%+v state=%s", sum2, h2.svc.Snapshot().State)
		}
	})

	t.Run("FullScanAndApply also bumps scanGen and lastPingRefreshAt", func(t *testing.T) {
		h := newHarness(t, nil)
		i18n.Set(i18n.LangEN)
		h.onlineIPs = []string{"198.51.100.1"}
		h.prober.stage1Alive = []string{"198.51.100.1"}
		h.prober.fullResults = []probe.IPResult{
			{IP: "198.51.100.1", PassedCount: 10, TotalDomains: 12, Latency: 15 * time.Millisecond},
		}
		h.svc.FullScanAndApply(context.Background(), "tray", true, false)
		if h.svc.scanGen != 1 || !h.svc.lastPingRefreshAt.Equal(h.clock.Now()) {
			t.Fatalf("gen=%d at=%v", h.svc.scanGen, h.svc.lastPingRefreshAt)
		}
	})
}

func TestRefreshWorkingPings(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	seedResults := func(s *Service) {
		s.mu.Lock()
		s.snap.LastResults = []storage.ResultEntry{
			{IP: "198.51.100.1", PassedCount: 10, TotalDomains: 12, Latency: 80 * time.Millisecond, Working: true},
			{IP: "198.51.100.2", PassedCount: 10, TotalDomains: 12, Latency: 50 * time.Millisecond, Working: true},
			{IP: "198.51.100.3", PassedCount: 10, TotalDomains: 12, Latency: 30 * time.Millisecond, Working: true},
			{IP: "203.0.113.9", PassedCount: 2, TotalDomains: 12, Latency: 10 * time.Millisecond, Working: false},
		}
		s.mu.Unlock()
	}

	t.Run("updates pings resorts fastest first and keeps unreachable working at bottom", func(t *testing.T) {
		h := newHarness(t, nil)
		i18n.Set(i18n.LangEN)
		pp := &pingCapableProber{
			measureFn: func(_ context.Context, ips []string) map[string]time.Duration {
				return map[string]time.Duration{
					"198.51.100.1": 12 * time.Millisecond, // becomes fastest
					"198.51.100.2": 45 * time.Millisecond,
					// 198.51.100.3 omitted -> unreachable, LatencyFailed=true, Working stays true
				}
			},
		}
		h.svc.d.Prober = pp
		seedResults(h.svc)
		var updated bool
		h.svc.d.OnUpdate = func(Snapshot) { updated = true }

		if !h.svc.RefreshWorkingPings(context.Background(), 0) {
			t.Fatal("expected RefreshWorkingPings to return true")
		}
		if !updated {
			t.Fatal("expected OnUpdate callback")
		}
		if !slices.Equal(pp.measureIPs, []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"}) {
			t.Fatalf("unexpected probed IPs: %v", pp.measureIPs)
		}
		got := h.svc.Snapshot().LastResults
		if got[0].IP != "198.51.100.1" || got[0].Latency != 12*time.Millisecond || got[0].LatencyFailed {
			t.Fatalf("expected .1 fastest, got %+v", got[0])
		}
		if got[1].IP != "198.51.100.2" || got[1].Latency != 45*time.Millisecond || got[1].LatencyFailed {
			t.Fatalf("expected .2 second, got %+v", got[1])
		}
		if got[2].IP != "198.51.100.3" || !got[2].Working || !got[2].LatencyFailed || got[2].Latency != 0 {
			t.Fatalf("expected .3 working+LatencyFailed at bottom of working, got %+v", got[2])
		}
		if got[3].IP != "203.0.113.9" || got[3].Working {
			t.Fatalf("expected non-working entry last, got %+v", got[3])
		}
		if !h.svc.lastPingRefreshAt.Equal(h.clock.Now()) {
			t.Fatalf("expected lastPingRefreshAt stamped")
		}
	})

	t.Run("minAge debounce skips recent refresh and allows after advance", func(t *testing.T) {
		h := newHarness(t, nil)
		i18n.Set(i18n.LangEN)
		pp := &pingCapableProber{
			measureFn: func(context.Context, []string) map[string]time.Duration {
				return map[string]time.Duration{"198.51.100.1": 10 * time.Millisecond}
			},
		}
		h.svc.d.Prober = pp
		seedResults(h.svc)

		if !h.svc.RefreshWorkingPings(context.Background(), 30*time.Second) {
			t.Fatal("first refresh should run")
		}
		h.clock.Advance(10 * time.Second)
		if h.svc.RefreshWorkingPings(context.Background(), 30*time.Second) {
			t.Fatal("second refresh within minAge should be debounced")
		}
		h.clock.Advance(25 * time.Second)
		if !h.svc.RefreshWorkingPings(context.Background(), 30*time.Second) {
			t.Fatal("third refresh after minAge should run")
		}
		if pp.measureCnt != 2 {
			t.Fatalf("measureCnt = %d, want 2", pp.measureCnt)
		}
	})

	t.Run("discards stale results when scanGen changes mid-probe", func(t *testing.T) {
		h := newHarness(t, nil)
		i18n.Set(i18n.LangEN)
		pp := &pingCapableProber{
			measureFn: func(context.Context, []string) map[string]time.Duration {
				h.svc.mu.Lock()
				h.svc.scanGen++
				h.svc.snap.LastResults = []storage.ResultEntry{
					{IP: "198.51.100.99", PassedCount: 12, TotalDomains: 12, Latency: 9 * time.Millisecond, Working: true},
				}
				h.svc.mu.Unlock()
				return map[string]time.Duration{"198.51.100.1": 5 * time.Millisecond}
			},
		}
		h.svc.d.Prober = pp
		seedResults(h.svc)
		if h.svc.RefreshWorkingPings(context.Background(), 0) {
			t.Fatal("expected stale refresh to return false")
		}
		got := h.svc.Snapshot().LastResults
		if len(got) != 1 || got[0].IP != "198.51.100.99" {
			t.Fatalf("new scan results overwritten: %+v", got)
		}
	})

	t.Run("skips when scanning empty or cancelled", func(t *testing.T) {
		h := newHarness(t, nil)
		i18n.Set(i18n.LangEN)
		pp := &pingCapableProber{}
		h.svc.d.Prober = pp
		if h.svc.RefreshWorkingPings(context.Background(), 0) {
			t.Fatal("expected false when no working IPs")
		}
		seedResults(h.svc)
		h.svc.mu.Lock()
		h.svc.scanning = true
		h.svc.mu.Unlock()
		if h.svc.RefreshWorkingPings(context.Background(), 0) {
			t.Fatal("expected false while scanning")
		}
		h.svc.mu.Lock()
		h.svc.scanning = false
		h.svc.mu.Unlock()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if h.svc.RefreshWorkingPings(ctx, 0) {
			t.Fatal("expected false on canceled ctx")
		}

		// Lock held on pingMu returns false immediately.
		h.svc.pingMu.Lock()
		if h.svc.RefreshWorkingPings(context.Background(), 0) {
			h.svc.pingMu.Unlock()
			t.Fatal("expected false when pingMu busy")
		}
		h.svc.pingMu.Unlock()
	})

	t.Run("fallback prober uses LightCheck with open.spotify.com", func(t *testing.T) {
		h := newHarness(t, nil)
		i18n.Set(i18n.LangEN)
		fb := &fallbackPingProber{
			pings: map[string]time.Duration{
				"198.51.100.1": 70 * time.Millisecond,
				"198.51.100.2": 18 * time.Millisecond,
			},
		}
		h.svc.d.Prober = fb
		seedResults(h.svc)
		if !h.svc.RefreshWorkingPings(context.Background(), 0) {
			t.Fatal("expected fallback refresh to succeed")
		}
		if fb.calls != 3 || len(fb.domains) != 1 || fb.domains[0].Host != "open.spotify.com" {
			t.Fatalf("unexpected fallback calls=%d domains=%+v", fb.calls, fb.domains)
		}
		got := h.svc.Snapshot().LastResults
		if got[0].IP != "198.51.100.2" || got[0].Latency != 18*time.Millisecond {
			t.Fatalf("expected .2 fastest after fallback refresh, got %+v", got[0])
		}
		if got[2].IP != "198.51.100.3" || !got[2].LatencyFailed || !got[2].Working {
			t.Fatalf("expected .3 LatencyFailed=true Working=true, got %+v", got[2])
		}
	})
}
