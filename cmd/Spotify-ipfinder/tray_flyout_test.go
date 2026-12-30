package main

import (
	"bytes"
	"context"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/tray"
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
		IsAdmin:              true,
		HasPending:           true,
		PendingIP:            "8.8.8.8",
		PendingPassed:        16,
		PendingTotal:         18,
		PendingPingMs:        33,
		AutostartInstalled:   true,
		LatestReleaseTag:     "v2.4.0",
		LatestReleaseURL:     "https://example.com/v2.4.0",
		Version:              "2.2.0",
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
	if got.LatestReleaseTag != "v2.4.0" || got.LatestReleaseURL != "https://example.com/v2.4.0" || got.Version != "2.2.0" || got.Lang != "RU" {
		t.Fatalf("meta mismatch: %+v", got)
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
	if cb.Snapshot == nil || cb.ScanNow == nil || cb.LightCheck == nil || cb.ApplyPending == nil ||
		cb.PickIP == nil || cb.ToggleWatchdog == nil || cb.TogglePause == nil ||
		cb.ToggleAutoRestart == nil || cb.ToggleNotifications == nil || cb.RestartSpotify == nil ||
		cb.RemoveHosts == nil || cb.RestoreHosts == nil || cb.ToggleAutostart == nil ||
		cb.ToggleLanguage == nil || cb.Elevate == nil || cb.CheckUpdate == nil ||
		cb.OpenDataDir == nil || cb.OpenLog == nil || cb.Confirm == nil || cb.Quit == nil {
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
	cb.ToggleLanguage()
	after := a.Snapshot()
	if after.WatchdogEnabled == before.WatchdogEnabled || after.ManualPaused == before.ManualPaused ||
		after.AutoRestartSpotify == before.AutoRestartSpotify || after.NotificationsEnabled == before.NotificationsEnabled {
		t.Fatalf("expected toggles to flip state: before=%+v after=%+v", before, after)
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
