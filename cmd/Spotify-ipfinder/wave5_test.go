package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

func TestC1_HomeMenuTUIRawStdinEndToEnd(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	d, _, _ := newTestDeps(t)
	d.isInputTTY = func() bool { return true }
	d.theme = ui.Theme{Color: true, Animate: true}
	d.isAdmin = func() bool { return true }
	d.spotifyRunning = func() bool { return true }
	d.explicitLang = true
	rawIn := strings.NewReader("\n")
	d.stdin = rawIn
	menuCalls := 0
	d.runMenu = func(_ context.Context, in io.Reader, _ io.Writer, _ ui.Theme, _, _, _ string, _ []ui.MenuItem) (string, error) {
		menuCalls++
		if in != rawIn {
			t.Fatalf("runMenu got %T, want raw stdin", in)
		}
		if menuCalls == 1 {
			return "4", nil
		}
		return "1", nil
	}
	var selectCalled, confirmCalled bool
	d.runSelectIP = func(_ context.Context, in io.Reader, _ io.Writer, _ ui.Theme, _ []ui.TableRow, _ int) (int, error) {
		selectCalled = true
		if _, isBuf := in.(*bufio.Reader); isBuf || in != rawIn {
			t.Fatalf("C-1 regression: runSelectIP received %T instead of raw stdin", in)
		}
		return 0, nil
	}
	d.runConfirm = func(_ context.Context, in io.Reader, _ io.Writer, _ ui.Theme, _ string, _ bool) (bool, error) {
		confirmCalled = true
		if _, isBuf := in.(*bufio.Reader); isBuf || in != rawIn {
			t.Fatalf("C-1 regression: runConfirm received %T instead of raw stdin", in)
		}
		return false, nil
	}
	d.checkStage1 = func(context.Context, []string, func(int, int, int)) ([]string, error) {
		return []string{"1.1.1.1"}, nil
	}
	d.fullCheck = func(context.Context, []string, []domains.DomainCheck, func(int, int)) ([]probe.IPResult, error) {
		return []probe.IPResult{{IP: "1.1.1.1", PassedCount: 10, TotalDomains: 18, PassedDomains: []string{"open.spotify.com"}}}, nil
	}
	d.updateHostsOpts = func(string, string, string, []string, []string, int, bool) (bool, error) {
		return true, nil
	}

	appCfg := appcfg.Default().Normalize()
	appCfg.Language = "en"
	code, _ := runHomeMenu(context.Background(), config{Concurrency: 4, Timeout: time.Second, MinPass: 1, Lang: "en"}, map[string]bool{"lang": true}, appCfg, d)
	if code != 0 || !selectCalled || !confirmCalled {
		t.Fatalf("code=%d selectCalled=%v confirmCalled=%v", code, selectCalled, confirmCalled)
	}
}

func TestH1_ElevatedHandlersRejectInvalidPathBeforeReadJSON(t *testing.T) {
	badPaths := []string{
		"",
		"   ",
		"relative/req.json",
		`\\attacker.example\share\req.json`,
		`//attacker.example/share/req.json`,
	}
	for _, p := range badPaths {
		var readCalled bool
		var stderr bytes.Buffer
		ed := elevatedDeps{
			readJSON: func(string, int64, any) error {
				readCalled = true
				return errors.New("readJSON must not be called for invalid reqPath")
			},
			stderr: &stderr,
		}
		if code := handleElevatedApplyWith(context.Background(), p, ed); code != 1 || readCalled {
			t.Fatalf("apply(%q): code=%d readCalled=%v", p, code, readCalled)
		}
		if code := handleElevatedRemoveWith(context.Background(), p, ed); code != 1 || readCalled {
			t.Fatalf("remove(%q): code=%d readCalled=%v", p, code, readCalled)
		}
		if code := handleElevatedRestoreWith(context.Background(), p, ed); code != 1 || readCalled {
			t.Fatalf("restore(%q): code=%d readCalled=%v", p, code, readCalled)
		}
		if code := handleElevatedUpdateWith(context.Background(), p, ed); code != 1 || readCalled {
			t.Fatalf("update(%q): code=%d readCalled=%v", p, code, readCalled)
		}
	}
}

