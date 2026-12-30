package watchdog

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fakeProber struct {
	mu            sync.Mutex
	lightOK       bool
	lightLatency  time.Duration
	online        bool
	stage1Alive   []string
	stage1Err     error
	stage1Hook    func(ips []string)
	fullResults   []probe.IPResult
	fullErr       error
	singleResult  probe.IPResult
	singleErr     error
	lightCalls    int
	internetCalls int
	stage1Calls   int
	fullCalls     int
	lastStage1IPs []string
}

func (f *fakeProber) LightCheck(context.Context, string, []domains.DomainCheck) (bool, time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lightCalls++
	return f.lightOK, f.lightLatency
}

func (f *fakeProber) InternetAvailable(context.Context, []string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.internetCalls++
	return f.online
}

func (f *fakeProber) CheckStage1(_ context.Context, ips []string) ([]string, error) {
	f.mu.Lock()
	f.stage1Calls++
	f.lastStage1IPs = slices.Clone(ips)
	hook := f.stage1Hook
	alive := slices.Clone(f.stage1Alive)
	err := f.stage1Err
	f.mu.Unlock()
	if hook != nil {
		hook(ips)
	}
	return alive, err
}

func (f *fakeProber) FullCheck(context.Context, []string, []domains.DomainCheck) ([]probe.IPResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fullCalls++
	return slices.Clone(f.fullResults), f.fullErr
}

func (f *fakeProber) CheckSingleIP(context.Context, string, []domains.DomainCheck) (probe.IPResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.singleResult, f.singleErr
}

type harness struct {
	clock          *fakeClock
	prober         *fakeProber
	svc            *Service
	wd             *Watchdog
	isAdmin        bool
	spotifyRunning bool
	hostsStatus    hosts.Status
	hostsChanged   bool
	updateErr      error
	removeErr      error
	restoreErr     error
	flushErr       error
	restartErr     error
	elevApplyErr   error
	elevRemoveErr  error
	elevRestoreErr error
	loadedIPs      []string
	onlineIPs      []string
	savedIPsCalls  int
	updateCalls    int
	removeCalls    int
	restoreCalls   int
	flushCalls     int
	restartCalls   int
	elevApplyCalls int
	elevRemCalls   int
	elevRestCalls  int
	saveCfgCalls   int
	writeResCalls  int
	saveJSONCalls  int
	updateInfo     UpdateInfo
	updateInfoErr  error
	mu             sync.Mutex
	updates        []Snapshot
	notifications  []string
	lastCfg        config.Config
	hostsIPApplied string
}

