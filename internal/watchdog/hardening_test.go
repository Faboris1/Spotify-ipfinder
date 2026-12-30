package watchdog

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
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

func hasEvent(events []Event, level, substr string) bool {
	for _, ev := range events {
		if ev.Level == level && strings.Contains(ev.Message, substr) {
			return true
		}
	}
	return false
}

func TestLocalLoadFailureSkipsSaveIPsAndEmitsWarnings(t *testing.T) {
	h := newHarness(t, nil)
	var gotEvents []Event
	h.svc.d.OnEvent = func(ev Event) {
		gotEvents = append(gotEvents, ev)
	}
	h.svc.d.LoadIPs = func(string) ([]string, error) {
		return nil, errors.New("ips unreadable")
	}
	h.svc.d.ReadStatus = func(string, string) (hosts.Status, error) {
		return hosts.Status{}, errors.New("hosts unreadable")
	}
	h.svc.d.FetchOnlineIPs = func(context.Context, []string, *http.Client, int) ([]string, []string) {
		return []string{"9.9.9.9"}, []string{"source timeout warning"}
	}
	h.prober.stage1Alive = []string{"9.9.9.9"}
	h.prober.fullResults = []probe.IPResult{goodResult("9.9.9.9")}

	sum := h.svc.FullScanAndApply(context.Background(), "manual", false, false)
	if !sum.Applied {
		t.Fatalf("expected scan to apply online IP, got %+v", sum)
	}
	if h.savedIPsCalls != 0 {
		t.Fatalf("SaveIPs must be skipped when LoadIPs fails, got %d", h.savedIPsCalls)
	}
	if !hasEvent(gotEvents, eventWarn, "ips unreadable") {
		t.Fatalf("missing LoadIPs warning event: %+v", gotEvents)
	}
	if !hasEvent(gotEvents, eventWarn, "hosts unreadable") {
		t.Fatalf("missing ReadStatus warning event: %+v", gotEvents)
	}
	if !hasEvent(gotEvents, eventWarn, "source timeout warning") {
		t.Fatalf("missing FetchOnlineIPs warning event: %+v", gotEvents)
	}
	if !hasEvent(gotEvents, eventWarn, "ips.txt не обновлён") {
		t.Fatalf("missing skipped SaveIPs warning event: %+v", gotEvents)
	}
}

func TestPersistOutputsAndLoadResultsErrorsEmitWarnings(t *testing.T) {
	var initEvents []Event
	cfg := config.Default()
	cfg.MinPassedDomains = 2
	svc := NewService(Deps{
		Config:  cfg,
		DataDir: t.TempDir(),
		Prober:  &fakeProber{stage1Alive: []string{"1.1.1.1"}, fullResults: []probe.IPResult{goodResult("1.1.1.1")}},
		IsAdmin: func() bool { return true },
		FetchOnlineIPs: func(context.Context, []string, *http.Client, int) ([]string, []string) {
			return nil, nil
		},
		FetchSmartCandidates: func(context.Context, *http.Client) ([]string, []string) {
			return nil, nil
		},
		FetchRegionalDomains: func(context.Context, *http.Client) []domains.DomainCheck {
			return nil
		},
		LoadResultsJSON: func(string) (storage.ResultsSnapshot, error) {
			return storage.ResultsSnapshot{}, errors.New("bad results json")
		},
		ReadStatus: func(string, string) (hosts.Status, error) {
			return hosts.Status{}, errors.New("status denied")
		},
		LoadIPs: func(string) ([]string, error) { return []string{"1.1.1.1"}, nil },
		WriteResults: func(string, time.Time, []storage.ResultEntry, int, int) error {
			return errors.New("write res fail")
		},
		SaveResultsJSON: func(string, storage.ResultsSnapshot) error {
			return errors.New("save json fail")
		},
		SaveIPs: func(string, []string, []string, bool) error {
			return errors.New("save ips fail")
		},
		UpdateHosts: func(string, string, string, []string, []string, int, bool) (bool, error) {
			return true, nil
		},
		FlushDNS: func(context.Context) error { return nil },
		OnEvent: func(ev Event) {
			initEvents = append(initEvents, ev)
		},
	})
	if !hasEvent(initEvents, eventWarn, "bad results json") {
		t.Fatalf("expected LoadResultsJSON warning, got %+v", initEvents)
	}
	if !hasEvent(initEvents, eventWarn, "status denied") {
		t.Fatalf("expected ReadStatus warning in NewService, got %+v", initEvents)
	}
	svc.FullScanAndApply(context.Background(), "manual", false, false)
	for _, want := range []string{"write res fail", "save json fail", "save ips fail"} {
		if !hasEvent(initEvents, eventWarn, want) {
			t.Fatalf("expected warning %q, got %+v", want, initEvents)
		}
	}
}

type hookProber struct {
	fakeProber
	onLight    func()
	onInternet func()
}

func (p *hookProber) LightCheck(ctx context.Context, ip string, checks []domains.DomainCheck) (bool, time.Duration) {
	ok, lat := p.fakeProber.LightCheck(ctx, ip, checks)
	if p.onLight != nil {
		p.onLight()
	}
	return ok, lat
}

func (p *hookProber) InternetAvailable(ctx context.Context, urls []string) bool {
	online := p.fakeProber.InternetAvailable(ctx, urls)
	if p.onInternet != nil {
		p.onInternet()
	}
	return online
}

func TestTickTOCTOUPauseMidCheckDoesNotOverwritePaused(t *testing.T) {
	cases := []struct {
		name     string
		lightOK  bool
		online   bool
		pauseAt  string
		failures int
	}{
		{name: "pause_during_pass", lightOK: true, online: true, pauseAt: "light"},
		{name: "pause_during_offline", lightOK: false, online: false, pauseAt: "internet"},
		{name: "pause_during_failure", lightOK: false, online: true, pauseAt: "internet", failures: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			hp := &hookProber{fakeProber: fakeProber{lightOK: tc.lightOK, lightLatency: 10 * time.Millisecond, online: tc.online}}
			if tc.pauseAt == "light" {
				hp.onLight = func() { h.svc.SetManualPaused(true) }
			} else {
				hp.onInternet = func() { h.svc.SetManualPaused(true) }
			}
			h.svc.d.Prober = hp
			h.svc.mu.Lock()
			h.svc.snap.Failures = tc.failures
			h.svc.mu.Unlock()

			h.wd.Tick(context.Background())
			sn := h.svc.Snapshot()
			if sn.State != StatePaused || !sn.ManualPaused {
				t.Fatalf("expected StatePaused preserved, got state=%s paused=%v", sn.State, sn.ManualPaused)
			}
			if hp.stage1Calls != 0 {
				t.Fatalf("must not trigger scan after pause mid-check, stage1Calls=%d", hp.stage1Calls)
			}
		})
	}
}

