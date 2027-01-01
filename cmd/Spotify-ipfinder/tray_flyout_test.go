package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/tray"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

func TestSilentFlagValidationAndForwarding(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr bool
		silent  bool
	}{
		{"tray with silent", []string{"--tray", "--silent"}, false, true},
		{"tray without silent", []string{"--tray"}, false, false},
		{"tray with explicit silent false", []string{"--tray", "--silent=false"}, false, false},
		{"silent alone rejected", []string{"--silent"}, true, false},
		{"silent with status rejected", []string{"--status", "--silent"}, true, false},
		{"silent with version rejected", []string{"--version", "--silent"}, true, false},
		{"silent with doctor rejected", []string{"--doctor", "--silent"}, true, false},
	}
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			cfg, err := parseFlags(tc.args, &stderr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %v", tc.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %v: %v", tc.args, err)
			}
			if cfg.Silent != tc.silent {
				t.Fatalf("Silent=%v, want %v", cfg.Silent, tc.silent)
			}
		})
	}

	for _, lang := range []i18n.Lang{i18n.LangRU, i18n.LangEN} {
		i18n.Set(lang)
		var stderr bytes.Buffer
		_, err := parseFlags([]string{"--silent"}, &stderr)
		if err == nil || !strings.Contains(err.Error(), "--silent") || !strings.Contains(err.Error(), "--tray") {
			t.Fatalf("lang=%s unexpected --silent error: %v", lang, err)
		}
		if err.Error() != i18n.T("cli.err.flag_silent_mix") {
			t.Fatalf("lang=%s error=%q want localized %q", lang, err.Error(), i18n.T("cli.err.flag_silent_mix"))
		}
	}

	baseCfg := config{Tray: true, Concurrency: defaultConcurrency, Timeout: defaultTimeout, MinPass: defaultMinPass}
	gotDefault := buildForwardArgs(baseCfg, nil, "--tray")
	if slices.Contains(gotDefault, "--silent") {
		t.Fatalf("unexpected --silent in %v", gotDefault)
	}
	silentCfg := baseCfg
	silentCfg.Silent = true
	gotSilent := buildForwardArgs(silentCfg, map[string]bool{"silent": true}, "--tray")
	if !slices.Contains(gotSilent, "--silent") {
		t.Fatalf("missing --silent in %v", gotSilent)
	}
	gotFalse := buildForwardArgs(baseCfg, map[string]bool{"silent": true}, "--tray")
	if !slices.Contains(gotFalse, "--silent=false") {
		t.Fatalf("missing --silent=false in %v", gotFalse)
	}
}

func TestLaunchTrayFromMenuOmitsSilent(t *testing.T) {
	d, _, _ := newTestDeps(t)
	var gotArgs []string
	d.launchTrayDetached = func(_ string, args []string) error {
		gotArgs = slices.Clone(args)
		return nil
	}
	cfg := config{Silent: true, DataDir: "C:\\data"}
	code, skipPause := launchTrayFromMenu(cfg, map[string]bool{"silent": true}, d)
	if code != 0 || !skipPause {
		t.Fatalf("got code=%d skipPause=%v, want 0,true", code, skipPause)
	}
	if !slices.Contains(gotArgs, "--tray") || slices.Contains(gotArgs, "--silent") || slices.Contains(gotArgs, "--silent=false") {
		t.Fatalf("unexpected tray launch args: %v", gotArgs)
	}
}

func TestTrayAdapterElevateClearsSilent(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)
	d, _, _ := newTestDeps(t)
	var forwarded []string
	d.relaunchWithArgs = func(args []string) error {
		forwarded = slices.Clone(args)
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := config{
		Tray: true, Silent: true, DryRun: true, Lang: "en",
		Concurrency: defaultConcurrency, Timeout: defaultTimeout, MinPass: defaultMinPass,
	}
	svc := newWatchdogService(cfg, appcfg.Default().Normalize(), d, nil, nil, nil)
	a := &trayAdapter{
		ctx: ctx, cancel: cancel, cfg: cfg,
		explicit: map[string]bool{"silent": true, "lang": true},
		svc:      svc, d: d,
	}
	a.Elevate()
	a.closeAndWait()
	if slices.Contains(forwarded, "--silent") || slices.Contains(forwarded, "--silent=false") {
		t.Fatalf("Elevate must omit --silent flags, got %v", forwarded)
	}
	if !slices.Contains(forwarded, "--tray") || !slices.Contains(forwarded, "--from-elevation-restart") {
		t.Fatalf("missing required tray flags in %v", forwarded)
	}
	if !a.cfg.Silent {
		t.Fatal("Elevate should only clear Silent on its local copy")
	}
}