func newHarness(t *testing.T, mutateCfg func(*config.Config)) *harness {
	t.Helper()
	i18n.Set(i18n.LangRU)
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	cfg := config.Default()
	cfg.MinPassedDomains = 2
	cfg.Watchdog.IntervalSec = 60
	cfg.Watchdog.FailThreshold = 3
	cfg.Watchdog.RetryOnFailSec = 15
	cfg.Watchdog.OfflineRetrySec = 30
	cfg.Watchdog.CooldownSec = 900
	cfg.Watchdog.FailedScanCooldownSec = 600
	cfg.Watchdog.AutoApplyHosts = true
	cfg.Watchdog.AutoPromptUAC = false
	cfg.Watchdog.AutoRestartSpotify = false
	if mutateCfg != nil {
		mutateCfg(&cfg)
	}

	h := &harness{
		clock:          newFakeClock(),
		prober:         &fakeProber{lightOK: true, lightLatency: 25 * time.Millisecond, online: true},
		isAdmin:        true,
		spotifyRunning: true,
		hostsChanged:   true,
		hostsStatus:    hosts.Status{Active: true, IP: "1.1.1.1", Domains: []string{"open.spotify.com", "misc.scdn.co"}, HasLikedCover: true},
	}
	h.svc = NewService(Deps{
		Config:    cfg,
		DataDir:   t.TempDir(),
		HostsPath: "fake-hosts",
		Prober:    h.prober,
		Now:       h.clock.Now,
		FetchOnlineIPs: func(context.Context, []string, *http.Client, int) ([]string, []string) {
			return slices.Clone(h.onlineIPs), nil
		},
		FetchSmartCandidates: func(context.Context, *http.Client) ([]string, []string) {
			return nil, nil
		},
		FetchRegionalDomains: func(context.Context, *http.Client) []domains.DomainCheck {
			return nil
		},
		LoadIPs: func(string) ([]string, error) { return slices.Clone(h.loadedIPs), nil },
		SaveIPs: func(string, []string, []string, bool) error {
			h.mu.Lock()
			h.savedIPsCalls++
			h.mu.Unlock()
			return nil
		},
		WriteResults: func(string, time.Time, []storage.ResultEntry, int, int) error {
			h.mu.Lock()
			h.writeResCalls++
			h.mu.Unlock()
			return nil
		},
		SaveResultsJSON: func(string, storage.ResultsSnapshot) error {
			h.mu.Lock()
			h.saveJSONCalls++
			h.mu.Unlock()
			return nil
		},
		LoadResultsJSON: func(string) (storage.ResultsSnapshot, error) {
			return storage.ResultsSnapshot{}, nil
		},
		ReadStatus: func(string, string) (hosts.Status, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.hostsStatus, nil
		},
		UpdateHosts: func(_ string, _ string, ip string, passed []string, _ []string, _ int, _ bool) (bool, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.updateCalls++
			if h.updateErr != nil {
				return false, h.updateErr
			}
			h.hostsIPApplied = ip
			if h.hostsChanged {
				h.hostsStatus = hosts.Status{Active: true, IP: ip, Domains: slices.Clone(passed), HasLikedCover: true}
			}
			return h.hostsChanged, nil
		},
		RemoveManaged: func(string, string, []string) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.removeCalls++
			if h.removeErr != nil {
				return h.removeErr
			}
			h.hostsStatus = hosts.Status{}
			return nil
		},
		RestoreHosts: func(string, string) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.restoreCalls++
			if h.restoreErr != nil {
				return h.restoreErr
			}
			h.hostsStatus = hosts.Status{}
			return nil
		},
		FlushDNS: func(context.Context) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.flushCalls++
			return h.flushErr
		},
		RestartSpotify: func(context.Context) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.restartCalls++
			return h.restartErr
		},
		SpotifyRunning: func() bool { return h.spotifyRunning },
		IsAdmin:        func() bool { return h.isAdmin },
		ElevatedApply: func(context.Context, string, []string, []string) (bool, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.elevApplyCalls++
			if h.elevApplyErr != nil {
				return false, h.elevApplyErr
			}
			return h.hostsChanged, nil
		},
		ElevatedRemove: func(context.Context, []string) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.elevRemCalls++
			return h.elevRemoveErr
		},
		ElevatedRestore: func(context.Context) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.elevRestCalls++
			return h.elevRestoreErr
		},
		CheckUpdate: func(context.Context) (UpdateInfo, error) {
			return h.updateInfo, h.updateInfoErr
		},
		SaveConfig: func(_ string, cfg config.Config) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.saveCfgCalls++
			h.lastCfg = cfg
			return nil
		},
		OnUpdate: func(sn Snapshot) {
			h.mu.Lock()
			h.updates = append(h.updates, sn)
			h.mu.Unlock()
		},
		OnNotify: func(_, msg string) {
			h.mu.Lock()
			h.notifications = append(h.notifications, msg)
			h.mu.Unlock()
		},
	})
	h.wd = NewWatchdog(h.svc, h.clock.Now)
	return h
}

func goodResult(ip string) probe.IPResult {
	return probe.IPResult{
		IP:            ip,
		PassedDomains: []string{"open.spotify.com", "misc.scdn.co"},
		PassedCount:   2,
		TotalDomains:  2,
		Latency:       20 * time.Millisecond,
	}
}

