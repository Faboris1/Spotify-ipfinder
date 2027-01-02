package watchdog

import (
	"context"
	"errors"
	"net/http"
	"sync"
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

func TestApplyIPWatchdogAbortsWhenDisabled(t *testing.T) {
	cfg := config.Default().Normalize()
	cfg.Watchdog.Enabled = false
	var applied atomic.Bool
	svc := NewService(Deps{
		Config:  cfg,
		DataDir: t.TempDir(),
		IsAdmin: func() bool { return true },
		ReadStatus: func(string, string) (hosts.Status, error) {
			return hosts.Status{}, nil
		},
		UpdateHosts: func(string, string, string, []string, []string, int, bool) (bool, error) {
			applied.Store(true)
			return true, nil
		},
	})
	sum := svc.applyIP(context.Background(), "watchdog", probe.IPResult{IP: "1.1.1.1", PassedCount: 9, TotalDomains: 10}, nil, cfg, false, false)
	if applied.Load() || sum.Message != i18n.T("watchdog.status_disabled") {
		t.Fatalf("expected watchdog apply aborted when disabled, applied=%v msg=%q", applied.Load(), sum.Message)
	}
}

func TestRestoreAfterDiscoverRespectsDisabledAndPaused(t *testing.T) {
	cfg := config.Default().Normalize()
	svc := NewService(Deps{
		Config:     cfg,
		DataDir:    t.TempDir(),
		ReadStatus: func(string, string) (hosts.Status, error) { return hosts.Status{Active: true, IP: "1.1.1.1"}, nil },
	})
	svc.mu.Lock()
	svc.snap.ManualPaused = true
	svc.mu.Unlock()
	svc.restoreAfterDiscover(StateOK, "ok", "found")
	if got := svc.Snapshot(); got.State != StatePaused || !got.NextCheckAt.IsZero() {
		t.Fatalf("expected StatePaused with cleared NextCheckAt, got state=%s next=%v", got.State, got.NextCheckAt)
	}

	svc.mu.Lock()
	svc.snap.ManualPaused = false
	svc.cfg.Watchdog.Enabled = false
	svc.mu.Unlock()
	svc.restoreAfterDiscover(StateOK, "ok", "found")
	if got := svc.Snapshot(); got.State != StatePaused || got.StatusText != i18n.T("watchdog.status_disabled") {
		t.Fatalf("expected disabled status, got %+v", got)
	}
}

func TestFinishFailedScanOnlyStampsWatchdogCooldown(t *testing.T) {
	clk := newFakeClock()
	cfg := config.Default().Normalize()
	svc := NewService(Deps{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Now:        clk.Now,
		ReadStatus: func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
	})
	svc.finishFailedScan("tray-servers", cfg, 0, "no working", false)
	svc.mu.Lock()
	gotDiscover := svc.lastFailedScan
	svc.mu.Unlock()
	if !gotDiscover.IsZero() {
		t.Fatalf("discover failure must not stamp lastFailedScan, got %v", gotDiscover)
	}
	svc.finishFailedScan("watchdog", cfg, 0, "no working", false)
	svc.mu.Lock()
	gotWD := svc.lastFailedScan
	svc.mu.Unlock()
	if gotWD.IsZero() {
		t.Fatal("watchdog failure must stamp lastFailedScan")
	}
}

func TestApplySpecificIPCancelAndCoverFallback(t *testing.T) {
	var seenOverrides map[string]string
	var regionalCalled atomic.Bool
	prober := &fakeProber{
		singleResult: probe.IPResult{
			IP:            "1.1.1.1",
			PassedCount:   10,
			TotalDomains:  11,
			PassedDomains: []string{"apresolve.spotify.com"},
		},
	}
	cfg := config.Default().Normalize()
	svc := NewService(Deps{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Prober:     prober,
		IsAdmin:    func() bool { return true },
		ReadStatus: func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
		FetchRegionalDomains: func(context.Context, *http.Client) []domains.DomainCheck {
			regionalCalled.Store(true)
			return nil
		},
		UpdateHostsDomainIPs: func(_ string, _ string, _ string, _ []string, ov map[string]string, _ []string, _ int, _ bool) (bool, error) {
			seenOverrides = ov
			return true, nil
		},
	})

	svc.mu.Lock()
	svc.snap.LastResults = []storage.ResultEntry{
		{IP: "8.8.8.8", Working: true, PassedDomains: []string{"misc.scdn.co", "i.scdn.co"}},
	}
	svc.mu.Unlock()

	sum := svc.ApplySpecificIP(context.Background(), "1.1.1.1", false)
	if !regionalCalled.Load() {
		t.Fatal("expected FetchRegionalDomains called in ApplySpecificIP")
	}
	if !sum.Applied || seenOverrides["misc.scdn.co"] != "8.8.8.8" {
		t.Fatalf("expected cover fallback override 8.8.8.8, sum=%+v ov=%v", sum, seenOverrides)
	}

	// Cancel during CheckSingleIP must not transition to StateError.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	prober.singleErr = context.Canceled
	svc.mu.Lock()
	svc.snap.State = StateOK
	svc.mu.Unlock()
	_ = svc.ApplySpecificIP(ctx, "1.1.1.1", false)
	if got := svc.Snapshot().State; got == StateError {
		t.Fatalf("canceled ApplySpecificIP must not set StateError, got %s", got)
	}
}

func TestCheckForUpdateGenerationPreventsStaleOverwrite(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var calls atomic.Int32
	svc := NewService(Deps{
		Config:     config.Default().Normalize(),
		DataDir:    t.TempDir(),
		ReadStatus: func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
		CheckUpdate: func(context.Context) (UpdateInfo, error) {
			n := calls.Add(1)
			if n == 1 {
				close(firstStarted)
				<-releaseFirst
				return UpdateInfo{Available: true, LatestTag: "v9.9.9"}, nil
			}
			return UpdateInfo{Available: true, LatestTag: "v2.4.0"}, nil
		},
	})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = svc.CheckForUpdate(context.Background(), false)
	}()
	<-firstStarted
	_, _ = svc.CheckForUpdate(context.Background(), false)
	svc.ClearLatestRelease()
	close(releaseFirst)
	wg.Wait()
	if tag := svc.Snapshot().LatestReleaseTag; tag != "" {
		t.Fatalf("stale CheckForUpdate overwrote cleared release tag with %q", tag)
	}
}

func TestWatchdogReReadsClockAfterBlockingProbe(t *testing.T) {
	clk := newFakeClock()
	cfg := config.Default().Normalize()
	cfg.Watchdog.IntervalSec = 60
	prober := &fakeProber{
		lightOK: true,
		lightHook: func() {
			clk.Advance(45 * time.Second)
		},
	}
	svc := NewService(Deps{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Now:        clk.Now,
		Prober:     prober,
		ReadStatus: func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
	})
	wd := NewWatchdog(svc, clk.Now)
	wd.Tick(context.Background())
	want := clk.Now().Add(60 * time.Second)
	if got := svc.Snapshot().NextCheckAt; !got.Equal(want) {
		t.Fatalf("NextCheckAt = %v; want post-probe %v", got, want)
	}
	// Verify RemoveHosts sets scanning during op.
	var sawScanning bool
	svc.d.IsAdmin = func() bool { return true }
	svc.d.RemoveManagedResult = func(string, string, []string) (bool, error) {
		svc.mu.Lock()
		sawScanning = svc.scanning
		svc.mu.Unlock()
		return false, errors.New("stop")
	}
	_ = svc.RemoveHosts(context.Background(), false)
	if !sawScanning {
		t.Fatal("expected s.scanning == true during RemoveHosts")
	}
}
