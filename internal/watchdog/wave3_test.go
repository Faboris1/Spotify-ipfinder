package watchdog

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
)

func TestH02FailedScanCooldownFloorPreventsSpinLoop(t *testing.T) {
	clk := newFakeClock()
	cases := []struct {
		name      string
		failedCD  int
		retryFail int
		wantDur   time.Duration
	}{
		{"both zero floors at 1s", 0, 0, time.Second},
		{"zero failedCD uses RetryOnFailSec", 0, 7, 7 * time.Second},
		{"larger FailedScanCooldownSec wins", 30, 5, 30 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default().Normalize()
			cfg.Watchdog.FailedScanCooldownSec = tc.failedCD
			cfg.Watchdog.RetryOnFailSec = tc.retryFail
			svc := NewService(Deps{
				Config:     cfg,
				DataDir:    t.TempDir(),
				Now:        clk.Now,
				ReadStatus: func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
			})
			sum := svc.finishFailedScan("watchdog", cfg, 4, "no alive", false)
			if sum.Scanned != 4 {
				t.Fatalf("Scanned = %d, want 4", sum.Scanned)
			}
			wantNext := clk.Now().Add(tc.wantDur)
			if got := svc.Snapshot().NextCheckAt; !got.Equal(wantNext) {
				t.Fatalf("finishFailedScan NextCheckAt = %v, want %v", got, wantNext)
			}

			// Also verify schedulePostScan enforces the same floor.
			svc.mu.Lock()
			svc.snap.NextCheckAt = time.Time{}
			svc.mu.Unlock()
			wd := NewWatchdog(svc, clk.Now)
			wd.schedulePostScan(context.Background(), clk.Now(), cfg, ScanSummary{})
			if got := svc.Snapshot().NextCheckAt; !got.Equal(wantNext) {
				t.Fatalf("schedulePostScan NextCheckAt = %v, want %v", got, wantNext)
			}
			if wait := wd.nextWait(); wait != tc.wantDur {
				t.Fatalf("nextWait() = %v, want %v", wait, tc.wantDur)
			}
		})
	}
}

func TestH05FinishApplySuccessPreservesPauseAndUsesLiveConfig(t *testing.T) {
	clk := newFakeClock()
	staleCfg := config.Default().Normalize()
	staleCfg.Watchdog.Enabled = true
	staleCfg.Watchdog.IntervalSec = 60
	staleCfg.Watchdog.AutoRestartSpotify = true

	var restarted atomic.Bool
	svc := NewService(Deps{
		Config:         staleCfg,
		DataDir:        t.TempDir(),
		Now:            clk.Now,
		IsAdmin:        func() bool { return true },
		ReadStatus:     func(string, string) (hosts.Status, error) { return hosts.Status{Active: true, IP: "1.1.1.1"}, nil },
		SpotifyRunning: func() bool { return true },
		RestartSpotify: func(context.Context) error { restarted.Store(true); return nil },
	})

	// Simulate user disabling AutoRestartSpotify and pausing mid-scan.
	svc.mu.Lock()
	svc.cfg.Watchdog.AutoRestartSpotify = false
	svc.cfg.Watchdog.IntervalSec = 180
	svc.snap.ManualPaused = true
	svc.mu.Unlock()

	best := probe.IPResult{IP: "1.1.1.1", PassedCount: 10, TotalDomains: 12, Latency: 23 * time.Millisecond}
	sum := svc.finishApplySuccess(context.Background(), "manual", best, map[string]string{"misc.scdn.co": "2.2.2.2"}, staleCfg, true, true, false)
	if !sum.Applied {
		t.Fatalf("expected Applied=true, got %+v", sum)
	}
	if restarted.Load() {
		t.Fatal("stale AutoRestartSpotify=true must not restart Spotify after live toggle off")
	}
	sn := svc.Snapshot()
	if sn.State != StatePaused || !sn.NextCheckAt.IsZero() {
		t.Fatalf("expected StatePaused with zero NextCheckAt, got state=%s next=%v", sn.State, sn.NextCheckAt)
	}
	if sn.LastPingMs != 23 {
		t.Fatalf("LastPingMs = %d, want 23", sn.LastPingMs)
	}
	if sn.CoverFallbackIP != "2.2.2.2" {
		t.Fatalf("CoverFallbackIP = %q, want 2.2.2.2", sn.CoverFallbackIP)
	}

	// Unpaused uses live IntervalSec (180s), and changed=false does not overwrite CoverFallbackIP.
	svc.mu.Lock()
	svc.snap.ManualPaused = false
	svc.mu.Unlock()
	_ = svc.finishApplySuccess(context.Background(), "manual", best, map[string]string{"misc.scdn.co": "9.9.9.9"}, staleCfg, true, false, false)
	sn = svc.Snapshot()
	if sn.State != StateOK {
		t.Fatalf("expected StateOK, got %s", sn.State)
	}
	if want := clk.Now().Add(180 * time.Second); !sn.NextCheckAt.Equal(want) {
		t.Fatalf("NextCheckAt = %v, want live interval %v", sn.NextCheckAt, want)
	}
	if sn.CoverFallbackIP != "" {
		t.Fatalf("changed=false must not set unapplied CoverFallbackIP, got %q", sn.CoverFallbackIP)
	}
}