func TestBusyScanUsesRetryOnFailSecAndCtxCancelGuardsNextCheck(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) {
		cfg.Watchdog.FailThreshold = 1
		cfg.Watchdog.RetryOnFailSec = 15
		cfg.Watchdog.FailedScanCooldownSec = 600
	})
	h.prober.lightOK = false
	h.prober.online = true

	// Hold scanMu to simulate contention.
	h.svc.scanMu.Lock()
	sum := h.svc.FullScanAndApply(context.Background(), "manual", false, false)
	if !sum.Busy {
		h.svc.scanMu.Unlock()
		t.Fatalf("expected Busy=true on FullScanAndApply contention, got %+v", sum)
	}
	if s2 := h.svc.ApplySpecificIP(context.Background(), "1.1.1.1", false); !s2.Busy {
		h.svc.scanMu.Unlock()
		t.Fatalf("expected Busy=true on ApplySpecificIP contention, got %+v", s2)
	}

	now := h.clock.Now()
	h.wd.Tick(context.Background())
	h.svc.scanMu.Unlock()

	wantNext := now.Add(15 * time.Second)
	if got := h.svc.Snapshot().NextCheckAt; !got.Equal(wantNext) {
		t.Fatalf("expected RetryOnFailSec (%v) when busy, got %v", wantNext, got)
	}

	// Cancelled context during FullScanAndApply must not update NextCheckAt.
	ctx, cancel := context.WithCancel(context.Background())
	h.svc.mu.Lock()
	h.svc.snap.NextCheckAt = time.Time{}
	h.svc.mu.Unlock()
	h.prober.stage1Hook = func([]string) { cancel() }
	h.loadedIPs = []string{"2.2.2.2"}
	h.wd.handleFailure(ctx, now)
	if got := h.svc.Snapshot().NextCheckAt; !got.IsZero() {
		t.Fatalf("expected NextCheckAt untouched on cancelled ctx, got %v", got)
	}
}

func TestEndScanRestoresStateAndNoOpApplySkipsSwitchCooldown(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()

	// No-op apply (changed=false) must NOT set lastSwitchOK.
	h.hostsChanged = false
	h.prober.singleResult = goodResult("1.1.1.1")
	sum := h.svc.ApplySpecificIP(ctx, "1.1.1.1", false)
	if !sum.Applied || sum.HostsChanged {
		t.Fatalf("expected no-op applied, got %+v", sum)
	}
	h.svc.mu.Lock()
	lastSwitch := h.svc.lastSwitchOK
	h.svc.mu.Unlock()
	if !lastSwitch.IsZero() {
		t.Fatalf("lastSwitchOK must stay zero when changed=false, got %v", lastSwitch)
	}

	// endScan restores non-StateScanning states cleanly.
	for _, tc := range []struct {
		name    string
		setup   func(*Service)
		want    State
		enabled bool
	}{
		{"disabled", func(s *Service) { s.cfg.Watchdog.Enabled = false }, StatePaused, false},
		{"paused", func(s *Service) { s.snap.ManualPaused = true }, StatePaused, true},
		{"pending", func(s *Service) { s.snap.PendingApply = &PendingApply{IP: "8.8.8.8"} }, StateNeedsApply, true},
		{"error", func(*Service) {}, StateError, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hh := newHarness(t, func(cfg *config.Config) { cfg.Watchdog.Enabled = tc.enabled })
			hh.svc.mu.Lock()
			hh.svc.scanning = true
			hh.svc.snap.State = StateScanning
			hh.svc.snap.StatusText = "Поиск рабочего IP..."
			tc.setup(hh.svc)
			hh.svc.mu.Unlock()
			hh.svc.endScan()
			sn := hh.svc.Snapshot()
			if sn.State != tc.want {
				t.Fatalf("want state %s, got %s", tc.want, sn.State)
			}
			hh.svc.mu.Lock()
			scanning := hh.svc.scanning
			hh.svc.mu.Unlock()
			if scanning {
				t.Fatal("expected scanning cleared by endScan")
			}
		})
	}
}

func TestApplyPendingSetsScanningFlag(t *testing.T) {
	h := newHarness(t, nil)
	var sawScanning bool
	h.svc.mu.Lock()
	h.svc.snap.PendingApply = &PendingApply{
		IP: "8.8.8.8", PassedDomains: []string{"open.spotify.com", "misc.scdn.co"}, PassedCount: 2, TotalDomains: 2,
	}
	h.svc.mu.Unlock()
	h.svc.d.UpdateHosts = func(string, string, string, []string, []string, int, bool) (bool, error) {
		h.svc.mu.Lock()
		sawScanning = h.svc.scanning
		h.svc.mu.Unlock()
		return true, nil
	}
	ok, _ := h.svc.ApplyPending(context.Background())
	if !ok || !sawScanning {
		t.Fatalf("expected ApplyPending ok=%v sawScanning=%v", ok, sawScanning)
	}
	h.svc.mu.Lock()
	stillScanning := h.svc.scanning
	h.svc.mu.Unlock()
	if stillScanning {
		t.Fatal("expected scanning cleared after ApplyPending")
	}
}