func TestNewServiceLoadsCachedResultsAndDisabledState(t *testing.T) {
	cfg := config.Default()
	cfg.Watchdog.Enabled = false
	svc := NewService(Deps{
		Config:  cfg,
		DataDir: t.TempDir(),
		Prober:  &fakeProber{},
		IsAdmin: func() bool { return false },
		ReadStatus: func(string, string) (hosts.Status, error) {
			return hosts.Status{Active: true, IP: "2.2.2.2", Domains: []string{"open.spotify.com"}, HasLikedCover: false}, nil
		},
		LoadResultsJSON: func(string) (storage.ResultsSnapshot, error) {
			return storage.ResultsSnapshot{
				Results: []storage.ResultEntry{{IP: "2.2.2.2", PassedCount: 2, TotalDomains: 2, Working: true, PassedDomains: []string{"a"}}},
			}, nil
		},
	})
	sn := svc.Snapshot()
	if sn.State != StatePaused || sn.WatchdogEnabled || sn.IsAdmin {
		t.Fatalf("unexpected initial state: %+v", sn)
	}
	if sn.ActiveIP != "2.2.2.2" || sn.DomainCount != 1 || sn.HasCovers {
		t.Fatalf("unexpected hosts status: %+v", sn)
	}
	if len(sn.LastResults) != 1 || sn.LastResults[0].IP != "2.2.2.2" {
		t.Fatalf("expected cached results loaded, got %+v", sn.LastResults)
	}
	// Mutating snapshot must not affect service internals.
	sn.LastResults[0].PassedDomains[0] = "mutated"
	if svc.Snapshot().LastResults[0].PassedDomains[0] != "a" {
		t.Fatal("Snapshot did not deep copy LastResults")
	}
}

func TestWatchdogPassOfflineSuspectAndCaps(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()

	// Record more than maxPingHistory checks to verify capping.
	for i := range maxPingHistory + 6 {
		h.prober.lightLatency = time.Duration(10+i) * time.Millisecond
		h.wd.Tick(ctx)
		h.clock.Advance(60 * time.Second)
	}
	sn := h.svc.Snapshot()
	if sn.State != StateOK || sn.Failures != 0 {
		t.Fatalf("expected StateOK, got %s (failures=%d)", sn.State, sn.Failures)
	}
	if len(sn.PingHistory) != maxPingHistory {
		t.Fatalf("expected PingHistory capped at %d, got %d", maxPingHistory, len(sn.PingHistory))
	}

	// Offline guard: must NOT touch hosts or ips.txt.
	h.prober.lightOK = false
	h.prober.online = false
	h.wd.Tick(ctx)
	sn = h.svc.Snapshot()
	if sn.State != StateOffline || sn.Failures != 0 {
		t.Fatalf("expected StateOffline with reset failures, got %s (%d)", sn.State, sn.Failures)
	}
	if h.updateCalls != 0 || h.savedIPsCalls != 0 {
		t.Fatalf("offline guard violated: update=%d saveIPs=%d", h.updateCalls, h.savedIPsCalls)
	}
	if !sn.NextCheckAt.Equal(h.clock.Now().Add(30 * time.Second)) {
		t.Fatalf("unexpected offline retry time: %v", sn.NextCheckAt)
	}

	// Online failures below threshold -> StateSuspect.
	h.clock.Advance(30 * time.Second)
	h.prober.online = true
	h.wd.Tick(ctx)
	sn = h.svc.Snapshot()
	if sn.State != StateSuspect || sn.Failures != 1 {
		t.Fatalf("expected StateSuspect (1), got %s (%d)", sn.State, sn.Failures)
	}
	// Tick before NextCheckAt is a no-op.
	beforeCalls := h.prober.lightCalls
	h.wd.Tick(ctx)
	if h.prober.lightCalls != beforeCalls {
		t.Fatal("Tick ran before NextCheckAt")
	}
	h.clock.Advance(15 * time.Second)
	h.wd.Tick(ctx)
	if sn = h.svc.Snapshot(); sn.State != StateSuspect || sn.Failures != 2 {
		t.Fatalf("expected StateSuspect (2), got %s (%d)", sn.State, sn.Failures)
	}
}