func TestM07ApplyIPAndErrorRespectCancelledContext(t *testing.T) {
	var updated atomic.Bool
	svc := NewService(Deps{
		Config:     config.Default().Normalize(),
		DataDir:    t.TempDir(),
		IsAdmin:    func() bool { return true },
		ReadStatus: func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
		UpdateHosts: func(string, string, string, []string, []string, int, bool) (bool, error) {
			updated.Store(true)
			return true, nil
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	best := probe.IPResult{IP: "1.1.1.1", PassedCount: 10, TotalDomains: 12}
	sum := svc.applyIP(ctx, "manual", best, nil, svc.cfg, false, false)
	if updated.Load() || sum.Applied {
		t.Fatalf("cancelled ctx must not call UpdateHosts, updated=%v sum=%+v", updated.Load(), sum)
	}

	svc.mu.Lock()
	svc.snap.State = StateOK
	svc.mu.Unlock()
	_ = svc.handleApplyError(ctx, best, nil, errors.New("write err"), false)
	sn := svc.Snapshot()
	if sn.PendingApply != nil || sn.State != StateOK {
		t.Fatalf("cancelled handleApplyError must not record pending/error, got %+v", sn)
	}
}

func TestM08FinishFailedScanPreservesPauseState(t *testing.T) {
	cfg := config.Default().Normalize()
	svc := NewService(Deps{
		Config:     cfg,
		DataDir:    t.TempDir(),
		ReadStatus: func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
	})
	svc.mu.Lock()
	svc.snap.ManualPaused = true
	svc.snap.NextCheckAt = time.Time{}
	svc.mu.Unlock()

	sum := svc.finishFailedScan("watchdog", cfg, 11, "no working", true)
	sn := svc.Snapshot()
	if sum.Scanned != 11 || sn.State != StatePaused || !sn.NextCheckAt.IsZero() {
		t.Fatalf("expected Scanned=11 and StatePaused preserved, sum=%+v sn=%+v", sum, sn)
	}
}

func TestM09PauseAfterHostsAction(t *testing.T) {
	cfg := config.Default().Normalize()
	cfg.Watchdog.Enabled = false
	svc := NewService(Deps{
		Config:  cfg,
		DataDir: t.TempDir(),
		ReadStatus: func(string, string) (hosts.Status, error) {
			return hosts.Status{
				Active:    true,
				IP:        "1.1.1.1",
				DomainIPs: map[string]string{"misc.scdn.co": "2.2.2.2"},
			}, nil
		},
	})
	svc.pauseAfterHostsAction("removed")
	sn := svc.Snapshot()
	if sn.ManualPaused {
		t.Fatal("pauseAfterHostsAction must not set ManualPaused when watchdog is disabled")
	}
	if sn.CoverFallbackIP != "2.2.2.2" || svc.domainIPs["misc.scdn.co"] != "2.2.2.2" {
		t.Fatalf("must not wipe domainIPs/CoverFallbackIP while hosts remains active: cover=%q map=%v", sn.CoverFallbackIP, svc.domainIPs)
	}
}

func TestM10SettingsPauseEnableSymmetry(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	cfg := config.Default().Normalize()
	cfg.Watchdog.Enabled = true
	svc := NewService(Deps{
		Config:     cfg,
		DataDir:    t.TempDir(),
		ReadStatus: func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
	})
	svc.mu.Lock()
	svc.snap.State = StateNeedsApply
	svc.snap.StatusText = i18n.T("watchdog.status_pending")
	svc.setManualPausedLocked(true)
	gotState := svc.snap.State
	svc.mu.Unlock()
	if gotState != StateNeedsApply {
		t.Fatalf("setManualPausedLocked(true) must preserve StateNeedsApply, got %s", gotState)
	}

	svc.mu.Lock()
	svc.snap.State = StatePaused
	svc.snap.ManualPaused = true
	svc.setWatchdogEnabledLocked(false)
	svc.setWatchdogEnabledLocked(true)
	gotText := svc.snap.StatusText
	svc.mu.Unlock()
	if want := i18n.T("watchdog.status_paused"); gotText != want {
		t.Fatalf("StatusText = %q, want %q", gotText, want)
	}
}

func TestM11HandlePassCASChecksDomainOverrides(t *testing.T) {
	clk := newFakeClock()
	cfg := config.Default().Normalize()
	svc := NewService(Deps{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Now:        clk.Now,
		ReadStatus: func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
		HostsAlreadyMatchesDomainIPs: func(_, _ string, _ []string, overrides map[string]string, _ []string) bool {
			// Mutate pending overrides concurrently before handlePass runs CAS check.
			return true
		},
	})
	svc.mu.Lock()
	svc.snap.PendingApply = &PendingApply{
		IP:              "1.1.1.1",
		PassedDomains:   []string{"open.spotify.com"},
		DomainOverrides: map[string]string{"misc.scdn.co": "2.2.2.2"},
	}
	svc.mu.Unlock()

	var mutated bool
	svc.d.HostsAlreadyMatchesDomainIPs = func(_, _ string, _ []string, _ map[string]string, _ []string) bool {
		if !mutated {
			mutated = true
			svc.mu.Lock()
			svc.snap.PendingApply.DomainOverrides = map[string]string{"misc.scdn.co": "3.3.3.3"}
			svc.mu.Unlock()
		}
		return true
	}

	wd := NewWatchdog(svc, clk.Now)
	wd.handlePass(context.Background(), clk.Now(), "1.1.1.1", 10*time.Millisecond)
	sn := svc.Snapshot()
	if sn.PendingApply == nil {
		t.Fatal("expected PendingApply preserved when DomainOverrides changed concurrently")
	}
	if !maps.Equal(sn.PendingApply.DomainOverrides, map[string]string{"misc.scdn.co": "3.3.3.3"}) {
		t.Fatalf("unexpected overrides: %v", sn.PendingApply.DomainOverrides)
	}
}

func TestP09GatherCandidatesConcurrentDeterministic(t *testing.T) {
	dir := t.TempDir()
	barrier := make(chan struct{})
	var arrived atomic.Int32
	var warnCount atomic.Int32

	svc := NewService(Deps{
		Config:  config.Default().Normalize(),
		DataDir: dir,
		LoadIPs: func(string) ([]string, error) { return []string{"1.1.1.1", "2.2.2.2"}, nil },
		ReadStatus: func(string, string) (hosts.Status, error) {
			return hosts.Status{Active: true, IP: "3.3.3.3"}, nil
		},
		FetchOnlineIPs: func(context.Context, []string, *http.Client, int) ([]string, []string) {
			if arrived.Add(1) == 2 {
				close(barrier)
			}
			select {
			case <-barrier:
			case <-time.After(time.Second):
				t.Error("FetchOnlineIPs did not run concurrently with FetchSmartCandidates")
			}
			return []string{"4.4.4.4", "2.2.2.2"}, []string{"w1", "w2", "w3", "w4", "w5", "w6", "w7"}
		},
		FetchSmartCandidates: func(context.Context, *http.Client) ([]string, []string) {
			if arrived.Add(1) == 2 {
				close(barrier)
			}
			select {
			case <-barrier:
			case <-time.After(time.Second):
				t.Error("FetchSmartCandidates did not run concurrently with FetchOnlineIPs")
			}
			return []string{"5.5.5.5", "4.4.4.4"}, nil
		},
		OnEvent: func(ev Event) {
			if ev.Level == eventWarn {
				warnCount.Add(1)
			}
		},
	})

	cands, existing, ok := svc.gatherCandidates(context.Background(), svc.cfg)
	if !ok || !slices.Equal(existing, []string{"1.1.1.1", "2.2.2.2"}) {
		t.Fatalf("unexpected existing=%v ok=%v", existing, ok)
	}
	want := []string{"1.1.1.1", "2.2.2.2", "3.3.3.3", "4.4.4.4", "5.5.5.5"}
	if !slices.Equal(cands, want) {
		t.Fatalf("candidates = %v, want %v", cands, want)
	}
	if warnCount.Load() != 5 {
		t.Fatalf("online warnings recorded = %d, want capped at 5", warnCount.Load())
	}
}

func TestP10NextWaitScanningAndP11InPlaceShift(t *testing.T) {
	clk := newFakeClock()
	svc := NewService(Deps{
		Config:     config.Default().Normalize(),
		DataDir:    t.TempDir(),
		Now:        clk.Now,
		ReadStatus: func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
	})
	wd := NewWatchdog(svc, clk.Now)
	svc.mu.Lock()
	svc.scanning = true
	svc.mu.Unlock()
	if got := wd.nextWait(); got != -1 {
		t.Fatalf("nextWait() while scanning = %v, want -1", got)
	}

	// Verify in-place shift keeps backing slice pointer/capacity at maxEvents and maxPingHistory.
	svc.mu.Lock()
	for i := range maxEvents {
		svc.appendEventLocked(eventInfo, "init")
		_ = i
	}
	evPtr := &svc.snap.Events[0]
	svc.appendEventLocked(eventOK, "last")
	if &svc.snap.Events[0] != evPtr || len(svc.snap.Events) != maxEvents {
		t.Fatal("appendEventLocked reallocated instead of shifting in place")
	}
	svc.mu.Unlock()

	for range maxPingHistory {
		svc.recordPingSample(10)
	}
	pingPtr := &svc.snap.PingHistory[0]
	svc.recordPingSample(99)
	if &svc.snap.PingHistory[0] != pingPtr || svc.snap.PingHistory[maxPingHistory-1] != 99 {
		t.Fatal("recordPingSample reallocated instead of shifting in place")
	}
}

func TestL13ToL16MiscWave3Guards(t *testing.T) {
	// L-14: case-insensitive cover overrides + ElapsedSec persisted.
	ov, coverIP := selectCoverOverrides([]probe.IPResult{
		{IP: "1.1.1.1", PassedDomains: []string{"MISC.SCDN.CO"}},
		{IP: "2.2.2.2", PassedDomains: []string{"I.SCDN.CO"}},
	})
	if coverIP != "2.2.2.2" || ov["i.scdn.co"] != "2.2.2.2" || ov["misc.scdn.co"] != "" {
		t.Fatalf("selectCoverOverrides = (%v, %q)", ov, coverIP)
	}

	// L-13: openSpotifyLightCheck + dedupe in preparePingRefresh.
	light := openSpotifyLightCheck()
	if len(light) != 1 || light[0].Host != "open.spotify.com" {
		t.Fatalf("unexpected openSpotifyLightCheck: %v", light)
	}
	var savedSnap storage.ResultsSnapshot
	var updates atomic.Int32
	svc := NewService(Deps{
		Config:          config.Default().Normalize(),
		DataDir:         t.TempDir(),
		ReadStatus:      func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
		SaveResultsJSON: func(_ string, sn storage.ResultsSnapshot) error { savedSnap = sn; return nil },
		Prober:          &fakeProber{lightOK: true, lightLatency: 15 * time.Millisecond},
		OnUpdate:        func(Snapshot) { updates.Add(1) },
	})
	svc.persistScanOutputs(time.Now(), 3*time.Second, svc.cfg, nil, nil, true, nil, 10)
	if savedSnap.ElapsedSec != 3 {
		t.Fatalf("ElapsedSec = %v, want 3", savedSnap.ElapsedSec)
	}

	// L-15: RunManualLightCheck emits exactly once.
	updates.Store(0)
	_, _, _ = svc.RunManualLightCheck(context.Background())
	if updates.Load() != 1 {
		t.Fatalf("RunManualLightCheck OnUpdate count = %d, want 1", updates.Load())
	}

	// L-13: preparePingRefresh deduplicates working IPs.
	svc.mu.Lock()
	svc.snap.LastResults = []storage.ResultEntry{
		{IP: "1.1.1.1", Working: true},
		{IP: "1.1.1.1", Working: true},
		{IP: "2.2.2.2", Working: true},
	}
	svc.mu.Unlock()
	ips, _, _, ok := svc.preparePingRefresh(0)
	if !ok || !slices.Equal(ips, []string{"1.1.1.1", "2.2.2.2"}) {
		t.Fatalf("deduped ips = %v ok=%v", ips, ok)
	}

	// L-15: restoreHostsAdmin calls ensureProtectedBackupDir once on fallback.
	origEnsure := ensureProtectedBackupDir
	origElev := isProcessElevated
	t.Cleanup(func() {
		ensureProtectedBackupDir = origEnsure
		isProcessElevated = origElev
	})
	var ensureCalls int
	ensureProtectedBackupDir = func(string) error { ensureCalls++; return nil }
	isProcessElevated = func() bool { return true }
	svc.d.IsAdmin = func() bool { return true }
	svc.d.ProtectedBackupDir = t.TempDir()
	svc.d.RemoveManagedResult = func(string, string, []string) (bool, error) { return false, nil }
	if _, _, err := svc.restoreHostsAdmin(); err != nil {
		t.Fatalf("restoreHostsAdmin err = %v", err)
	}
	if ensureCalls != 1 {
		t.Fatalf("ensureProtectedBackupDir called %d times, want 1", ensureCalls)
	}
	if err := os.WriteFile(filepath.Join(svc.backupDir(), hosts.OrigBackupName), []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}

	// L-16: relocalizeStatusLocked preserves StateError message safely.
	svc.mu.Lock()
	svc.snap.State = StateError
	svc.snap.StatusText = "custom error"
	svc.relocalizeStatusLocked()
	gotErrText := svc.snap.StatusText
	svc.mu.Unlock()
	if gotErrText != "custom error" {
		t.Fatalf("StateError status changed to %q", gotErrText)
	}

	_ = domains.LightCheckDomains()
}