func TestRestoreHostsFallbackRemoveHostsAllManagedAndFlushWarn(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) {
		cfg.ExtraCDN = false
	})
	var gotEvents []Event
	var gotManaged []string
	var removeResult bool
	h.svc.d.OnEvent = func(ev Event) { gotEvents = append(gotEvents, ev) }
	h.svc.d.RemoveManagedResult = func(_, _ string, managed []string) (bool, error) {
		gotManaged = slices.Clone(managed)
		h.mu.Lock()
		h.removeCalls++
		h.mu.Unlock()
		return removeResult, h.removeErr
	}
	h.flushErr = errors.New("dns flush failed")

	// RestoreHosts without orig backup falls back to RemoveManagedResult with AllManagedHosts(true).
	removeResult = true
	if err := h.svc.RestoreHosts(context.Background(), false); err != nil {
		t.Fatalf("RestoreHosts fallback failed: %v", err)
	}
	wantAll := domains.AllManagedHosts(true)
	if h.restoreCalls != 0 || h.removeCalls != 1 || !slices.Equal(gotManaged, wantAll) {
		t.Fatalf("unexpected fallback: restore=%d remove=%d managed=%v want=%v", h.restoreCalls, h.removeCalls, gotManaged, wantAll)
	}
	if !hasEvent(gotEvents, eventWarn, "dns flush failed") {
		t.Fatalf("expected FlushDNS warning event on RestoreHosts, got %+v", gotEvents)
	}

	// RemoveHosts uses AllManagedHosts(true) and skips FlushDNS on no-op.
	gotEvents = nil
	gotManaged = nil
	h.flushCalls = 0
	removeResult = false
	h.svc.SetManualPaused(false)
	if err := h.svc.RemoveHosts(context.Background(), false); err != nil {
		t.Fatalf("RemoveHosts no-op failed: %v", err)
	}
	if !slices.Equal(gotManaged, wantAll) || h.flushCalls != 0 {
		t.Fatalf("unexpected RemoveHosts no-op: managed=%v flush=%d", gotManaged, h.flushCalls)
	}

	// RemoveHosts error records eventErr and does not pause.
	gotEvents = nil
	h.svc.SetManualPaused(false)
	h.removeErr = errors.New("remove blocked")
	if err := h.svc.RemoveHosts(context.Background(), false); err == nil {
		t.Fatal("expected RemoveHosts error")
	}
	if h.svc.Snapshot().ManualPaused || !hasEvent(gotEvents, eventErr, "remove blocked") {
		t.Fatalf("expected not paused and eventErr, paused=%v events=%+v", h.svc.Snapshot().ManualPaused, gotEvents)
	}

	// Non-regular backup path (directory) returns error instead of falling back.
	if err := os.Mkdir(h.svc.origBackupPath(), 0o700); err != nil {
		t.Fatalf("mkdir orig backup: %v", err)
	}
	h.removeErr = nil
	beforeRemove := h.removeCalls
	if err := h.svc.RestoreHosts(context.Background(), false); err == nil {
		t.Fatal("expected error when orig backup is not a regular file")
	}
	if h.removeCalls != beforeRemove {
		t.Fatal("must not fall back to RemoveManaged on non-regular orig backup")
	}
}

func TestHandleApplyErrorAtomicAndApplyFlushWarn(t *testing.T) {
	h := newHarness(t, nil)
	var seenStates []State
	var gotEvents []Event
	h.svc.d.OnEvent = func(ev Event) {
		seenStates = append(seenStates, h.svc.Snapshot().State)
		gotEvents = append(gotEvents, ev)
	}
	h.updateErr = errors.New("access denied")
	h.prober.singleResult = goodResult("5.5.5.5")
	sum := h.svc.ApplySpecificIP(context.Background(), "5.5.5.5", false)
	if !sum.Pending || h.svc.Snapshot().State != StateError {
		t.Fatalf("expected pending + StateError, got %+v state=%s", sum, h.svc.Snapshot().State)
	}
	if slices.Contains(seenStates, StateNeedsApply) {
		t.Fatalf("handleApplyError flickered through StateNeedsApply: %v", seenStates)
	}
	if !hasEvent(gotEvents, eventErr, "access denied") || len(h.notifications) == 0 {
		t.Fatalf("expected eventErr + notification, events=%+v notifs=%v", gotEvents, h.notifications)
	}

	// CheckSingleIP error notifies too.
	h.notifications = nil
	h.prober.singleErr = errors.New("probe boom")
	h.svc.ApplySpecificIP(context.Background(), "6.6.6.6", false)
	if len(h.notifications) == 0 {
		t.Fatal("expected notification on CheckSingleIP error")
	}

	// FlushDNS error on applyIP surfaces as eventWarn.
	h.prober.singleErr = nil
	h.updateErr = nil
	h.hostsChanged = true
	h.flushErr = errors.New("flush denied")
	h.svc.ApplySpecificIP(context.Background(), "5.5.5.5", false)
	if !hasEvent(gotEvents, eventWarn, "flush denied") {
		t.Fatalf("expected FlushDNS warning on applyIP, got %+v", gotEvents)
	}
}

func TestConfigCorruptAndPersistConfigSerialization(t *testing.T) {
	// ConfigCorrupt refuses to overwrite config.json.
	h := newHarness(t, nil)
	var gotEvents []Event
	h.svc.d.ConfigCorrupt = true
	h.svc.d.OnEvent = func(ev Event) { gotEvents = append(gotEvents, ev) }
	h.svc.SetAutoRestartSpotify(true)
	if h.saveCfgCalls != 0 {
		t.Fatalf("SaveConfig must not run when ConfigCorrupt=true, got %d", h.saveCfgCalls)
	}
	if !hasEvent(gotEvents, eventWarn, "config.json повреждён") {
		t.Fatalf("expected corrupt config warning event, got %+v", gotEvents)
	}

	// Concurrent toggles serialize and last saved config matches latest state.
	h2 := newHarness(t, nil)
	var savedSeq []config.Config
	var smu sync.Mutex
	h2.svc.d.SaveConfig = func(_ string, cfg config.Config) error {
		time.Sleep(5 * time.Millisecond)
		smu.Lock()
		savedSeq = append(savedSeq, cfg)
		smu.Unlock()
		return nil
	}
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func(v bool) {
			defer wg.Done()
			h2.svc.SetAutoRestartSpotify(v)
		}(i%2 == 0)
	}
	wg.Wait()
	finalSnap := h2.svc.Snapshot()
	smu.Lock()
	last := savedSeq[len(savedSeq)-1]
	smu.Unlock()
	if last.Watchdog.AutoRestartSpotify != finalSnap.AutoRestartSpotify {
		t.Fatalf("stale config persisted: saved=%v snap=%v", last.Watchdog.AutoRestartSpotify, finalSnap.AutoRestartSpotify)
	}
}

func TestOnEventFiresWhenNotificationsDisabledOutsideLock(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) {
		cfg.NotificationsEnabled = false
	})
	var count atomic.Int32
	h.svc.d.OnEvent = func(Event) {
		// Calling Snapshot() must not deadlock (proves s.mu is not held).
		_ = h.svc.Snapshot()
		count.Add(1)
	}
	h.loadedIPs = []string{"4.4.4.4"}
	h.prober.stage1Alive = []string{"4.4.4.4"}
	h.prober.fullResults = []probe.IPResult{goodResult("4.4.4.4")}
	h.svc.FullScanAndApply(context.Background(), "watchdog", false, true)
	if count.Load() == 0 {
		t.Fatal("expected OnEvent called even when NotificationsEnabled=false")
	}
}