func TestMapWatchdogToTrayExtendedFields(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	nextAt := time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)
	evAt := time.Date(2026, 12, 30, 17, 55, 0, 0, time.UTC)
	history := []int{42, 38, 55}
	snap := watchdog.Snapshot{
		State:                watchdog.StateNeedsApply,
		StatusText:           "pending",
		ActiveIP:             "1.1.1.1",
		DomainCount:          14,
		HasCovers:            true,
		LastPingMs:           38,
		PingHistory:          history,
		NextCheckAt:          nextAt,
		Failures:             2,
		FailThreshold:        3,
		WatchdogEnabled:      true,
		ManualPaused:         false,
		AutoRestartSpotify:   true,
		NotificationsEnabled: true,
		IsAdmin:              false,
		LatestReleaseTag:     "v2.3.0",
		LatestReleaseURL:     "https://example.com/release",
		PendingApply: &watchdog.PendingApply{
			IP:           "8.8.8.8",
			PassedCount:  16,
			TotalDomains: 18,
			Latency:      49 * time.Millisecond,
		},
		Events: []watchdog.Event{
			{At: evAt, Level: "warn", Message: "fallback pending"},
		},
		LastResults: []storage.ResultEntry{
			{IP: "1.1.1.1", PassedCount: 14, TotalDomains: 18, Latency: 38 * time.Millisecond, Working: true, PassedDomains: []string{miscCDNHost}},
			{IP: "9.9.9.9", PassedCount: 2, TotalDomains: 18, LatencyFailed: true, Working: false},
		},
	}

	got := mapWatchdogToTray(snap, true)
	history[0] = 999
	if got.LastPingMs != 38 || !slices.Equal(got.PingHistory, []int{42, 38, 55}) {
		t.Fatalf("ping fields mismatch/aliased: last=%d hist=%v", got.LastPingMs, got.PingHistory)
	}
	if !got.NextCheckAt.Equal(nextAt) || got.Failures != 2 || got.FailThreshold != 3 {
		t.Fatalf("schedule/failure mismatch: %+v", got)
	}
	if got.Version != appVersion || got.Lang != "EN" {
		t.Fatalf("version/lang mismatch: %q %q", got.Version, got.Lang)
	}
	if !got.HasPending || got.PendingIP != "8.8.8.8" || got.PendingPassed != 16 || got.PendingTotal != 18 || got.PendingPingMs != 49 {
		t.Fatalf("pending fields mismatch: %+v", got)
	}
	wantEvents := []tray.Event{{At: evAt, Level: "warn", Message: "fallback pending"}}
	if !reflect.DeepEqual(got.Events, wantEvents) {
		t.Fatalf("events=%+v want %+v", got.Events, wantEvents)
	}
	if len(got.Choices) != 2 || !got.Choices[0].HasCovers || !got.Choices[0].Active || got.Choices[1].PingMs != 0 {
		t.Fatalf("choices mismatch: %+v", got.Choices)
	}

	// Negative pending latency clamps to 0.
	snapNeg := watchdog.Snapshot{PendingApply: &watchdog.PendingApply{IP: "8.8.4.4", Latency: -5 * time.Millisecond}}
	if gotNeg := mapWatchdogToTray(snapNeg, false); gotNeg.PendingPingMs != 0 {
		t.Fatalf("expected PendingPingMs=0 for negative latency, got %d", gotNeg.PendingPingMs)
	}
	if gotEmpty := mapWatchdogToTray(watchdog.Snapshot{}, false); gotEmpty.Events != nil || gotEmpty.Choices != nil || gotEmpty.PingHistory != nil {
		t.Fatalf("expected nil slices for empty snapshot, got %+v", gotEmpty)
	}
}