func TestWatchdogHealAutoRestartAndCooldown(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) {
		cfg.Watchdog.AutoRestartSpotify = true
	})
	ctx := context.Background()
	h.loadedIPs = []string{"8.8.8.8", "1.1.1.1"}
	h.onlineIPs = []string{"9.9.9.9", "8.8.8.8"}
	h.prober.lightOK = false
	h.prober.online = true
	h.prober.stage1Alive = []string{"9.9.9.9"}
	h.prober.fullResults = []probe.IPResult{goodResult("9.9.9.9")}

	// Fail 3 times to reach threshold.
	for range 3 {
		h.wd.Tick(ctx)
		h.clock.Advance(15 * time.Second)
	}
	sn := h.svc.Snapshot()
	if sn.State != StateOK || h.hostsIPApplied != "9.9.9.9" {
		t.Fatalf("expected healed to 9.9.9.9 in StateOK, got %s ip=%s", sn.State, h.hostsIPApplied)
	}
	if h.flushCalls != 1 || h.restartCalls != 1 || h.savedIPsCalls != 1 {
		t.Fatalf("expected flush=1 restart=1 saveIPs=1, got %d %d %d", h.flushCalls, h.restartCalls, h.savedIPsCalls)
	}
	// Candidate merge deduplicated ips.txt + hosts IP + online IPs.
	wantCands := []string{"8.8.8.8", "1.1.1.1", "9.9.9.9"}
	if !slices.Equal(h.prober.lastStage1IPs, wantCands) {
		t.Fatalf("unexpected candidates: got %v want %v", h.prober.lastStage1IPs, wantCands)
	}

	// Trigger threshold again inside CooldownSec -> StateCooldown, no second scan.
	h.clock.Advance(60 * time.Second)
	for range 3 {
		h.wd.Tick(ctx)
		h.clock.Advance(15 * time.Second)
	}
	if sn = h.svc.Snapshot(); sn.State != StateCooldown {
		t.Fatalf("expected StateCooldown after switch, got %s", sn.State)
	}
	if h.prober.stage1Calls != 1 {
		t.Fatalf("expected no rescan during cooldown, got %d", h.prober.stage1Calls)
	}
}

func TestFailedScanPreservesIPsAndTriggersCooldown(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	h.loadedIPs = []string{"8.8.8.8"}
	h.prober.lightOK = false
	h.prober.online = true
	h.prober.stage1Alive = []string{"8.8.8.8"}
	h.prober.fullResults = []probe.IPResult{{IP: "8.8.8.8", PassedCount: 1, TotalDomains: 2}}

	for range 3 {
		h.wd.Tick(ctx)
		h.clock.Advance(15 * time.Second)
	}
	sn := h.svc.Snapshot()
	if sn.State != StateError {
		t.Fatalf("expected StateError on no working IP, got %s", sn.State)
	}
	if h.savedIPsCalls != 0 {
		t.Fatalf("SaveIPs must not be called when 0 working IPs found, got %d", h.savedIPsCalls)
	}
	if len(h.notifications) == 0 {
		t.Fatal("expected notification on failed scan")
	}

	// Wait past FailedScanCooldownSec? No, advance only 500s (<600s) -> should enter StateCooldown.
	h.clock.Advance(500 * time.Second)
	// Bypass nextCheckAt to test failedScan cooldown explicitly.
	h.svc.mu.Lock()
	h.svc.snap.NextCheckAt = h.clock.Now()
	h.svc.mu.Unlock()
	h.wd.Tick(ctx)
	if sn = h.svc.Snapshot(); sn.State != StateCooldown {
		t.Fatalf("expected StateCooldown after failed scan, got %s", sn.State)
	}
}