func TestSetLanguagePersistenceAndCorruptGuard(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })

	h := newHarness(t, nil)
	var gotEvents []Event
	h.svc.d.OnEvent = func(ev Event) { gotEvents = append(gotEvents, ev) }

	h.svc.SetLanguage(i18n.Lang("EN-US"))
	if i18n.Current() != i18n.LangEN {
		t.Fatalf("expected active lang en, got %s", i18n.Current())
	}
	h.mu.Lock()
	saves := h.saveCfgCalls
	savedLang := h.lastCfg.Language
	updates := len(h.updates)
	h.mu.Unlock()
	if saves != 1 || savedLang != string(i18n.LangEN) || updates == 0 {
		t.Fatalf("unexpected persistence/update: saves=%d lang=%q updates=%d", saves, savedLang, updates)
	}
	if !hasEvent(gotEvents, eventInfo, i18n.Forf(i18n.LangEN, "ui.lang.saved", i18n.DisplayName(i18n.LangEN))) {
		t.Fatalf("expected localized EN language event, got %+v", gotEvents)
	}

	// Unknown language normalizes to RU.
	h.svc.SetLanguage(i18n.Lang("xx"))
	if i18n.Current() != i18n.LangRU || h.lastCfg.Language != string(i18n.LangRU) {
		t.Fatalf("expected unknown lang normalized to ru, active=%s saved=%q", i18n.Current(), h.lastCfg.Language)
	}

	// ConfigCorrupt blocks SaveConfig while still switching active language & emitting warning.
	h2 := newHarness(t, nil)
	var corruptEvents []Event
	h2.svc.d.ConfigCorrupt = true
	h2.svc.d.OnEvent = func(ev Event) { corruptEvents = append(corruptEvents, ev) }
	h2.svc.SetLanguage(i18n.LangEN)
	if h2.saveCfgCalls != 0 {
		t.Fatalf("expected SaveConfig blocked when ConfigCorrupt=true, got %d", h2.saveCfgCalls)
	}
	if i18n.Current() != i18n.LangEN {
		t.Fatalf("expected active lang updated to en even when ConfigCorrupt=true, got %s", i18n.Current())
	}
	if !hasEvent(corruptEvents, eventWarn, i18n.For(i18n.LangEN, "watchdog.event_config_corrupt")) {
		t.Fatalf("expected EN corrupt config warning, got %+v", corruptEvents)
	}
}

func TestToggleLanguageAtomic(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	h := newHarness(t, nil)
	i18n.Set(i18n.LangRU)

	if got := h.svc.ToggleLanguage(); got != i18n.LangEN || i18n.Current() != i18n.LangEN {
		t.Fatalf("first toggle: got=%s current=%s", got, i18n.Current())
	}
	if got := h.svc.ToggleLanguage(); got != i18n.LangRU || i18n.Current() != i18n.LangRU {
		t.Fatalf("second toggle: got=%s current=%s", got, i18n.Current())
	}

	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = h.svc.ToggleLanguage()
		}()
	}
	wg.Wait()
	h.svc.mu.Lock()
	cfgLang := h.svc.cfg.Language
	h.svc.mu.Unlock()
	if cfgLang != string(i18n.Current()) {
		t.Fatalf("concurrent toggle desync: cfg.Language=%q active=%q", cfgLang, i18n.Current())
	}
}

func TestLocalizedStatusEventsAndNotifications(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })

	for _, lang := range []i18n.Lang{i18n.LangRU, i18n.LangEN} {
		t.Run(string(lang), func(t *testing.T) {
			h := newHarness(t, nil)
			i18n.Set(lang)
			var gotEvents []Event
			var gotTitles []string
			var gotMsgs []string
			h.svc.d.OnEvent = func(ev Event) { gotEvents = append(gotEvents, ev) }
			h.svc.d.OnNotify = func(title, msg string) {
				gotTitles = append(gotTitles, title)
				gotMsgs = append(gotMsgs, msg)
			}

			// Initial disabled status in requested language.
			cfg := config.Default()
			cfg.Watchdog.Enabled = false
			disabled := NewService(Deps{
				Config:     cfg,
				Prober:     &fakeProber{},
				IsAdmin:    func() bool { return false },
				ReadStatus: func(string, string) (hosts.Status, error) { return hosts.Status{}, nil },
			})
			if got, want := disabled.Snapshot().StatusText, i18n.For(lang, "watchdog.status_disabled"); got != want {
				t.Fatalf("disabled status: got %q want %q", got, want)
			}

			// Pass -> OK status + recovered event.
			ctx := context.Background()
			h.wd.Tick(ctx)
			wantOK := i18n.Forf(lang, "watchdog.status_ok", "1.1.1.1", 25)
			if got := h.svc.Snapshot().StatusText; got != wantOK {
				t.Fatalf("OK status: got %q want %q", got, wantOK)
			}
			if !hasEvent(gotEvents, eventOK, i18n.Forf(lang, "watchdog.event_recovered", "1.1.1.1")) {
				t.Fatalf("missing recovered event: %+v", gotEvents)
			}

			// Offline -> offline status + offline event.
			h.clock.Advance(60 * time.Second)
			h.prober.lightOK = false
			h.prober.online = false
			h.wd.Tick(ctx)
			if got, want := h.svc.Snapshot().StatusText, i18n.For(lang, "watchdog.status_offline"); got != want {
				t.Fatalf("offline status: got %q want %q", got, want)
			}
			if !hasEvent(gotEvents, eventWarn, i18n.For(lang, "watchdog.event_offline")) {
				t.Fatalf("missing offline event: %+v", gotEvents)
			}

			// Suspect -> suspect status.
			h.clock.Advance(30 * time.Second)
			h.prober.online = true
			h.wd.Tick(ctx)
			if got, want := h.svc.Snapshot().StatusText, i18n.Forf(lang, "watchdog.status_suspect", 1, 3); got != want {
				t.Fatalf("suspect status: got %q want %q", got, want)
			}

			// Pending apply notification title & body.
			h.isAdmin = false
			h.loadedIPs = []string{"4.4.4.4"}
			h.prober.stage1Alive = []string{"4.4.4.4"}
			h.prober.fullResults = []probe.IPResult{goodResult("4.4.4.4")}
			sum := h.svc.FullScanAndApply(ctx, "watchdog", false, true)
			wantNotifyPending := i18n.Forf(lang, "watchdog.notify_pending", "4.4.4.4", 2, 2)
			if sum.Message != i18n.For(lang, "watchdog.msg_needs_admin_confirm") {
				t.Fatalf("pending msg: got %q", sum.Message)
			}
			if !slices.Contains(gotTitles, i18n.For(lang, "watchdog.notify_title")) || !slices.Contains(gotMsgs, wantNotifyPending) {
				t.Fatalf("missing pending notification: titles=%v msgs=%v", gotTitles, gotMsgs)
			}

			// Update notification title & body.
			h.updateInfo = UpdateInfo{LatestTag: "v9.9.9", Available: true}
			if _, err := h.svc.CheckForUpdate(ctx); err != nil {
				t.Fatalf("CheckForUpdate: %v", err)
			}
			wantNotifyUpdate := i18n.Forf(lang, "watchdog.notify_update", "v9.9.9")
			if !slices.Contains(gotMsgs, wantNotifyUpdate) {
				t.Fatalf("missing update notification %q in %v", wantNotifyUpdate, gotMsgs)
			}

			// Localized sentinel error.
			err := h.svc.RemoveHosts(ctx, false)
			if !errors.Is(err, errNeedsAdmin) || err.Error() != i18n.For(lang, "watchdog.err_needs_admin") {
				t.Fatalf("errNeedsAdmin: got %v (%q)", err, err.Error())
			}
		})
	}
}

