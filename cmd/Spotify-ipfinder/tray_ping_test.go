package main

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

type fakePingRefreshProber struct {
	mu          sync.Mutex
	stage1Alive []string
	fullResults []probe.IPResult
	measureFn   func(ctx context.Context, ips []string) map[string]time.Duration
	measureCnt  atomic.Int64
}

func (f *fakePingRefreshProber) LightCheck(context.Context, string, []domains.DomainCheck) (bool, time.Duration) {
	return true, 10 * time.Millisecond
}
func (f *fakePingRefreshProber) InternetAvailable(context.Context, []string) bool { return true }
func (f *fakePingRefreshProber) CheckStage1(context.Context, []string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stage1Alive, nil
}
func (f *fakePingRefreshProber) FullCheck(context.Context, []string, []domains.DomainCheck) ([]probe.IPResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fullResults, nil
}
func (f *fakePingRefreshProber) CheckSingleIP(context.Context, string, []domains.DomainCheck) (probe.IPResult, error) {
	return probe.IPResult{}, nil
}
func (f *fakePingRefreshProber) MeasurePings(ctx context.Context, ips []string) map[string]time.Duration {
	f.measureCnt.Add(1)
	f.mu.Lock()
	fn := f.measureFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, ips)
	}
	return map[string]time.Duration{"198.51.100.1": 15 * time.Millisecond}
}

func newPingTestAdapter(t *testing.T, prober watchdog.Prober, cfg pingPollConfig, loadRes func(string) (storage.ResultsSnapshot, error), loadIPs func(string) ([]string, error)) (*trayAdapter, context.CancelFunc, *atomic.Int64) {
	t.Helper()
	d, _, _ := newTestDeps(t)
	var updateCalls atomic.Int64
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if loadIPs == nil {
		loadIPs = d.loadIPs
	}
	if loadRes == nil {
		loadRes = func(string) (storage.ResultsSnapshot, error) { return storage.ResultsSnapshot{}, nil }
	}
	svc := watchdog.NewService(watchdog.Deps{
		Config:     appcfg.Default().Normalize(),
		DataDir:    d.baseDir,
		HostsPath:  d.hostsPath,
		Prober:     prober,
		ReadStatus: func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
		UpdateHosts: func(string, string, string, []string, []string, int, bool) (bool, error) {
			updateCalls.Add(1)
			return true, nil
		},
		LoadIPs:         loadIPs,
		SaveIPs:         func(string, []string, []string, bool) error { return nil },
		WriteResults:    func(string, time.Time, []storage.ResultEntry, int, int) error { return nil },
		SaveResultsJSON: func(string, storage.ResultsSnapshot) error { return nil },
		LoadResultsJSON: loadRes,
		IsAdmin:         func() bool { return true },
		SpotifyRunning:  func() bool { return false },
		SaveConfig:      func(string, appcfg.Config) error { return nil },
	})
	a := &trayAdapter{
		ctx:         ctx,
		cancel:      cancel,
		cfg:         config{DryRun: true, Lang: "en", Concurrency: 4, Timeout: time.Second, MinPass: 9},
		svc:         svc,
		pingPollCfg: cfg,
		d:           d,
	}
	return a, cancel, &updateCalls
}

func TestTrayAdapterPingPollDefaults(t *testing.T) {
	var a trayAdapter
	got := a.effectivePingPollConfig()
	if got.bgInterval != trayPingBgInterval || got.bgMinAge != trayPingBgMinAge || got.openMinAge != trayPingOpenMinAge {
		t.Fatalf("unexpected defaults: %+v", got)
	}
}

func TestTrayAdapterScanOnlyDoesNotModifyHosts(t *testing.T) {
	prober := &fakePingRefreshProber{
		stage1Alive: []string{"198.51.100.1"},
		fullResults: []probe.IPResult{
			{IP: "198.51.100.1", PassedCount: 10, TotalDomains: 12, Latency: 22 * time.Millisecond},
		},
	}
	a, _, updateCalls := newPingTestAdapter(t, prober, pingPollConfig{}, nil, func(string) ([]string, error) {
		return []string{"198.51.100.1"}, nil
	})
	a.ScanOnly()
	a.closeAndWait()

	if updateCalls.Load() != 0 {
		t.Fatalf("ScanOnly must not update hosts, got %d calls", updateCalls.Load())
	}
	snap := a.Snapshot()
	if len(snap.Choices) != 1 || snap.Choices[0].IP != "198.51.100.1" {
		t.Fatalf("expected discovered choice in snapshot, got %+v", snap.Choices)
	}
}

func TestTrayAdapterOnServersShownDebounceAndSingleFlight(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	prober := &fakePingRefreshProber{
		measureFn: func(context.Context, []string) map[string]time.Duration {
			close(started)
			<-release
			return map[string]time.Duration{"198.51.100.1": 11 * time.Millisecond}
		},
	}
	a, _, _ := newPingTestAdapter(t, prober, pingPollConfig{bgInterval: time.Hour, bgMinAge: time.Hour, openMinAge: 50 * time.Millisecond}, func(string) (storage.ResultsSnapshot, error) {
		return storage.ResultsSnapshot{
			Results: []storage.ResultEntry{
				{IP: "198.51.100.1", PassedCount: 10, TotalDomains: 12, Latency: 50 * time.Millisecond, Working: true},
			},
		}, nil
	}, nil)

	a.OnServersShown()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for MeasurePings")
	}
	// Second call while first is in-flight must be ignored.
	a.OnServersShown()
	close(release)
	a.closeAndWait()

	if prober.measureCnt.Load() != 1 {
		t.Fatalf("measureCnt = %d, want 1", prober.measureCnt.Load())
	}
	if snap := a.Snapshot(); snap.Choices[0].PingMs != 11 {
		t.Fatalf("expected updated ping 11ms, got %d", snap.Choices[0].PingMs)
	}
}

func TestTrayAdapterRunPingRefreshLoopTicksAndCancels(t *testing.T) {
	tickCh := make(chan struct{}, 5)
	prober := &fakePingRefreshProber{
		measureFn: func(context.Context, []string) map[string]time.Duration {
			tickCh <- struct{}{}
			return map[string]time.Duration{"198.51.100.1": 19 * time.Millisecond}
		},
	}
	a, cancel, _ := newPingTestAdapter(t, prober, pingPollConfig{bgInterval: 15 * time.Millisecond, bgMinAge: time.Millisecond, openMinAge: time.Hour}, func(string) (storage.ResultsSnapshot, error) {
		return storage.ResultsSnapshot{
			Results: []storage.ResultEntry{
				{IP: "198.51.100.1", PassedCount: 10, TotalDomains: 12, Latency: 40 * time.Millisecond, Working: true},
			},
		}, nil
	}, nil)

	a.spawn(a.runPingRefreshLoop)
	select {
	case <-tickCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background ping refresh tick")
	}
	deadline := time.Now().Add(2 * time.Second)
	for a.Snapshot().Choices[0].PingMs != 19 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	a.closeAndWait()

	if snap := a.Snapshot(); snap.Choices[0].PingMs != 19 {
		t.Fatalf("expected updated ping 19ms from loop, got %d", snap.Choices[0].PingMs)
	}
}