func TestNonAdminPendingNoSurpriseUACAndApplyPending(t *testing.T) {
	h := newHarness(t, nil)
	h.isAdmin = false
	h.loadedIPs = []string{"4.4.4.4"}
	h.prober.stage1Alive = []string{"4.4.4.4"}
	h.prober.fullResults = []probe.IPResult{goodResult("4.4.4.4")}

	sum := h.svc.FullScanAndApply(context.Background(), "watchdog", false, true)
	if !sum.Pending || !sum.NeedsAdmin || sum.Applied {
		t.Fatalf("unexpected non-admin summary: %+v", sum)
	}
	if h.elevApplyCalls != 0 {
		t.Fatal("unexpected UAC prompt when allowUAC=false")
	}
	sn := h.svc.Snapshot()
	if sn.State != StateNeedsApply || sn.PendingApply == nil || sn.PendingApply.IP != "4.4.4.4" {
		t.Fatalf("expected PendingApply for 4.4.4.4, got %+v", sn)
	}
	// Deep copy check on PendingApply.
	sn.PendingApply.PassedDomains[0] = "changed"
	if h.svc.Snapshot().PendingApply.PassedDomains[0] == "changed" {
		t.Fatal("Snapshot did not deep copy PendingApply")
	}

	// Cancel UAC during ApplyPending -> stays pending.
	h.elevApplyErr = elevate.ErrUACCancelled
	applied, _ := h.svc.ApplyPending(context.Background())
	if applied || h.svc.Snapshot().PendingApply == nil || h.svc.Snapshot().State != StateNeedsApply {
		t.Fatalf("expected pending preserved after UAC cancel: applied=%v state=%s", applied, h.svc.Snapshot().State)
	}

	// Succeed on retry.
	h.elevApplyErr = nil
	applied, _ = h.svc.ApplyPending(context.Background())
	if !applied || h.svc.Snapshot().PendingApply != nil || h.svc.Snapshot().State != StateOK {
		t.Fatalf("expected applied after retry: applied=%v state=%s", applied, h.svc.Snapshot().State)
	}

	// Calling ApplyPending again with nothing pending returns false.
	if ok, _ := h.svc.ApplyPending(context.Background()); ok {
		t.Fatal("expected false when no pending IP")
	}
}

func TestAutoApplyOffAndSingleFlight(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) {
		cfg.Watchdog.AutoApplyHosts = false
	})
	started := make(chan struct{})
	release := make(chan struct{})
	h.loadedIPs = []string{"5.5.5.5"}
	h.prober.stage1Alive = []string{"5.5.5.5"}
	h.prober.fullResults = []probe.IPResult{goodResult("5.5.5.5")}
	h.prober.stage1Hook = func([]string) {
		close(started)
		<-release
	}

	var wg sync.WaitGroup
	var first ScanSummary
	wg.Add(1)
	go func() {
		defer wg.Done()
		first = h.svc.FullScanAndApply(context.Background(), "watchdog", false, true)
	}()
	<-started
	second := h.svc.FullScanAndApply(context.Background(), "manual", true, false)
	if second.Applied || second.Pending || second.Scanned != 0 {
		t.Fatalf("expected concurrent scan rejected, got %+v", second)
	}
	close(release)
	wg.Wait()

	if !first.Pending || h.updateCalls != 0 {
		t.Fatalf("expected pending without hosts write when AutoApplyHosts=false, got %+v updates=%d", first, h.updateCalls)
	}
}