func TestNonAdminAlreadyMatchesSkipsUACAndPending(t *testing.T) {
	ctx := context.Background()
	for _, allowUAC := range []bool{false, true} {
		h := newHarness(t, nil)
		h.isAdmin = false
		h.loadedIPs = []string{"4.4.4.4"}
		h.prober.stage1Alive = []string{"4.4.4.4"}
		h.prober.fullResults = []probe.IPResult{goodResult("4.4.4.4")}
		h.svc.mu.Lock()
		h.svc.snap.PendingApply = &PendingApply{IP: "9.9.9.9", PassedDomains: []string{"open.spotify.com"}}
		h.svc.mu.Unlock()
		var gotIP string
		var gotManaged []string
		h.svc.d.HostsAlreadyMatches = func(path, ip string, passed, managed []string) bool {
			gotIP = ip
			gotManaged = slices.Clone(managed)
			return path == "fake-hosts" && slices.Equal(passed, []string{"open.spotify.com", "misc.scdn.co"})
		}

		sum := h.svc.FullScanAndApply(ctx, "manual", allowUAC, false)
		if !sum.Applied || sum.HostsChanged || sum.Pending || sum.NeedsAdmin {
			t.Fatalf("allowUAC=%v unexpected summary: %+v", allowUAC, sum)
		}
		if h.elevApplyCalls != 0 || h.updateCalls != 0 {
			t.Fatalf("allowUAC=%v expected no apply calls, elev=%d update=%d", allowUAC, h.elevApplyCalls, h.updateCalls)
		}
		if gotIP != "4.4.4.4" || !slices.Equal(gotManaged, domains.AllManagedHosts(h.svc.cfg.ExtraCDN)) {
			t.Fatalf("allowUAC=%v unexpected match args: ip=%s managed=%v", allowUAC, gotIP, gotManaged)
		}
		if sn := h.svc.Snapshot(); sn.State != StateOK || sn.PendingApply != nil {
			t.Fatalf("allowUAC=%v expected StateOK and cleared PendingApply, got state=%s pending=%+v", allowUAC, sn.State, sn.PendingApply)
		}
	}
}

func TestNonAdminMismatchStillAppliesOrStoresPending(t *testing.T) {
	ctx := context.Background()
	for _, allowUAC := range []bool{false, true} {
		h := newHarness(t, nil)
		h.isAdmin = false
		h.loadedIPs = []string{"4.4.4.4"}
		h.prober.stage1Alive = []string{"4.4.4.4"}
		h.prober.fullResults = []probe.IPResult{goodResult("4.4.4.4")}
		h.svc.d.HostsAlreadyMatches = func(string, string, []string, []string) bool { return false }

		sum := h.svc.FullScanAndApply(ctx, "manual", allowUAC, false)
		if allowUAC {
			if !sum.Applied || h.elevApplyCalls != 1 {
				t.Fatalf("expected ElevatedApply called, sum=%+v elev=%d", sum, h.elevApplyCalls)
			}
			continue
		}
		if !sum.Pending || !sum.NeedsAdmin || h.elevApplyCalls != 0 {
			t.Fatalf("expected PendingApply without UAC, sum=%+v elev=%d", sum, h.elevApplyCalls)
		}
	}
}

func newPendingWatchdogHarness(t *testing.T, ip string, doms []string) *harness {
	t.Helper()
	h := newHarness(t, nil)
	h.svc.mu.Lock()
	h.svc.snap.PendingApply = &PendingApply{IP: ip, PassedDomains: slices.Clone(doms)}
	h.svc.snap.State = StateNeedsApply
	h.svc.mu.Unlock()
	return h
}

func TestWatchdogHandlePassClearsStalePendingApply(t *testing.T) {
	ctx := context.Background()
	pendingDomains := []string{"open.spotify.com", "misc.scdn.co"}

	t.Run("clears_when_ip_and_hosts_match", func(t *testing.T) {
		h := newPendingWatchdogHarness(t, "1.1.1.1", pendingDomains)
		called := false
		h.svc.d.HostsAlreadyMatches = func(_, ip string, passed, _ []string) bool {
			_ = h.svc.Snapshot() // proves svc.mu is not held during file I/O
			called = true
			return ip == "1.1.1.1" && slices.Equal(passed, pendingDomains)
		}
		h.wd.Tick(ctx)
		if sn := h.svc.Snapshot(); !called || sn.State != StateOK || sn.PendingApply != nil {
			t.Fatalf("called=%v state=%s pending=%+v", called, sn.State, sn.PendingApply)
		}
	})
	t.Run("preserves_when_ip_differs", func(t *testing.T) {
		h := newPendingWatchdogHarness(t, "2.2.2.2", pendingDomains)
		h.svc.d.HostsAlreadyMatches = func(string, string, []string, []string) bool {
			t.Fatal("must not check hosts when pending IP differs")
			return true
		}
		h.wd.Tick(ctx)
		if sn := h.svc.Snapshot(); sn.PendingApply == nil || sn.PendingApply.IP != "2.2.2.2" {
			t.Fatalf("expected PendingApply preserved, got %+v", sn.PendingApply)
		}
	})
	t.Run("preserves_when_hosts_mismatch", func(t *testing.T) {
		h := newPendingWatchdogHarness(t, "1.1.1.1", pendingDomains)
		h.svc.d.HostsAlreadyMatches = func(string, string, []string, []string) bool { return false }
		h.wd.Tick(ctx)
		if sn := h.svc.Snapshot(); sn.PendingApply == nil || sn.PendingApply.IP != "1.1.1.1" {
			t.Fatalf("expected PendingApply preserved on mismatch, got %+v", sn.PendingApply)
		}
	})
}