func TestH2_ShouldHideConsoleAndValueFlags(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{"tray", []string{"--tray"}, true},
		{"tray single dash", []string{"-tray"}, true},
		{"tray=true", []string{"--tray=true"}, true},
		{"tray=false", []string{"--tray=false"}, false},
		{"-tray=false", []string{"-tray=false"}, false},
		{"after double dash", []string{"--", "--tray"}, false},
		{"value of data-dir", []string{"--data-dir", "--tray"}, false},
		{"elevated value of data-dir", []string{"--data-dir", "--elevated-apply"}, false},
		{"real elevated after data-dir", []string{"--data-dir", `C:\d`, "--elevated-apply", `C:\r.json`}, true},
		{"tray=false then tray=true", []string{"--tray=false", "--tray=true"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldHideConsole(tc.args); got != tc.want {
				t.Fatalf("shouldHideConsole(%v) = %v; want %v", tc.args, got, tc.want)
			}
		})
	}
	if isElevatedArgs([]string{"--data-dir", "--elevated-apply"}) {
		t.Fatal("isElevatedArgs matched value of --data-dir")
	}
	if isElevatedArgs([]string{"--", "--elevated-apply"}) {
		t.Fatal("isElevatedArgs matched arg after --")
	}
	if !isElevatedArgs([]string{"--elevated-update", `C:\r.json`}) {
		t.Fatal("isElevatedArgs missed --elevated-update")
	}
}