func TestScanErrorPathsAndApplySpecificIP(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()

	// Empty candidates.
	sum := h.svc.FullScanAndApply(ctx, "manual", false, false)
	if sum.Applied || h.svc.Snapshot().State != StateError {
		t.Fatalf("expected error on empty candidates, got %+v", sum)
	}

	// Stage1 empty alive.
	h.loadedIPs = []string{"6.6.6.6"}
	h.prober.stage1Alive = nil
	sum = h.svc.FullScanAndApply(ctx, "manual", false, false)
	if sum.Applied || h.svc.Snapshot().State != StateError {
		t.Fatalf("expected error on empty stage1 alive, got %+v", sum)
	}

	// Stage1 error & cancelled context.
	h.prober.stage1Err = errors.New("boom")
	sum = h.svc.FullScanAndApply(ctx, "manual", false, false)
	if sum.Message != "boom" {
		t.Fatalf("expected stage1 err message, got %+v", sum)
	}
	h.prober.stage1Err = nil

	// ApplySpecificIP: error, below minPass, success, update error.
	h.prober.singleErr = errors.New("timeout")
	if s := h.svc.ApplySpecificIP(ctx, "7.7.7.7", false); s.Applied || h.svc.Snapshot().State != StateError {
		t.Fatalf("expected error from CheckSingleIP, got %+v", s)
	}
	h.prober.singleErr = nil
	h.prober.singleResult = probe.IPResult{IP: "7.7.7.7", PassedCount: 1, TotalDomains: 2}
	if s := h.svc.ApplySpecificIP(ctx, "7.7.7.7", false); s.Applied || s.Working != 0 {
		t.Fatalf("expected rejection below MinPassedDomains, got %+v", s)
	}
	h.prober.singleResult = goodResult("7.7.7.7")
	h.updateErr = errors.New("disk full")
	if s := h.svc.ApplySpecificIP(ctx, "7.7.7.7", false); !s.Pending || h.svc.Snapshot().State != StateError {
		t.Fatalf("expected pending + StateError on UpdateHosts error, got %+v", s)
	}
	h.updateErr = nil
	h.hostsChanged = false
	if s := h.svc.ApplySpecificIP(ctx, "7.7.7.7", false); !s.Applied || s.HostsChanged {
		t.Fatalf("expected applied without change, got %+v", s)
	}
	if h.flushCalls != 0 {
		t.Fatal("FlushDNS should not run when hostsChanged=false")
	}
}

func TestAutoRestartSkippedWhenSpotifyClosedAndRestartMethod(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) {
		cfg.Watchdog.AutoRestartSpotify = true
	})
	h.spotifyRunning = false
	h.loadedIPs = []string{"3.3.3.3"}
	h.prober.stage1Alive = []string{"3.3.3.3"}
	h.prober.fullResults = []probe.IPResult{goodResult("3.3.3.3")}
	h.svc.FullScanAndApply(context.Background(), "manual", false, false)
	if h.restartCalls != 0 {
		t.Fatal("must not auto-restart Spotify when not running")
	}

	if err := h.svc.RestartSpotify(context.Background()); err != nil || h.restartCalls != 1 {
		t.Fatalf("expected manual restart success, err=%v calls=%d", err, h.restartCalls)
	}
	h.restartErr = errors.New("missing")
	if err := h.svc.RestartSpotify(context.Background()); err == nil {
		t.Fatal("expected manual restart error")
	}
}