func TestWatchdogHandlePassPreservesReplacedPendingApply(t *testing.T) {
	ctx := context.Background()
	pendingDomains := []string{"open.spotify.com", "misc.scdn.co"}
	h := newPendingWatchdogHarness(t, "1.1.1.1", pendingDomains)
	replaced := []string{"open.spotify.com", "api.spotify.com"}
	h.svc.d.HostsAlreadyMatches = func(string, string, []string, []string) bool {
		h.svc.mu.Lock()
		h.svc.snap.PendingApply = &PendingApply{IP: "1.1.1.1", PassedDomains: replaced}
		h.svc.mu.Unlock()
		return true
	}
	h.wd.Tick(ctx)
	if sn := h.svc.Snapshot(); sn.PendingApply == nil || !slices.Equal(sn.PendingApply.PassedDomains, replaced) {
		t.Fatalf("expected replaced PendingApply preserved, got %+v", sn.PendingApply)
	}
}

type capturingProber struct {
	fakeProber
	lastChecks []domains.DomainCheck
}

func (p *capturingProber) FullCheck(_ context.Context, _ []string, checks []domains.DomainCheck) ([]probe.IPResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fullCalls++
	p.lastChecks = slices.Clone(checks)
	return slices.Clone(p.fullResults), p.fullErr
}

func TestSmartCandidatesMergeAndWarningCap(t *testing.T) {
	h := newHarness(t, nil)
	var events []Event
	h.svc.d.OnEvent = func(ev Event) { events = append(events, ev) }
	h.loadedIPs = []string{"8.8.8.8"}
	h.onlineIPs = []string{"9.9.9.9"}
	h.svc.d.FetchSmartCandidates = func(context.Context, *http.Client) ([]string, []string) {
		return []string{"", "9.9.9.9", "10.0.0.1", "10.0.0.2"}, []string{"", "w1", "w2", "w3", "w4", "w5", "w6", "w7"}
	}
	h.prober.stage1Alive = []string{"10.0.0.1"}
	h.prober.fullResults = []probe.IPResult{goodResult("10.0.0.1")}

	sum := h.svc.FullScanAndApply(context.Background(), "manual", false, false)
	if !sum.Applied {
		t.Fatalf("expected scan success, got %+v", sum)
	}
	wantCands := []string{"8.8.8.8", "1.1.1.1", "9.9.9.9", "10.0.0.1", "10.0.0.2"}
	if !slices.Equal(h.prober.lastStage1IPs, wantCands) {
		t.Fatalf("unexpected merged candidates: got %v want %v", h.prober.lastStage1IPs, wantCands)
	}
	warnCount := 0
	for _, ev := range events {
		if ev.Level == eventWarn && strings.HasPrefix(ev.Message, "w") {
			warnCount++
		}
	}
	if warnCount != 5 {
		t.Fatalf("expected smart warnings capped at 5, got %d (%+v)", warnCount, events)
	}
}