func TestH3_TrayElevateForwardsResolvedDataDir(t *testing.T) {
	d, _, _ := newTestDeps(t)
	var gotArgs []string
	d.relaunchWithArgs = func(args []string) error {
		gotArgs = slices.Clone(args)
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dataDir := t.TempDir()
	a := &trayAdapter{
		ctx: ctx, cancel: cancel, dataDir: dataDir,
		cfg: config{Tray: true, Silent: true, Concurrency: defaultConcurrency, Timeout: defaultTimeout, MinPass: defaultMinPass},
		d:   d,
	}
	a.Elevate()
	a.closeAndWait()
	idx := slices.Index(gotArgs, "--data-dir")
	if idx < 0 || idx+1 >= len(gotArgs) || gotArgs[idx+1] != dataDir {
		t.Fatalf("expected --data-dir %q forwarded, got %v", dataDir, gotArgs)
	}
	if slices.Contains(gotArgs, "--silent") {
		t.Fatalf("expected --silent stripped on elevate, got %v", gotArgs)
	}

	// UNC dataDir must NOT be forwarded.
	aUNC := &trayAdapter{
		ctx: ctx, cancel: cancel, dataDir: `\\server\share\data`,
		cfg: config{Tray: true, Concurrency: defaultConcurrency, Timeout: defaultTimeout, MinPass: defaultMinPass},
		d:   d,
	}
	if args := aUNC.forwardTrayArgs(); slices.Contains(args, "--data-dir") {
		t.Fatalf("expected UNC dataDir omitted, got %v", args)
	}
}

func TestM4_FlagsConflictsAndExtractLastValue(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	invalidCases := [][]string{
		{"--elevated-apply", `C:\req.json`, "--dry-run"},
		{"--elevated-apply", `C:\req.json`, "--tray"},
		{"--elevated-remove", `C:\req.json`, "--auto"},
		{"--elevated-update", `C:\req.json`, "--silent"},
		{"--restart-spotify", "--status"},
		{"--restart-spotify", "--check"},
		{"--restart-spotify", "--tray"},
		{"--restart-spotify", "--watch"},
		{"--restart-spotify", "--autostart", "install"},
	}
	for _, args := range invalidCases {
		if _, _, err := parseFlagsRaw(args, io.Discard); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
	if err := validateMinPass(config{Tray: true, Concurrency: 4, Timeout: time.Second, MinPass: 99}); err == nil {
		t.Fatal("expected --tray --min-pass 99 to fail validateMinPass")
	}
	if err := validateMinPass(config{Watch: true, Concurrency: 4, Timeout: time.Second, MinPass: 99}); err == nil {
		t.Fatal("expected --watch --min-pass 99 to fail validateMinPass")
	}
	if got, ok := extractFlagValue([]string{"--lang", "ru", "--lang=en"}, "lang"); !ok || got != "en" {
		t.Fatalf("extractFlagValue last = (%q, %v); want (en, true)", got, ok)
	}
	if got, ok := extractFlagValue([]string{"--data-dir", "--lang", "--lang", "en"}, "lang"); !ok || got != "en" {
		t.Fatalf("extractFlagValue skipped value flag = (%q, %v); want (en, true)", got, ok)
	}
	if got, ok := extractFlagValue([]string{"--lang", "en", "--", "--lang", "ru"}, "lang"); !ok || got != "en" {
		t.Fatalf("extractFlagValue stopped at -- = (%q, %v); want (en, true)", got, ok)
	}
}

func TestM10_RateLimitOnlyPanicClearAndCancelBeforeRelaunch(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	t.Run("ordinary error does not set rateLimitedUntil", func(t *testing.T) {
		a := &trayAdapter{}
		now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
		a.recordPollResult(now, errors.New("dns blip"), 15*time.Minute)
		if !a.rateLimitedUntil.IsZero() {
			t.Fatalf("rateLimitedUntil must stay zero on non-RL error, got %v", a.rateLimitedUntil)
		}
		a.updatePollCfg = defaultUpdatePollConfig()
		a.updatePollCfg.disableJitter = true
		snap := watchdog.Snapshot{AutoUpdateCheck: true}
		if a.shouldWakeForStaleUpdate(snap, now.Add(10*time.Second), 5*time.Minute) {
			t.Fatal("must respect 30s error backoff before expiring")
		}
		if !a.shouldWakeForStaleUpdate(snap, now.Add(30*time.Second), 5*time.Minute) {
			t.Fatal("must wake at 30s after ordinary error (not blocked for 15m)")
		}
		rlErr := &updater.RateLimitError{StatusCode: 429, RetryAfter: 20 * time.Minute}
		a.recordPollResult(now, rlErr, 20*time.Minute)
		if a.rateLimitedUntil != now.Add(20*time.Minute) {
			t.Fatalf("rateLimitedUntil=%v, want %v", a.rateLimitedUntil, now.Add(20*time.Minute))
		}
	})

	t.Run("panic in executeOneAutoPoll clears updatePollInFlight", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
			panic("boom")
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cfg := config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}
		svc := newWatchdogService(cfg, appcfg.Default().Normalize(), d, nil, nil, nil)
		a := &trayAdapter{ctx: ctx, cancel: cancel, cfg: cfg, svc: svc, d: d, updatePollInFlight: true}
		func() {
			defer func() { _ = recover() }()
			a.executeOneAutoPoll(defaultUpdatePollConfig(), 0)
		}()
		a.updatePollMu.Lock()
		inFlight := a.updatePollInFlight
		a.updatePollMu.Unlock()
		if inFlight {
			t.Fatal("updatePollInFlight must be cleared even after panic")
		}
	})

	t.Run("runInstallUpdate skips relaunch when ctx canceled", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.isAdmin = func() bool { return true }
		ctx, cancel := context.WithCancel(context.Background())
		cfg := config{Tray: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}
		svc := newWatchdogService(cfg, appcfg.Default().Normalize(), d, nil, nil, nil)
		var relaunched atomic.Bool
		asset := updater.ReleaseAsset{
			Tag:         "v2.4.0",
			DownloadURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/download/v2.4.0/Spotify-ipfinder.exe",
			SHA256:      strings.Repeat("ab", 32),
			Size:        100,
		}
		a := &trayAdapter{
			ctx: ctx, cancel: cancel, cfg: cfg, dataDir: t.TempDir(), svc: svc, d: d,
			updateHooks: trayUpdateHooks{
				fetchAsset: func(context.Context, string) (updater.ReleaseAsset, bool, error) { return asset, true, nil },
				downloadVerify: func(_ context.Context, _ updater.ReleaseAsset, dir string, _ func(int64, int64)) (string, error) {
					p := filepath.Join(dir, "u.tmp")
					_ = os.WriteFile(p, []byte("MZ"), 0o600)
					return p, nil
				},
				applyBinary: func(string, string, string) error {
					cancel()
					return nil
				},
				needsElevation:   func(string) bool { return false },
				relaunch:         func(string, []string) error { relaunched.Store(true); return nil },
				resolveExe:       func() (string, error) { return `C:\app\Spotify-ipfinder.exe`, nil },
				secondaryExePath: func() string { return "" },
			},
		}
		a.updateBusy.Store(true)
		a.runInstallUpdate()
		if relaunched.Load() {
			t.Fatal("relaunch must not run when ctx was canceled before relaunch")
		}
	})
}