func TestMapTrayToFlyout(t *testing.T) {
	nextAt := time.Date(2026, 12, 30, 19, 0, 0, 0, time.UTC)
	evAt := time.Date(2026, 12, 30, 18, 59, 0, 0, time.UTC)
	hist := []int{20, 30, 40}
	src := tray.StateSnapshot{
		State:                "ok",
		StatusText:           "healthy",
		ActiveIP:             "1.1.1.1",
		DomainCount:          15,
		HasCovers:            true,
		LastPingMs:           20,
		PingHistory:          hist,
		NextCheckAt:          nextAt,
		Failures:             1,
		FailThreshold:        3,
		WatchdogEnabled:      true,
		ManualPaused:         true,
		AutoRestartSpotify:   true,
		NotificationsEnabled: true,
		AutoUpdateCheck:      true,
		CoverFallbackIP:      "8.8.4.4",
		IsAdmin:              true,
		HasPending:           true,
		PendingIP:            "8.8.8.8",
		PendingPassed:        16,
		PendingTotal:         18,
		PendingPingMs:        33,
		QuickCheckState:      "ok",
		QuickCheckPingMs:     27,
		QuickCheckSeq:        9,
		AutostartInstalled:   true,
		LatestReleaseTag:     "v2.4.0",
		LatestReleaseURL:     "https://example.com/v2.4.0",
		UpdateState:          "downloading",
		UpdateProgress:       64,
		UpdateError:          "none",
		Version:              "2.3.0",
		Lang:                 "RU",
		Events:               []tray.Event{{At: evAt, Level: "info", Message: "ok"}},
		Choices: []tray.IPChoice{
			{IP: "1.1.1.1", Passed: 15, Total: 18, PingMs: 20, Working: true, HasCovers: true, Active: true},
		},
	}

	got := mapTrayToFlyout(src)
	hist[0] = 777
	if got.State != "ok" || got.StatusText != "healthy" || got.ActiveIP != "1.1.1.1" || got.DomainCount != 15 || !got.HasCovers {
		t.Fatalf("core fields mismatch: %+v", got)
	}
	if got.LastPingMs != 20 || !slices.Equal(got.PingHistory, []int{20, 30, 40}) || !got.NextCheckAt.Equal(nextAt) {
		t.Fatalf("telemetry mismatch: %+v", got)
	}
	if got.Failures != 1 || got.FailThreshold != 3 || !got.WatchdogEnabled || !got.ManualPaused || !got.AutoRestartSpotify || !got.NotificationsEnabled || !got.IsAdmin || !got.AutostartInstalled {
		t.Fatalf("flags mismatch: %+v", got)
	}
	if !got.HasPending || got.PendingIP != "8.8.8.8" || got.PendingPassed != 16 || got.PendingTotal != 18 || got.PendingPingMs != 33 {
		t.Fatalf("pending mismatch: %+v", got)
	}
	if got.LatestReleaseTag != "v2.4.0" || got.LatestReleaseURL != "https://example.com/v2.4.0" || got.Version != "2.3.0" || got.Lang != "RU" {
		t.Fatalf("meta mismatch: %+v", got)
	}
	if !got.AutoUpdateCheck || got.CoverFallbackIP != "8.8.4.4" {
		t.Fatalf("v2.3 flags/fallback mismatch: %+v", got)
	}
	if got.QuickCheckState != "ok" || got.QuickCheckPingMs != 27 || got.QuickCheckSeq != 9 {
		t.Fatalf("quick check mismatch: %+v", got)
	}
	if got.UpdateState != "downloading" || got.UpdateProgress != 64 || got.UpdateError != "none" {
		t.Fatalf("update fields mismatch: %+v", got)
	}
	if len(got.Events) != 1 || !got.Events[0].At.Equal(evAt) || got.Events[0].Level != "info" || got.Events[0].Message != "ok" {
		t.Fatalf("events mismatch: %+v", got.Events)
	}
	if len(got.Servers) != 1 || got.Servers[0].IP != "1.1.1.1" || got.Servers[0].Passed != 15 || got.Servers[0].Total != 18 || got.Servers[0].PingMs != 20 || !got.Servers[0].Working || !got.Servers[0].HasCovers || !got.Servers[0].Active {
		t.Fatalf("servers mismatch: %+v", got.Servers)
	}
	if empty := mapTrayToFlyout(tray.StateSnapshot{}); empty.Events != nil || empty.Servers != nil || empty.PingHistory != nil {
		t.Fatalf("expected nil slices for empty tray snapshot, got %+v", empty)
	}
}