func TestRegionalDomainsMergedIntoFullCheck(t *testing.T) {
	h := newHarness(t, nil)
	cp := &capturingProber{fakeProber: fakeProber{
		stage1Alive: []string{"4.4.4.4"},
		fullResults: []probe.IPResult{goodResult("4.4.4.4")},
	}}
	h.svc.d.Prober = cp
	h.loadedIPs = []string{"4.4.4.4"}
	extraHost := "gew99-spclient.spotify.com"
	h.svc.d.FetchRegionalDomains = func(context.Context, *http.Client) []domains.DomainCheck {
		return []domains.DomainCheck{{Host: extraHost, Path: "/", Method: http.MethodGet, ExpectedCodes: []int{401}, Optional: true}}
	}

	sum := h.svc.FullScanAndApply(context.Background(), "manual", false, false)
	if !sum.Applied {
		t.Fatalf("expected applied, got %+v", sum)
	}
	found := false
	for _, c := range cp.lastChecks {
		if c.Host == extraHost {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected regional host %q merged into FullCheck domains: %+v", extraHost, cp.lastChecks)
	}
}

func TestCoverFallbackSelectionAndOverridesPropagation(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, nil)
	var events []Event
	h.svc.d.OnEvent = func(ev Event) { events = append(events, ev) }
	h.loadedIPs = []string{"1.1.1.1", "2.2.2.2", "3.3.3.3"}
	h.prober.stage1Alive = []string{"1.1.1.1", "2.2.2.2", "3.3.3.3"}
	h.prober.fullResults = []probe.IPResult{
		{IP: "1.1.1.1", PassedDomains: []string{"open.spotify.com", "api.spotify.com"}, PassedCount: 2, TotalDomains: 4, Latency: 10 * time.Millisecond},
		{IP: "2.2.2.2", PassedDomains: []string{"open.spotify.com", "i.scdn.co"}, PassedCount: 2, TotalDomains: 4, Latency: 20 * time.Millisecond},
		{IP: "3.3.3.3", PassedDomains: []string{"open.spotify.com", "misc.scdn.co"}, PassedCount: 2, TotalDomains: 4, Latency: 30 * time.Millisecond},
	}

	var gotOverrides map[string]string
	h.svc.d.UpdateHostsDomainIPs = func(_, _, ip string, _ []string, overrides map[string]string, _ []string, _ int, _ bool) (bool, error) {
		if ip != "1.1.1.1" {
			t.Fatalf("unexpected primary IP %q", ip)
		}
		gotOverrides = maps.Clone(overrides)
		return true, nil
	}

	sum := h.svc.FullScanAndApply(ctx, "manual", false, false)
	if !sum.Applied || sum.BestIP != "1.1.1.1" {
		t.Fatalf("unexpected summary: %+v", sum)
	}
	wantOverrides := map[string]string{"misc.scdn.co": "3.3.3.3", "i.scdn.co": "2.2.2.2"}
	if !maps.Equal(gotOverrides, wantOverrides) {
		t.Fatalf("overrides mismatch: got %v want %v", gotOverrides, wantOverrides)
	}
	if sn := h.svc.Snapshot(); sn.CoverFallbackIP != "3.3.3.3" {
		t.Fatalf("expected CoverFallbackIP=3.3.3.3, got %q", sn.CoverFallbackIP)
	}
	if !hasEvent(events, eventInfo, i18n.Forf(i18n.Current(), "watchdog.event_cover_fallback", "3.3.3.3")) {
		t.Fatalf("expected cover fallback event, got %+v", events)
	}

	// Non-admin pending deep-copy, HostsAlreadyMatchesDomainIPs, and ElevatedApplyDomainIPs.
	h.isAdmin = false
	var elevOverrides map[string]string
	var matchOverrides map[string]string
	h.svc.d.HostsAlreadyMatchesDomainIPs = func(_, _ string, _ []string, overrides map[string]string, _ []string) bool {
		matchOverrides = maps.Clone(overrides)
		return false
	}
	h.svc.d.ElevatedApplyDomainIPs = func(_ context.Context, _ string, _ []string, overrides map[string]string, _ []string) (bool, error) {
		elevOverrides = maps.Clone(overrides)
		return true, nil
	}
	sum = h.svc.FullScanAndApply(ctx, "watchdog", false, false)
	if !sum.Pending || !maps.Equal(matchOverrides, wantOverrides) {
		t.Fatalf("expected pending with matchOverrides=%v, sum=%+v got=%v", wantOverrides, sum, matchOverrides)
	}
	sn := h.svc.Snapshot()
	sn.PendingApply.DomainOverrides["misc.scdn.co"] = "mutated"
	if h.svc.Snapshot().PendingApply.DomainOverrides["misc.scdn.co"] != "3.3.3.3" {
		t.Fatal("Snapshot did not deep copy PendingApply.DomainOverrides")
	}
	if ok, _ := h.svc.ApplyPending(ctx); !ok || !maps.Equal(elevOverrides, wantOverrides) {
		t.Fatalf("ApplyPending overrides mismatch: ok=%v got=%v want=%v", ok, elevOverrides, wantOverrides)
	}

	// Clear CoverFallbackIP when next apply covers both domains directly.
	h.isAdmin = true
	h.prober.fullResults = []probe.IPResult{
		{IP: "4.4.4.4", PassedDomains: []string{"open.spotify.com", "misc.scdn.co", "i.scdn.co"}, PassedCount: 3, TotalDomains: 3},
	}
	h.svc.FullScanAndApply(ctx, "manual", false, false)
	if got := h.svc.Snapshot().CoverFallbackIP; got != "" {
		t.Fatalf("expected CoverFallbackIP cleared, got %q", got)
	}
}

func TestRunManualLightCheckEvents(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	h := newHarness(t, nil)
	i18n.Set(i18n.LangEN)
	var events []Event
	h.svc.d.OnEvent = func(ev Event) { events = append(events, ev) }

	h.prober.lightOK = true
	h.prober.lightLatency = 12 * time.Millisecond
	ok, ip, lat := h.svc.RunManualLightCheck(context.Background())
	if !ok || ip != "1.1.1.1" || lat != 12*time.Millisecond {
		t.Fatalf("unexpected quick ok: ok=%v ip=%q lat=%v", ok, ip, lat)
	}
	if !hasEvent(events, eventOK, i18n.Forf(i18n.LangEN, "watchdog.event_quick_ok", "1.1.1.1", 12)) {
		t.Fatalf("missing quick ok event: %+v", events)
	}

	// DNS fallback when hosts IP is empty.
	h.hostsStatus = hosts.Status{}
	h.prober.lightLatency = 500 * time.Microsecond
	h.svc.RunManualLightCheck(context.Background())
	if !hasEvent(events, eventOK, i18n.Forf(i18n.LangEN, "watchdog.event_quick_ok", "DNS", 1)) {
		t.Fatalf("missing DNS quick ok event: %+v", events)
	}

	h.prober.lightOK = false
	ok, _, _ = h.svc.RunManualLightCheck(context.Background())
	if ok {
		t.Fatal("expected quick check failure")
	}
	if !hasEvent(events, eventWarn, i18n.For(i18n.LangEN, "watchdog.event_quick_fail")) {
		t.Fatalf("missing quick fail event: %+v", events)
	}
}

func TestSetAutoUpdateCheckPersistence(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) {
		cfg.AutoUpdateCheck = true
	})
	if !h.svc.Snapshot().AutoUpdateCheck {
		t.Fatal("expected AutoUpdateCheck=true in initial snapshot")
	}
	h.svc.SetAutoUpdateCheck(false)
	if h.svc.Snapshot().AutoUpdateCheck || h.saveCfgCalls != 1 || h.lastCfg.AutoUpdateCheck {
		t.Fatalf("expected persisted false, snap=%v saves=%d cfg=%v", h.svc.Snapshot().AutoUpdateCheck, h.saveCfgCalls, h.lastCfg.AutoUpdateCheck)
	}
	h.svc.SetAutoUpdateCheck(true)
	if !h.svc.Snapshot().AutoUpdateCheck || h.saveCfgCalls != 2 || !h.lastCfg.AutoUpdateCheck {
		t.Fatalf("expected persisted true, snap=%v saves=%d cfg=%v", h.svc.Snapshot().AutoUpdateCheck, h.saveCfgCalls, h.lastCfg.AutoUpdateCheck)
	}
}