func TestM9_PingRefreshLoopSkipsWhenPausedOrDisabled(t *testing.T) {
	d, _, _ := newTestDeps(t)
	var calls atomic.Int32
	d.prober = &wave5PingProber{onPing: func() { calls.Add(1) }}
	appCfg := appcfg.Default().Normalize()
	appCfg.Watchdog.Enabled = false
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := config{Tray: true, DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}
	svc := newWatchdogService(cfg, appCfg, d, nil, nil, nil)
	a := &trayAdapter{
		ctx: ctx, cancel: cancel, cfg: cfg, svc: svc, d: d,
		pingPollCfg: pingPollConfig{bgInterval: 5 * time.Millisecond, bgMinAge: time.Millisecond, openMinAge: time.Millisecond},
	}
	a.spawnQuiet(a.runPingRefreshLoop)
	// Wait a few ticks using a timer, verify zero ping calls while disabled.
	timer := time.NewTimer(25 * time.Millisecond)
	<-timer.C
	cancel()
	a.closeAndWait()
	if calls.Load() != 0 {
		t.Fatalf("expected 0 background ping calls when watchdog disabled, got %d", calls.Load())
	}
}

type wave5PingProber struct {
	onPing func()
}

func (p *wave5PingProber) CheckStage1(context.Context, []string) ([]string, error) {
	return nil, nil
}
func (p *wave5PingProber) FullCheck(context.Context, []string, []domains.DomainCheck) ([]probe.IPResult, error) {
	return nil, nil
}
func (p *wave5PingProber) LightCheck(context.Context, string, []domains.DomainCheck) (bool, time.Duration) {
	if p.onPing != nil {
		p.onPing()
	}
	return true, 10 * time.Millisecond
}
func (p *wave5PingProber) InternetAvailable(context.Context, []string) bool { return true }
func (p *wave5PingProber) CheckSingleIP(context.Context, string, []domains.DomainCheck) (probe.IPResult, error) {
	return probe.IPResult{}, nil
}