func TestRemoveAndRestoreHostsAutoPause(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()

	// Non-admin without UAC fails and does not pause.
	h.isAdmin = false
	if err := h.svc.RemoveHosts(ctx, false); !errors.Is(err, errNeedsAdmin) {
		t.Fatalf("expected errNeedsAdmin, got %v", err)
	}
	if err := h.svc.RestoreHosts(ctx, false); !errors.Is(err, errNeedsAdmin) {
		t.Fatalf("expected errNeedsAdmin, got %v", err)
	}
	if h.svc.Snapshot().ManualPaused {
		t.Fatal("must not pause on failed remove/restore")
	}

	// Non-admin with UAC succeeds and auto-pauses.
	if err := h.svc.RemoveHosts(ctx, true); err != nil {
		t.Fatalf("elevated RemoveHosts failed: %v", err)
	}
	sn := h.svc.Snapshot()
	if !sn.ManualPaused || sn.State != StatePaused || h.elevRemCalls != 1 {
		t.Fatalf("expected paused after RemoveHosts, got %+v", sn)
	}

	// Admin RestoreHosts succeeds, flushes DNS, and auto-pauses when orig backup exists.
	h.svc.SetManualPaused(false)
	h.isAdmin = true
	if err := os.WriteFile(h.svc.origBackupPath(), []byte("127.0.0.1 localhost\n"), 0o600); err != nil {
		t.Fatalf("write orig backup: %v", err)
	}
	if err := h.svc.RestoreHosts(ctx, false); err != nil {
		t.Fatalf("RestoreHosts failed: %v", err)
	}
	sn = h.svc.Snapshot()
	if !sn.ManualPaused || sn.State != StatePaused || h.restoreCalls != 1 || h.flushCalls != 1 {
		t.Fatalf("expected paused + restore + flush, got %+v restore=%d flush=%d", sn, h.restoreCalls, h.flushCalls)
	}
}

func TestCheckForUpdateAndConfigToggles(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()

	h.updateInfo = UpdateInfo{LatestTag: "v2.1.0", ReleaseURL: "https://example.invalid/v2.1.0", Available: true}
	info, err := h.svc.CheckForUpdate(ctx)
	if err != nil || !info.Available {
		t.Fatalf("unexpected CheckForUpdate result: %+v err=%v", info, err)
	}
	if sn := h.svc.Snapshot(); sn.LatestReleaseTag != "v2.1.0" || len(h.notifications) != 1 {
		t.Fatalf("expected tag saved and 1 notification, got %+v notifs=%d", sn, len(h.notifications))
	}
	// Duplicate check for same tag does not re-notify.
	_, _ = h.svc.CheckForUpdate(ctx)
	if len(h.notifications) != 1 {
		t.Fatalf("expected no duplicate update notification, got %d", len(h.notifications))
	}

	// Toggles persist and update snapshot.
	h.svc.SetNotificationsEnabled(false)
	h.svc.SetAutoRestartSpotify(true)
	h.svc.SetWatchdogEnabled(false)
	h.svc.SetWatchdogEnabled(true)
	h.svc.SetManualPaused(true)
	h.svc.SetManualPaused(false)
	if h.saveCfgCalls != 4 {
		t.Fatalf("expected 4 config saves, got %d", h.saveCfgCalls)
	}
	sn := h.svc.Snapshot()
	if sn.NotificationsEnabled || !sn.AutoRestartSpotify || !sn.WatchdogEnabled || sn.ManualPaused {
		t.Fatalf("unexpected toggled snapshot: %+v", sn)
	}
}

func TestWatchdogStartStopWakeAndConcurrentSnapshots(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) {
		cfg.Watchdog.Enabled = false
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Stop before Start is safe.
	h.wd.Stop()
	h.wd.Start(ctx)
	// Idempotent Start.
	h.wd.Start(ctx)

	var readerDone sync.WaitGroup
	var stopReaders atomic.Bool
	for range 4 {
		readerDone.Add(1)
		go func() {
			defer readerDone.Done()
			for !stopReaders.Load() {
				_ = h.svc.Snapshot()
			}
		}()
	}

	// Enabling wakes the loop and executes an immediate check.
	h.svc.SetWatchdogEnabled(true)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.prober.mu.Lock()
		calls := h.prober.lightCalls
		h.prober.mu.Unlock()
		if calls > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.prober.mu.Lock()
	calls := h.prober.lightCalls
	h.prober.mu.Unlock()
	if calls == 0 {
		t.Fatal("expected watchdog loop to run light check after SetWatchdogEnabled(true)")
	}

	stopReaders.Store(true)
	readerDone.Wait()
	h.wd.Stop()
}