func TestBuildFlyoutCallbacksAndFactory(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	d, _, _ := newTestDeps(t)
	var elevated bool
	d.relaunchWithArgs = func([]string) error { elevated = true; return nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := config{DryRun: true, Lang: "ru", Concurrency: 4, Timeout: time.Second, MinPass: 9}
	svc := newWatchdogService(cfg, appcfg.Default().Normalize(), d, nil, nil, nil)
	a := &trayAdapter{ctx: ctx, cancel: cancel, cfg: cfg, svc: svc, d: d}

	cb := buildFlyoutCallbacks(a)
	if cb.Snapshot == nil || cb.OnShown == nil || cb.OnServersShown == nil || cb.ScanNow == nil || cb.ScanOnly == nil || cb.LightCheck == nil || cb.ApplyPending == nil ||
		cb.PickIP == nil || cb.ToggleWatchdog == nil || cb.TogglePause == nil ||
		cb.ToggleAutoRestart == nil || cb.ToggleNotifications == nil || cb.ToggleAutoUpdate == nil ||
		cb.RestartSpotify == nil || cb.RemoveHosts == nil || cb.RestoreHosts == nil ||
		cb.ToggleAutostart == nil || cb.ToggleLanguage == nil || cb.Elevate == nil ||
		cb.CheckUpdate == nil || cb.InstallUpdate == nil || cb.OpenDataDir == nil ||
		cb.OpenLog == nil || cb.Confirm == nil || cb.Quit == nil {
		t.Fatal("expected all flyout callbacks to be wired")
	}

	if snap := cb.Snapshot(); snap.Version != appVersion || !strings.EqualFold(snap.Lang, string(i18n.Current())) {
		t.Fatalf("unexpected callback snapshot: %+v", snap)
	}
	before := a.Snapshot()
	cb.ToggleWatchdog()
	cb.TogglePause()
	cb.ToggleAutoRestart()
	cb.ToggleNotifications()
	cb.ToggleAutoUpdate()
	cb.ToggleLanguage()
	a.wg.Wait()
	afterToggles := a.Snapshot()
	if afterToggles.WatchdogEnabled == before.WatchdogEnabled || afterToggles.ManualPaused == before.ManualPaused ||
		afterToggles.AutoRestartSpotify == before.AutoRestartSpotify || afterToggles.NotificationsEnabled == before.NotificationsEnabled ||
		afterToggles.AutoUpdateCheck == before.AutoUpdateCheck {
		t.Fatalf("expected toggles to flip state: before=%+v after=%+v", before, afterToggles)
	}
	cb.ScanNow()
	cb.LightCheck()
	cb.ApplyPending()
	cb.PickIP("1.1.1.1")
	cb.RestartSpotify()
	cb.RemoveHosts()
	cb.RestoreHosts()
	cb.ToggleAutostart()
	cb.CheckUpdate()
	cb.Elevate()
	a.closeAndWait()
	if !elevated {
		t.Fatal("expected Elevate callback to invoke relaunchWithArgs")
	}
	if newTrayFlyoutFactory(a) == nil {
		t.Fatal("expected non-nil flyout factory")
	}

	// Verify OpenDataDir and OpenLog execute asynchronously via spawn (non-blocking).
	var mu sync.Mutex
	var opened []string
	gate := make(chan struct{})
	d.openTarget = func(target string) error {
		<-gate
		mu.Lock()
		opened = append(opened, target)
		mu.Unlock()
		return nil
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	aAsync := &trayAdapter{ctx: ctx2, cancel: cancel2, cfg: cfg, dataDir: "dir-path", logPath: "log-path", svc: svc, d: d}
	cbAsync := buildFlyoutCallbacks(aAsync)
	cbAsync.OpenDataDir()
	cbAsync.OpenLog()
	close(gate)
	aAsync.closeAndWait()
	if len(opened) != 2 || !slices.Contains(opened, "dir-path") || !slices.Contains(opened, "log-path") {
		t.Fatalf("expected async openTarget calls for dir-path and log-path, got %v", opened)
	}
}

type fakeQuickProber struct {
	ok  bool
	lat time.Duration
}

func (f fakeQuickProber) LightCheck(context.Context, string, []domains.DomainCheck) (bool, time.Duration) {
	return f.ok, f.lat
}
func (fakeQuickProber) InternetAvailable(context.Context, []string) bool { return true }
func (fakeQuickProber) CheckStage1(context.Context, []string) ([]string, error) {
	return nil, nil
}
func (fakeQuickProber) FullCheck(context.Context, []string, []domains.DomainCheck) ([]probe.IPResult, error) {
	return nil, nil
}
func (fakeQuickProber) CheckSingleIP(context.Context, string, []domains.DomainCheck) (probe.IPResult, error) {
	return probe.IPResult{}, nil
}

func TestTrayAdapterLightCheckTransitions(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	d, _, _ := newTestDeps(t)
	cfg := config{DryRun: true, Lang: "en", Concurrency: 4, Timeout: time.Second, MinPass: 9}

	for _, tc := range []struct {
		name      string
		ok        bool
		lat       time.Duration
		wantState string
		wantPing  int
	}{
		{"ok transition", true, 34 * time.Millisecond, "ok", 34},
		{"fail transition", false, 0, "fail", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			svc := watchdog.NewService(watchdog.Deps{
				Config:         appcfg.Default().Normalize(),
				DataDir:        d.baseDir,
				HostsPath:      d.hostsPath,
				Prober:         fakeQuickProber{ok: tc.ok, lat: tc.lat},
				ReadStatus:     d.readStatus,
				LoadIPs:        d.loadIPs,
				IsAdmin:        func() bool { return false },
				SpotifyRunning: func() bool { return false },
				SaveConfig:     func(string, appcfg.Config) error { return nil },
			})
			a := &trayAdapter{ctx: ctx, cancel: cancel, cfg: cfg, svc: svc, d: d}
			a.LightCheck()
			// Immediately after calling LightCheck, quickSeq incremented (either checking or already finished).
			_, _, seq := a.quickStatus()
			if seq < 1 {
				t.Fatalf("expected quickSeq >= 1 immediately, got %d", seq)
			}
			a.closeAndWait()
			snap := a.Snapshot()
			if snap.QuickCheckState != tc.wantState || snap.QuickCheckPingMs != tc.wantPing || snap.QuickCheckSeq < 2 {
				t.Fatalf("unexpected quick check snapshot: state=%q ping=%d seq=%d", snap.QuickCheckState, snap.QuickCheckPingMs, snap.QuickCheckSeq)
			}
			if len(snap.Events) == 0 {
				t.Fatal("expected RunManualLightCheck to record an Activity event")
			}
		})
	}
}

func TestTrayAdapterInstallUpdateFlows(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	makeAdapter := func(t *testing.T, isAdmin bool, hooks trayUpdateHooks) (*trayAdapter, *bool) {
		t.Helper()
		d, _, _ := newTestDeps(t)
		i18n.Set(i18n.LangEN)
		d.isAdmin = func() bool { return isAdmin }
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		cfg := config{Tray: true, Silent: true, DryRun: false, Lang: "en", Concurrency: 4, Timeout: time.Second, MinPass: 9}
		svc := newWatchdogService(cfg, appcfg.Default().Normalize(), d, nil, nil, nil)
		a := &trayAdapter{
			ctx: ctx, cancel: cancel, cfg: cfg, explicit: map[string]bool{"silent": true},
			dataDir: t.TempDir(), svc: svc, d: d, updateHooks: hooks,
		}
		quit := new(bool)
		go func() {
			<-ctx.Done()
			*quit = true
		}()
		return a, quit
	}

	asset := updater.ReleaseAsset{Tag: "v2.4.0", DownloadURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/download/v2.4.0/Spotify-ipfinder.exe", SHA256: strings.Repeat("aa", 32), Size: 100}

	t.Run("direct portable update with secondary applies secondary first and cleans old", func(t *testing.T) {
		secDir := t.TempDir()
		secExe := filepath.Join(secDir, "Spotify-ipfinder.exe")
		if err := os.WriteFile(secExe, []byte("MZ"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(secExe+".old", []byte("OLD"), 0o600); err != nil {
			t.Fatal(err)
		}
		var applyOrder []string
		var stateAtFetch, stateAtDownload, stateAtRelaunch string
		var gotArgs []string
		var a *trayAdapter
		hooks := trayUpdateHooks{
			fetchAsset: func(context.Context, string) (updater.ReleaseAsset, bool, error) {
				stateAtFetch, _, _ = a.updateStatus()
				return asset, true, nil
			},
			downloadVerify: func(_ context.Context, _ updater.ReleaseAsset, dir string, onP func(int64, int64)) (string, error) {
				stateAtDownload, _, _ = a.updateStatus()
				onP(50, 100)
				onP(100, 100)
				p := filepath.Join(dir, ".spotify-ipfinder-update-test.exe.tmp")
				return p, os.WriteFile(p, []byte("MZ"), 0o600)
			},
			applyBinary: func(tgt, _ string, sha string) error {
				if sha != asset.SHA256 {
					t.Errorf("unexpected sha %q", sha)
				}
				applyOrder = append(applyOrder, tgt)
				return nil
			},
			needsElevation:   func(string) bool { return false },
			resolveExe:       func() (string, error) { return `C:\portable\Spotify-ipfinder.exe`, nil },
			secondaryExePath: func() string { return secExe },
			relaunch: func(_ string, args []string) error {
				stateAtRelaunch, _, _ = a.updateStatus()
				gotArgs = slices.Clone(args)
				return nil
			},
		}
		a, _ = makeAdapter(t, true, hooks)
		a.InstallUpdate()
		a.closeAndWait()
		if stateAtFetch != "checking" || stateAtDownload != "downloading" || stateAtRelaunch != "restarting" {
			t.Fatalf("states: fetch=%q download=%q relaunch=%q", stateAtFetch, stateAtDownload, stateAtRelaunch)
		}
		wantOrder := []string{secExe, `C:\portable\Spotify-ipfinder.exe`}
		if !slices.Equal(applyOrder, wantOrder) {
			t.Fatalf("applyOrder = %v, want secondary-first %v", applyOrder, wantOrder)
		}
		if _, err := os.Lstat(secExe + ".old"); !os.IsNotExist(err) {
			t.Fatalf("expected secondary .old cleaned immediately, err=%v", err)
		}
		if slices.Contains(gotArgs, "--silent") || !slices.Contains(gotArgs, "--tray") || !slices.Contains(gotArgs, "--from-elevation-restart") {
			t.Fatalf("unexpected relaunch args: %v", gotArgs)
		}
		if a.ctx.Err() == nil {
			t.Fatal("expected Quit() to cancel adapter context after relaunch")
		}
	})

	t.Run("elevated update with secondary skips local download and sends Contract H request", func(t *testing.T) {
		secDir := t.TempDir()
		secExe := filepath.Join(secDir, "Spotify-ipfinder.exe")
		if err := os.WriteFile(secExe, []byte("MZ"), 0o600); err != nil {
			t.Fatal(err)
		}
		var gotReq elevate.ElevatedUpdateRequest
		var relaunched bool
		hooks := trayUpdateHooks{
			fetchAsset: func(context.Context, string) (updater.ReleaseAsset, bool, error) { return asset, true, nil },
			downloadVerify: func(context.Context, updater.ReleaseAsset, string, func(int64, int64)) (string, error) {
				t.Fatal("elevated update must skip local download")
				return "", nil
			},
			applyBinary: func(string, string, string) error { t.Fatal("must elevate"); return nil },
			needsElevation: func(p string) bool {
				return pathsEqual(p, secExe)
			},
			resolveExe:       func() (string, error) { return `C:\portable\Spotify-ipfinder.exe`, nil },
			secondaryExePath: func() string { return secExe },
			runElevatedUpdate: func(_ context.Context, req elevate.ElevatedUpdateRequest) (elevate.ElevatedResult, error) {
				gotReq = req
				return elevate.ElevatedResult{OK: true, Changed: true}, nil
			},
			relaunch: func(string, []string) error { relaunched = true; return nil },
		}
		a, _ := makeAdapter(t, false, hooks)
		a.InstallUpdate()
		a.closeAndWait()
		if !relaunched || gotReq.TargetExe != `C:\portable\Spotify-ipfinder.exe` ||
			gotReq.SecondaryExe != secExe || gotReq.ExpectedTag != asset.Tag ||
			gotReq.CurrentVer != "v"+appVersion || gotReq.Lang != "en" {
			t.Fatalf("relaunched=%v gotReq=%+v", relaunched, gotReq)
		}
	})

	t.Run("UAC cancel clears state without error or local download", func(t *testing.T) {
		hooks := trayUpdateHooks{
			fetchAsset: func(context.Context, string) (updater.ReleaseAsset, bool, error) { return asset, true, nil },
			downloadVerify: func(context.Context, updater.ReleaseAsset, string, func(int64, int64)) (string, error) {
				t.Fatal("elevated update must skip local download")
				return "", nil
			},
			needsElevation:   func(string) bool { return true },
			resolveExe:       func() (string, error) { return `C:\Program Files\Spotify-ipfinder\Spotify-ipfinder.exe`, nil },
			secondaryExePath: func() string { return "" },
			runElevatedUpdate: func(context.Context, elevate.ElevatedUpdateRequest) (elevate.ElevatedResult, error) {
				return elevate.ElevatedResult{}, elevate.ErrUACCancelled
			},
			relaunch: func(string, []string) error { t.Fatal("must not relaunch on cancel"); return nil },
		}
		a, _ := makeAdapter(t, false, hooks)
		a.InstallUpdate()
		a.closeAndWait()
		st, prog, errMsg := a.updateStatus()
		if st != "" || prog != 0 || errMsg != "" {
			t.Fatalf("expected clean state on UAC cancel, got state=%q prog=%d err=%q", st, prog, errMsg)
		}
	})

	t.Run("timeout cleans up staging temp dir", func(t *testing.T) {
		var stagedDir string
		hooks := trayUpdateHooks{
			fetchAsset: func(context.Context, string) (updater.ReleaseAsset, bool, error) { return asset, true, nil },
			downloadVerify: func(_ context.Context, _ updater.ReleaseAsset, dir string, _ func(int64, int64)) (string, error) {
				stagedDir = dir
				p := filepath.Join(dir, "u.exe.tmp")
				return p, os.WriteFile(p, []byte("MZ"), 0o600)
			},
			applyBinary: func(string, string, string) error {
				return elevate.ErrWaitTimeout
			},
			needsElevation:   func(string) bool { return false },
			resolveExe:       func() (string, error) { return `C:\portable\Spotify-ipfinder.exe`, nil },
			secondaryExePath: func() string { return "" },
		}
		a, _ := makeAdapter(t, false, hooks)
		a.InstallUpdate()
		a.closeAndWait()
		if stagedDir == "" {
			t.Fatal("expected stagedDir captured")
		}
		if _, err := os.Stat(stagedDir); !os.IsNotExist(err) {
			t.Fatalf("expected tmpDir removed on ErrWaitTimeout, stat err=%v", err)
		}
	})

	t.Run("already latest clears state and stale release tag", func(t *testing.T) {
		hooks := trayUpdateHooks{
			fetchAsset: func(context.Context, string) (updater.ReleaseAsset, bool, error) {
				return updater.ReleaseAsset{}, false, nil
			},
		}
		a, _ := makeAdapter(t, false, hooks)
		a.d.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
			return watchdog.UpdateInfo{LatestTag: "v9.9.9", ReleaseURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v9.9.9", Available: true}, nil
		}
		a.svc = newWatchdogService(a.cfg, appcfg.Default().Normalize(), a.d, nil, nil, nil)
		_, _ = a.svc.CheckForUpdate(a.ctx, false)
		if a.svc.Snapshot().LatestReleaseTag != "v9.9.9" {
			t.Fatal("precondition: expected stale LatestReleaseTag set")
		}
		a.InstallUpdate()
		a.closeAndWait()
		st, _, errMsg := a.updateStatus()
		if st != "" || errMsg != "" {
			t.Fatalf("expected clean state when already latest, got state=%q err=%q", st, errMsg)
		}
		if snap := a.svc.Snapshot(); snap.LatestReleaseTag != "" || snap.LatestReleaseURL != "" {
			t.Fatalf("expected stale release tag/url cleared on !avail, got %q %q", snap.LatestReleaseTag, snap.LatestReleaseURL)
		}
	})

	t.Run("fetch error sets error state and records activity event", func(t *testing.T) {
		hooks := trayUpdateHooks{
			fetchAsset: func(context.Context, string) (updater.ReleaseAsset, bool, error) {
				return updater.ReleaseAsset{}, false, errors.New("network down")
			},
		}
		a, _ := makeAdapter(t, false, hooks)
		a.InstallUpdate()
		a.closeAndWait()
		st, _, errMsg := a.updateStatus()
		if st != "error" || !strings.Contains(errMsg, "network down") {
			t.Fatalf("expected error state, got state=%q err=%q", st, errMsg)
		}
		if len(a.svc.Snapshot().Events) == 0 {
			t.Fatal("expected failUpdate to record an Activity error event")
		}
	})

	t.Run("dry-run skips update", func(t *testing.T) {
		hooks := trayUpdateHooks{
			fetchAsset: func(context.Context, string) (updater.ReleaseAsset, bool, error) {
				t.Fatal("dry-run must not fetch update asset")
				return updater.ReleaseAsset{}, false, nil
			},
		}
		a, _ := makeAdapter(t, false, hooks)
		a.cfg.DryRun = true
		a.InstallUpdate()
		a.closeAndWait()
		if st, _, _ := a.updateStatus(); st != "" {
			t.Fatalf("expected empty update state in dry-run, got %q", st)
		}
	})
}

func TestTrayAutoUpdatePollerAndWakeTriggers(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	t.Run("nextErrorPollDelay backoff and rate-limit clamping", func(t *testing.T) {
		now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		cfg := defaultUpdatePollConfig()
		cfg.disableJitter = true

		want := []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 15 * time.Minute}
		streak := 0
		for i, w := range want {
			var delay time.Duration
			delay, streak = nextErrorPollDelay(cfg, updater.ErrReleaseAssetPending, streak, now)
			if delay != w {
				t.Fatalf("step %d: got %v, want %v", i, delay, w)
			}
		}

		// RateLimitError clamped below 15m -> 15m, above 60m -> 60m, in-range preserved.
		dLow, _ := nextErrorPollDelay(cfg, &updater.RateLimitError{StatusCode: 429, RetryAfter: 2 * time.Minute}, 0, now)
		dMid, _ := nextErrorPollDelay(cfg, &updater.RateLimitError{StatusCode: 403, ResetAt: now.Add(25 * time.Minute)}, 0, now)
		dHigh, _ := nextErrorPollDelay(cfg, &updater.RateLimitError{StatusCode: 429, RetryAfter: 3 * time.Hour}, 0, now)
		if dLow != 15*time.Minute || dMid != 25*time.Minute || dHigh != 60*time.Minute {
			t.Fatalf("rate-limit clamping mismatch: low=%v mid=%v high=%v", dLow, dMid, dHigh)
		}
	})

	t.Run("periodic polling retries pending release and detects new version", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		var callNum int
		var mu sync.Mutex
		foundCh := make(chan struct{}, 1)
		d.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
			mu.Lock()
			callNum++
			n := callNum
			mu.Unlock()
			switch n {
			case 1:
				return watchdog.UpdateInfo{}, updater.ErrReleaseAssetPending
			case 2:
				return watchdog.UpdateInfo{Available: false}, nil
			default:
				select {
				case foundCh <- struct{}{}:
				default:
				}
				return watchdog.UpdateInfo{LatestTag: "v2.4.0", ReleaseURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.4.0", Available: true}, nil
			}
		}
		appCfg := appcfg.Default().Normalize()
		appCfg.AutoUpdateCheck = true
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		a, wd := initTrayAdapter(ctx, cancel, config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, nil, appCfg, "", nil, d)
		a.updatePollCfg = updatePollConfig{
			initialDelay:     5 * time.Millisecond,
			pollInterval:     10 * time.Millisecond,
			staleAfter:       20 * time.Millisecond,
			powerResumeDelay: 5 * time.Millisecond,
			backoff:          []time.Duration{5 * time.Millisecond, 10 * time.Millisecond},
			rateLimitMin:     15 * time.Minute,
			rateLimitMax:     60 * time.Minute,
			disableJitter:    true,
		}
		a.spawn(a.runAutoUpdateLoop)

		select {
		case <-foundCh:
		case <-time.After(2 * time.Second):
			t.Fatal("poller did not retry and detect v2.4.0")
		}
		cancel()
		wd.Stop()
		a.closeAndWait()
		if got := a.svc.Snapshot().LatestReleaseTag; got != "v2.4.0" {
			t.Fatalf("LatestReleaseTag = %q, want v2.4.0", got)
		}
	})

	t.Run("ToggleAutoUpdate ON, OnShown, and OnPowerResume wake poller", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		var nowMu sync.Mutex
		d.now = func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return now
		}
		checked := make(chan int, 10)
		var count int
		d.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
			nowMu.Lock()
			count++
			n := count
			nowMu.Unlock()
			checked <- n
			return watchdog.UpdateInfo{Available: false}, nil
		}
		appCfg := appcfg.Default().Normalize()
		appCfg.AutoUpdateCheck = false
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		a, wd := initTrayAdapter(ctx, cancel, config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, nil, appCfg, "", nil, d)
		a.updatePollCfg = updatePollConfig{
			initialDelay:     time.Hour,
			pollInterval:     time.Hour,
			staleAfter:       5 * time.Minute,
			powerResumeDelay: 10 * time.Millisecond,
			backoff:          []time.Duration{time.Hour},
			rateLimitMin:     15 * time.Minute,
			rateLimitMax:     60 * time.Minute,
			disableJitter:    true,
		}
		a.spawn(a.runAutoUpdateLoop)

		waitPollRecorded := func(want time.Time) {
			t.Helper()
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				a.updatePollMu.Lock()
				done := !a.updatePollInFlight && a.lastUpdateCheckAt.Equal(want)
				a.updatePollMu.Unlock()
				if done {
					return
				}
				time.Sleep(time.Millisecond)
			}
			t.Fatalf("timed out waiting for auto-update poll timestamp %v", want)
		}

		// Toggle ON wakes immediately.
		t0 := now
		a.ToggleAutoUpdate()
		select {
		case n := <-checked:
			if n != 1 {
				t.Fatalf("expected check #1 on toggle ON, got %d", n)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ToggleAutoUpdate ON did not wake update poller")
		}
		waitPollRecorded(t0)

		// In-flight poll suppresses redundant stale wakes.
		a.setUpdatePollInFlight(true)
		if a.shouldWakeForStaleUpdate(a.svc.Snapshot(), t0.Add(6*time.Minute), 5*time.Minute) {
			t.Fatal("shouldWakeForStaleUpdate must return false while a poll is in flight")
		}
		a.setUpdatePollInFlight(false)

		// Fresh (<5m) OnShown must NOT wake.
		a.onFlyoutShown()
		// Advance clock past 5m -> OnShown MUST wake!
		nowMu.Lock()
		now = now.Add(6 * time.Minute)
		t1 := now
		nowMu.Unlock()
		a.onFlyoutShown()
		select {
		case n := <-checked:
			if n != 2 {
				t.Fatalf("expected check #2 on stale OnShown, got %d", n)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("stale OnShown did not wake update poller")
		}
		waitPollRecorded(t1)

		// Advance clock past 5m -> coalesced OnPowerResume wakes once after settle delay.
		nowMu.Lock()
		now = now.Add(6 * time.Minute)
		t2 := now
		nowMu.Unlock()
		a.onPowerResume()
		a.onPowerResume()
		select {
		case n := <-checked:
			if n != 3 {
				t.Fatalf("expected check #3 on stale OnPowerResume, got %d", n)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("stale OnPowerResume did not wake update poller")
		}
		waitPollRecorded(t2)

		cancel()
		wd.Stop()
		a.closeAndWait()
	})

	t.Run("rate-limit suppresses stale OnShown wake until window expires", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
		var nowMu sync.Mutex
		d.now = func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return now
		}
		var checkErr error = &updater.RateLimitError{StatusCode: 429, RetryAfter: 20 * time.Minute}
		d.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
			nowMu.Lock()
			e := checkErr
			nowMu.Unlock()
			if e != nil {
				return watchdog.UpdateInfo{}, e
			}
			return watchdog.UpdateInfo{Available: false}, nil
		}
		appCfg := appcfg.Default().Normalize()
		appCfg.AutoUpdateCheck = true
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		a, wd := initTrayAdapter(ctx, cancel, config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, nil, appCfg, "", nil, d)
		defer func() {
			cancel()
			wd.Stop()
			a.closeAndWait()
		}()

		a.CheckUpdate()
		a.wg.Wait()
		snap := a.svc.Snapshot()
		if a.shouldWakeForStaleUpdate(snap, now.Add(1*time.Minute), 5*time.Minute) {
			t.Fatal("shouldWakeForStaleUpdate must return false during rate-limit window (+1m)")
		}
		if a.shouldWakeForStaleUpdate(snap, now.Add(19*time.Minute), 5*time.Minute) {
			t.Fatal("shouldWakeForStaleUpdate must return false during rate-limit window (+19m)")
		}
		if !a.shouldWakeForStaleUpdate(snap, now.Add(20*time.Minute), 5*time.Minute) {
			t.Fatal("shouldWakeForStaleUpdate must return true once rate-limit window expires (+20m)")
		}

		// Successful check clears rateLimitedUntil.
		nowMu.Lock()
		checkErr = nil
		now = now.Add(2 * time.Minute)
		nowMu.Unlock()
		a.CheckUpdate()
		a.wg.Wait()
		snap = a.svc.Snapshot()
		if a.shouldWakeForStaleUpdate(snap, now.Add(1*time.Minute), 5*time.Minute) {
			t.Fatal("fresh check after recovery must not wake")
		}
		if !a.shouldWakeForStaleUpdate(snap, now.Add(6*time.Minute), 5*time.Minute) {
			t.Fatal("stale check after recovery must wake")
		}
	})

	t.Run("cleanupOldBinaryWithRetry removes .old file", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "Spotify-ipfinder.exe")
		old := exe + ".old"
		if err := os.WriteFile(old, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		cleanupOldBinaryWithRetry(context.Background(), exe, 5, time.Millisecond)
		if _, err := os.Lstat(old); !os.IsNotExist(err) {
			t.Fatalf("expected .old removed, err=%v", err)
		}
	})
}