func TestM3_ElevatedUpdateErrorsAndStagingCleanup(t *testing.T) {
	dir := t.TempDir()
	targetExe := filepath.Join(dir, "Spotify-ipfinder.exe")
	secExe := filepath.Join(dir, "Secondary.exe")
	for _, f := range []string{targetExe, secExe} {
		if err := os.WriteFile(f, []byte("MZ"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ed := elevatedDeps{
		executablePath:      func() (string, error) { return targetExe, nil },
		allowedSecondaryExe: secExe,
		fetchAsset: func(context.Context, string) (updater.ReleaseAsset, bool, error) {
			return updater.ReleaseAsset{}, false, nil
		},
		downloadVerify: func(context.Context, updater.ReleaseAsset, string, func(int64, int64)) (string, error) {
			return "", nil
		},
		applyBinary: func(string, string, string) error { return nil },
	}
	err := validateUpdateRequest(elevate.ElevatedUpdateRequest{TargetExe: targetExe, CurrentVer: "v1.0\nbad"}, ed)
	if err == nil || !strings.Contains(err.Error(), "current_ver") {
		t.Fatalf("expected current_ver reported in error, got %v", err)
	}

	// SecondaryExe.old must NOT be cleaned when TargetExe apply fails.
	var cleaned []string
	ed.cleanupOldBinary = func(p string) { cleaned = append(cleaned, p) }
	ed.fetchAsset = func(context.Context, string) (updater.ReleaseAsset, bool, error) {
		return updater.ReleaseAsset{Tag: "v2.4.0", SHA256: strings.Repeat("aa", 32)}, true, nil
	}
	ed.downloadVerify = func(_ context.Context, _ updater.ReleaseAsset, stageDir string, _ func(int64, int64)) (string, error) {
		p := filepath.Join(stageDir, "u.tmp")
		return p, os.WriteFile(p, []byte("MZ"), 0o600)
	}
	ed.applyBinary = func(tgt, _, _ string) error {
		if pathsEqual(tgt, targetExe) {
			return errors.New("av lock")
		}
		return nil
	}
	ed.protectedBackupDir = filepath.Join(dir, "backup")
	ed.ensureAdminOnlyDir = func(p string) error { return os.MkdirAll(p, 0o700) }
	if _, _, err := executeElevatedSelfUpdate(context.Background(), elevate.ElevatedUpdateRequest{
		TargetExe: targetExe, SecondaryExe: secExe, ExpectedTag: "v2.4.0",
	}, ed, ed.protectedBackupDir); err == nil {
		t.Fatal("expected error when TargetExe fails")
	}
	if len(cleaned) != 0 {
		t.Fatalf("expected SecondaryExe.old preserved when TargetExe fails, cleaned=%v", cleaned)
	}

	// Stale staging cleanup removes old upd-* only.
	staging := filepath.Join(dir, "staging")
	oldUpd := filepath.Join(staging, "upd-old")
	newUpd := filepath.Join(staging, "upd-new")
	otherDir := filepath.Join(staging, "keep-me")
	for _, d := range []string{oldUpd, newUpd, otherDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(oldUpd, past, past); err != nil {
		t.Fatal(err)
	}
	cleanupStaleStagingDirs(staging, 15*time.Minute)
	if _, err := os.Stat(oldUpd); !os.IsNotExist(err) {
		t.Fatalf("expected stale upd-old removed, err=%v", err)
	}
	if _, err := os.Stat(newUpd); err != nil {
		t.Fatalf("expected recent upd-new kept, err=%v", err)
	}
	if _, err := os.Stat(otherDir); err != nil {
		t.Fatalf("expected non-upd dir kept, err=%v", err)
	}
}

func TestM8_RotatingLogNewlinesAndRotationError(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "app.log")
	rl, err := openRotatingLog(logPath, 128)
	if err != nil {
		t.Fatalf("openRotatingLog: %v", err)
	}
	defer rl.Close()
	var errOut bytes.Buffer
	rl.errOut = &errOut

	rl.Printf("panic: boom\n\tgoroutine 1 [running]:\n\tmain.foo()")
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.Contains(got, "boom  goroutine 1 [running]:  main.foo()") && !strings.Contains(got, "boom goroutine") {
		t.Fatalf("expected whitespace-preserved stack trace, got %q", got)
	}

	// Make backup path a directory so os.Rename fails and warning is emitted.
	if err := os.Mkdir(logPath+".1", 0o700); err != nil {
		t.Fatal(err)
	}
	rl.Printf("%s", strings.Repeat("x", 100))
	if !strings.Contains(errOut.String(), "rotation failed") {
		t.Fatalf("expected rotation error reported to errOut, got %q", errOut.String())
	}
}

func TestM2_FlushDNSOnChangeFalseRespected(t *testing.T) {
	d, _, _ := newTestDeps(t)
	var flushCalls int
	d.flushDNS = func(context.Context) error { flushCalls++; return nil }
	d.updateHostsOpts = func(string, string, string, []string, []string, int, bool) (bool, error) { return true, nil }
	d.removeManagedResult = func(string, string, []string) (bool, error) { return true, nil }
	d.restoreHosts = func(string, string) error { return nil }
	d.checkSingleIP = func(context.Context, string, []domains.DomainCheck) (probe.IPResult, error) {
		return probe.IPResult{IP: "1.1.1.1", PassedCount: 10, TotalDomains: 18, PassedDomains: []string{"open.spotify.com"}}, nil
	}
	appCfg := appcfg.Default().Normalize()
	appCfg.FlushDNSOnChange = false
	cfg := config{Concurrency: 4, Timeout: time.Second, MinPass: 1, NoColor: true}

	if code := applyPickedIP(context.Background(), cfg, nil, appCfg, probe.IPResult{IP: "1.1.1.1", PassedCount: 10, TotalDomains: 18, PassedDomains: []string{"open.spotify.com"}}, 18, time.Now(), d); code != 0 {
		t.Fatalf("applyPickedIP code=%d", code)
	}
	if code := runRemove(context.Background(), cfg, nil, appCfg, time.Now(), d); code != 0 {
		t.Fatalf("runRemove code=%d", code)
	}
	origBackup := filepath.Join(d.baseDir, hosts.OrigBackupName)
	if err := os.WriteFile(origBackup, []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := runRestore(context.Background(), cfg, appCfg, time.Now(), d); code != 0 {
		t.Fatalf("runRestore code=%d", code)
	}
	if flushCalls != 0 {
		t.Fatalf("expected 0 flushDNS calls when FlushDNSOnChange=false, got %d", flushCalls)
	}
}

func TestPerf3_MapWatchdogToFlyoutDirect(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	snap := watchdog.Snapshot{
		State:                watchdog.StateOK,
		StatusText:           "healthy",
		ActiveIP:             "1.2.3.4",
		DomainCount:          18,
		HasCovers:            true,
		LastPingMs:           22,
		PingHistory:          []int{20, 22},
		WatchdogEnabled:      true,
		NotificationsEnabled: true,
		PendingApply:         &watchdog.PendingApply{IP: "5.6.7.8", PassedCount: 15, TotalDomains: 18, Latency: 15 * time.Millisecond},
		Events:               []watchdog.Event{{At: now, Level: "ok", Message: "ok"}},
		LastResults:          []storage.ResultEntry{{IP: "1.2.3.4", PassedCount: 18, TotalDomains: 18, Latency: 22 * time.Millisecond, Working: true, PassedDomains: []string{miscCDNHost}}},
	}
	got := mapWatchdogToFlyout(snap, true)
	if !got.HasPending || got.PendingIP != "5.6.7.8" || got.PendingPingMs != 15 || !got.AutostartInstalled {
		t.Fatalf("unexpected flyout pending/autostart: %+v", got)
	}
	if len(got.Events) != 1 || len(got.Servers) != 1 || !got.Servers[0].HasCovers || !got.Servers[0].Active {
		t.Fatalf("unexpected flyout events/servers: %+v", got)
	}
	if empty := mapWatchdogToFlyout(watchdog.Snapshot{}, false); empty.Events != nil || empty.Servers != nil {
		t.Fatalf("expected nil slices for empty snapshot")
	}
}