func TestInstantLanguageRelocalizesStatusText(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	h := newHarness(t, nil)
	cases := []struct {
		name   string
		setup  func(*Service)
		wantEN string
		wantRU string
	}{
		{"starting", func(s *Service) { s.snap.State = StateStarting }, i18n.For(i18n.LangEN, "watchdog.status_init"), i18n.For(i18n.LangRU, "watchdog.status_init")},
		{"ok", func(s *Service) { s.snap.State = StateOK; s.snap.ActiveIP = "1.2.3.4"; s.snap.LastPingMs = 17 }, i18n.Forf(i18n.LangEN, "watchdog.status_ok", "1.2.3.4", 17), i18n.Forf(i18n.LangRU, "watchdog.status_ok", "1.2.3.4", 17)},
		{"ok_dns", func(s *Service) { s.snap.State = StateOK; s.snap.ActiveIP = ""; s.snap.LastPingMs = 9 }, i18n.Forf(i18n.LangEN, "watchdog.status_ok", "DNS", 9), i18n.Forf(i18n.LangRU, "watchdog.status_ok", "DNS", 9)},
		{"suspect", func(s *Service) { s.snap.State = StateSuspect; s.snap.Failures = 2; s.snap.FailThreshold = 3 }, i18n.Forf(i18n.LangEN, "watchdog.status_suspect", 2, 3), i18n.Forf(i18n.LangRU, "watchdog.status_suspect", 2, 3)},
		{"offline", func(s *Service) { s.snap.State = StateOffline }, i18n.For(i18n.LangEN, "watchdog.status_offline"), i18n.For(i18n.LangRU, "watchdog.status_offline")},
		{"scanning", func(s *Service) { s.snap.State = StateScanning }, i18n.For(i18n.LangEN, "watchdog.status_scanning"), i18n.For(i18n.LangRU, "watchdog.status_scanning")},
		{"cooldown_fail", func(s *Service) {
			s.snap.State = StateCooldown
			s.snap.StatusText = i18n.For(i18n.LangRU, "watchdog.status_cooldown_fail")
		}, i18n.For(i18n.LangEN, "watchdog.status_cooldown_fail"), i18n.For(i18n.LangRU, "watchdog.status_cooldown_fail")},
		{"cooldown_switch", func(s *Service) {
			s.snap.State = StateCooldown
			s.snap.StatusText = i18n.For(i18n.LangRU, "watchdog.status_cooldown_switch")
		}, i18n.For(i18n.LangEN, "watchdog.status_cooldown_switch"), i18n.For(i18n.LangRU, "watchdog.status_cooldown_switch")},
		{"paused_manual", func(s *Service) { s.cfg.Watchdog.Enabled = true; s.snap.State = StatePaused }, i18n.For(i18n.LangEN, "watchdog.status_paused"), i18n.For(i18n.LangRU, "watchdog.status_paused")},
		{"paused_disabled", func(s *Service) { s.cfg.Watchdog.Enabled = false; s.snap.State = StatePaused }, i18n.For(i18n.LangEN, "watchdog.status_disabled"), i18n.For(i18n.LangRU, "watchdog.status_disabled")},
		{"needs_apply_admin", func(s *Service) {
			s.snap.State = StateNeedsApply
			s.snap.StatusText = i18n.For(i18n.LangRU, "watchdog.status_needs_admin")
		}, i18n.For(i18n.LangEN, "watchdog.status_needs_admin"), i18n.For(i18n.LangRU, "watchdog.status_needs_admin")},
		{"needs_apply_default", func(s *Service) { s.snap.State = StateNeedsApply; s.snap.StatusText = "custom" }, i18n.For(i18n.LangEN, "watchdog.status_pending"), i18n.For(i18n.LangRU, "watchdog.status_pending")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			i18n.Set(i18n.LangRU)
			h.svc.mu.Lock()
			tc.setup(h.svc)
			h.svc.mu.Unlock()
			h.svc.ToggleLanguage()
			if got := h.svc.Snapshot().StatusText; got != tc.wantEN {
				t.Fatalf("after toggle to EN: got %q want %q", got, tc.wantEN)
			}
			h.svc.SetLanguage(i18n.LangRU)
			if got := h.svc.Snapshot().StatusText; got != tc.wantRU {
				t.Fatalf("after SetLanguage RU: got %q want %q", got, tc.wantRU)
			}
		})
	}
}

func TestDomainIPsHelperFallbacks(t *testing.T) {
	h := newHarness(t, nil)
	overrides := map[string]string{"misc.scdn.co": "3.3.3.3"}
	passed := []string{"open.spotify.com"}
	managed := []string{"open.spotify.com", "misc.scdn.co"}

	// Fallback to UpdateHosts / HostsAlreadyMatches / ElevatedApply when DomainIPs variants are nil.
	h.svc.d.UpdateHostsDomainIPs = nil
	h.svc.d.HostsAlreadyMatchesDomainIPs = nil
	h.svc.d.ElevatedApplyDomainIPs = nil
	h.svc.d.HostsAlreadyMatches = func(string, string, []string, []string) bool { return false }
	if changed, err := h.svc.updateHosts("1.1.1.1", passed, overrides, managed, 10, false); err != nil || !changed || h.updateCalls != 1 {
		t.Fatalf("expected UpdateHosts fallback, changed=%v err=%v calls=%d", changed, err, h.updateCalls)
	}
	if _, err := h.svc.elevatedApply(context.Background(), "1.1.1.1", passed, overrides, managed); err != nil || h.elevApplyCalls != 1 {
		t.Fatalf("expected ElevatedApply fallback, err=%v calls=%d", err, h.elevApplyCalls)
	}
	if h.svc.hostsMatches("1.1.1.1", passed, overrides, managed) {
		t.Fatal("expected HostsAlreadyMatches fallback false")
	}

	// Fallback to DomainIPs variants when base variants are nil.
	h.svc.d.UpdateHosts = nil
	h.svc.d.HostsAlreadyMatches = nil
	h.svc.d.ElevatedApply = nil
	var calledUpd, calledMatch, calledElev bool
	h.svc.d.UpdateHostsDomainIPs = func(_, _, _ string, _ []string, _ map[string]string, _ []string, _ int, _ bool) (bool, error) {
		calledUpd = true
		return true, nil
	}
	h.svc.d.HostsAlreadyMatchesDomainIPs = func(_, _ string, _ []string, _ map[string]string, _ []string) bool {
		calledMatch = true
		return true
	}
	h.svc.d.ElevatedApplyDomainIPs = func(context.Context, string, []string, map[string]string, []string) (bool, error) {
		calledElev = true
		return true, nil
	}
	_, _ = h.svc.updateHosts("1.1.1.1", passed, nil, managed, 10, false)
	_, _ = h.svc.elevatedApply(context.Background(), "1.1.1.1", passed, nil, managed)
	_ = h.svc.hostsMatches("1.1.1.1", passed, nil, managed)
	if !calledUpd || !calledMatch || !calledElev {
		t.Fatalf("expected DomainIPs fallbacks called: upd=%v match=%v elev=%v", calledUpd, calledMatch, calledElev)
	}
}
