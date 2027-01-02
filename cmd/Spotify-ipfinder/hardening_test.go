package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

func TestDryRunBlocksAutostartMenuAndElevatedHelpers(t *testing.T) {
	t.Run("autostart dry-run is no-op", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.autostartInstall = func(context.Context, string) error { t.Fatal("must not install in dry-run"); return nil }
		if code := run(context.Background(), []string{"--autostart", "install", "--dry-run", "--no-color"}, d); code != 0 {
			t.Fatalf("code=%d, want 0", code)
		}
		if !strings.Contains(stdout.String(), "--dry-run") {
			t.Fatalf("stdout=%q", stdout.String())
		}
	})

	t.Run("disableWatchdogWrites installs no-op elevated helpers and clears protected dir", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		wd := watchdog.Deps{ProtectedBackupDir: `C:\ProgramData\Spotify-ipfinder`, RequireProtectedBackupDir: true}
		attachElevatedHelpers(&wd, d, appcfg.Default().Normalize(), nil)
		disableWatchdogWrites(&wd)
		if wd.ProtectedBackupDir != "" || wd.RequireProtectedBackupDir {
			t.Fatalf("expected protected backup dir cleared after disableWatchdogWrites")
		}
		if wd.ElevatedApply == nil || wd.ElevatedApplyDomainIPs == nil || wd.ElevatedRemove == nil || wd.ElevatedRestore == nil {
			t.Fatalf("expected non-nil no-op elevated helpers after disableWatchdogWrites")
		}
		if changed, err := wd.ElevatedApply(context.Background(), "1.1.1.1", nil, nil); changed || err != nil {
			t.Fatalf("no-op ElevatedApply returned (%v, %v)", changed, err)
		}
		if err := wd.ElevatedRemove(context.Background(), nil); err != nil {
			t.Fatalf("no-op ElevatedRemove returned %v", err)
		}
		if err := wd.ElevatedRestore(context.Background()); err != nil {
			t.Fatalf("no-op ElevatedRestore returned %v", err)
		}
		if wd.RestartSpotify == nil {
			t.Fatal("expected non-nil no-op RestartSpotify so watchdog won't fall back to real spotify.Restart")
		}
		if err := wd.RestartSpotify(context.Background()); err != nil {
			t.Fatalf("no-op RestartSpotify returned %v", err)
		}
		if changed, err := wd.RemoveManagedResult("", "", nil); changed || err != nil {
			t.Fatalf("no-op RemoveManagedResult returned (%v, %v)", changed, err)
		}
	})

	t.Run("tray dry-run ToggleAutostart is no-op", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.autostartInstall = func(context.Context, string) error { t.Fatal("must not install"); return nil }
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		svc := newWatchdogService(config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, appcfg.Default().Normalize(), d, nil, nil, nil)
		a := &trayAdapter{ctx: ctx, cancel: cancel, cfg: config{DryRun: true}, svc: svc, d: d}
		a.ToggleAutostart()
		a.closeAndWait()
		if a.autostart.Load() {
			t.Fatal("autostart must remain false in dry-run")
		}
	})

	t.Run("home menu dry-run blocks relaunch and tray launch", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.isAdmin = func() bool { return false }
		d.relaunchWithArgs = func([]string) error { t.Fatal("must not relaunch in dry-run"); return nil }
		d.launchTrayDetached = func(string, []string) error { t.Fatal("must not launch tray in dry-run"); return nil }
		cfg := config{DryRun: true, Concurrency: 32, Timeout: defaultTimeout, MinPass: defaultMinPass, NoColor: true}
		br := bufio.NewReader(strings.NewReader(""))
		defAppCfg := appcfg.Default().Normalize()
		if handled, code, _ := dispatchMenuChoice(context.Background(), cfg, map[string]bool{"dry-run": true}, defAppCfg, "1", br, d); !handled || code != 0 {
			t.Fatalf("choice 1 dry-run: handled=%v code=%d", handled, code)
		}
		if handled, code, _ := dispatchMenuChoice(context.Background(), cfg, map[string]bool{"dry-run": true}, defAppCfg, "5", br, d); !handled || code != 0 {
			t.Fatalf("choice 5 dry-run: handled=%v code=%d", handled, code)
		}
		if handled, code, skip := dispatchMenuChoice(context.Background(), cfg, map[string]bool{"dry-run": true}, defAppCfg, "3", br, d); !handled || code != 0 || !skip {
			t.Fatalf("choice 3 dry-run: handled=%v code=%d skip=%v", handled, code, skip)
		}
		if strings.Contains(stdout.String(), "Трей запущен") {
			t.Fatalf("must not claim tray launched in dry-run: %q", stdout.String())
		}
	})
}

func TestBuildForwardArgsPreservesExplicitDefaults(t *testing.T) {
	cfg := config{
		Concurrency: defaultConcurrency,
		Timeout:     defaultTimeout,
		MinPass:     defaultMinPass,
		ExtraCDN:    false,
		Prune:       false,
		DryRun:      true,
	}
	explicit := map[string]bool{
		"concurrency": true,
		"timeout":     true,
		"min-pass":    true,
		"extra-cdn":   true,
		"prune":       true,
		"dry-run":     true,
	}
	got := buildForwardArgs(cfg, explicit, "--apply")
	want := []string{
		"--apply", "--extra-cdn=false", "--prune=false", "--dry-run",
		"--concurrency", "32", "--timeout", "4s", "--min-pass", "9",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestRotatingLogSanitizesAndPreservesOnRenameFailure(t *testing.T) {
	dir := t.TempDir()
	logPath := logFilePath(dir)
	lg, err := openRotatingLog(logPath, 50)
	if err != nil {
		t.Fatal(err)
	}
	lg.Printf("hello\r\nforged\x1b[31mline")
	lg.Close()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if strings.Contains(got, "\r") || strings.Contains(got, "\x1b") || strings.Count(got, "\n") != 1 {
		t.Fatalf("expected sanitized single-line log, got %q", got)
	}

	// Force rename failure by creating logPath+".1" as a non-empty directory.
	if err := os.MkdirAll(filepath.Join(logPath+".1", "lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	lg2, err := openRotatingLog(logPath, 40)
	if err != nil {
		t.Fatal(err)
	}
	lg2.Printf("additional line that exceeds maxSize without losing original")
	lg2.mu.Lock()
	retryAfter := lg2.rotateRetryAfter
	lg2.mu.Unlock()
	if retryAfter.IsZero() {
		t.Fatal("expected rotation retry backoff to be set after failed rotation")
	}
	lg2.Printf("second oversized line during backoff still appends without thrash")
	lg2.Close()
	after, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "hello") || !strings.Contains(string(after), "additional line") || !strings.Contains(string(after), "second oversized line") {
		t.Fatalf("rename failure must preserve existing log and append, got %q", string(after))
	}

	// openTrayLogger reports open failure to stderr.
	var errOut bytes.Buffer
	badLogPath := filepath.Join(dir, "blocked-dir")
	if err := os.MkdirAll(badLogPath, 0o755); err != nil {
		t.Fatal(err)
	}
	badLg, closeBad := openTrayLogger(config{}, badLogPath, nil, &errOut)
	closeBad()
	if badLg != nil || errOut.Len() == 0 {
		t.Fatalf("expected nil logger and stderr message on open failure, lg=%v stderr=%q", badLg, errOut.String())
	}

	// Normal rotation moves current log to .1 and opens a fresh file with O_EXCL.
	rotDir := t.TempDir()
	rotPath := logFilePath(rotDir)
	lg3, err := openRotatingLog(rotPath, 40)
	if err != nil {
		t.Fatal(err)
	}
	lg3.Printf("first line")
	lg3.Printf("second line triggers clean rotation to .1")
	lg3.Close()
	bkData, err := os.ReadFile(rotPath + ".1")
	if err != nil {
		t.Fatalf("expected rotated backup .1: %v", err)
	}
	curData, err := os.ReadFile(rotPath)
	if err != nil {
		t.Fatalf("expected fresh log after rotation: %v", err)
	}
	if !strings.Contains(string(bkData), "first line") || !strings.Contains(string(curData), "second line") || strings.Contains(string(curData), "first line") {
		t.Fatalf("unexpected rotation split: bk=%q cur=%q", string(bkData), string(curData))
	}
}

func TestTrayAdapterSpawnShutdownCheckUpdateAndConfigOverlay(t *testing.T) {
	d, _, _ := newTestDeps(t)
	d.configLoadErr = errors.New("corrupt json")
	cfg := config{Concurrency: 12, Timeout: 7 * time.Second, MinPass: 14, ExtraCDN: true, Prune: true, DryRun: true}
	appCfg := appcfg.Default().Normalize()
	overlay := overlayWatchdogConfig(cfg, appCfg)
	if overlay.Concurrency != 12 || overlay.TimeoutSec != 7 || overlay.MinPassedDomains != 14 || !overlay.ExtraCDN || !overlay.PruneDead {
		t.Fatalf("overlayWatchdogConfig mismatch: %+v", overlay)
	}

	var opened string
	d.openTarget = func(target string) error { opened = target; return nil }
	var checkCalls atomic.Int32
	d.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
		checkCalls.Add(1)
		return watchdog.UpdateInfo{LatestTag: "v9.9.9", ReleaseURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v9.9.9", Available: true}, nil
	}
	var svcNotifies atomic.Int32
	svc := newWatchdogService(cfg, appCfg, d, nil, func(string, string) { svcNotifies.Add(1) }, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logPath := logFilePath(t.TempDir())
	lg, err := openRotatingLog(logPath, maxLogBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()
	a := &trayAdapter{ctx: ctx, cancel: cancel, cfg: cfg, svc: svc, log: lg, d: d}
	_, _ = svc.CheckForUpdate(ctx, false)
	a.setUpdateStatus("error", 0, "stale failure")
	a.CheckUpdate()
	a.closeAndWait()
	if opened != "" {
		t.Fatalf("CheckUpdate must not open browser fallback, opened %q", opened)
	}
	if checkCalls.Load() != 2 {
		t.Fatalf("expected fresh CheckUpdate call (2 total), got %d", checkCalls.Load())
	}
	if svcNotifies.Load() != 0 {
		t.Fatalf("manual CheckUpdate must pass notify=false to svc to avoid double-notify, got %d", svcNotifies.Load())
	}
	if st, _, errMsg := a.updateStatus(); st != "" || errMsg != "" {
		t.Fatalf("expected prior update error cleared after CheckUpdate, got state=%q err=%q", st, errMsg)
	}
	if a.spawn(func() { t.Fatal("spawn after closeAndWait must not run") }) {
		t.Fatal("spawn returned true after closeAndWait")
	}

	// Verify panic recovery in trayAdapter.spawn logs panic without crashing process.
	ctxP, cancelP := context.WithCancel(context.Background())
	defer cancelP()
	ap := &trayAdapter{ctx: ctxP, cancel: cancelP, cfg: cfg, svc: svc, log: lg, d: d}
	ap.spawn(func() { panic("boom-worker") })
	ap.closeAndWait()
	lg.Close()
	logBytes, err := os.ReadFile(logPath)
	if err != nil || !strings.Contains(string(logBytes), "boom-worker") {
		t.Fatalf("expected recovered panic logged, err=%v content=%q", err, string(logBytes))
	}
}

func TestTrayRuntimeFixesQuitContextAutostartAndElevate(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	// Runtime #3: Quit() cancels parent trayCtx even before ctrl is set.
	d, _, _ := newTestDeps(t)
	trayCtx, cancel := context.WithCancel(context.Background())
	appCfg := appcfg.Default().Normalize()
	appCfg.AutoUpdateCheck = false
	adapter, wd := initTrayAdapter(trayCtx, cancel, config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, nil, appCfg, "", nil, d)
	if adapter.releaseChecker == nil {
		t.Fatal("expected initTrayAdapter to wire ReleaseChecker when d.checkUpdate == nil")
	}
	adapter.Quit()
	if trayCtx.Err() == nil {
		t.Fatal("expected Quit() with nil ctrl to cancel parent trayCtx")
	}
	wd.Stop()
	adapter.closeAndWait()

	// Runtime #11: startup queryAutostart respects autostartBusy guard.
	d2, _, _ := newTestDeps(t)
	var queryCalls atomic.Int32
	d2.autostartQuery = func(context.Context) (bool, error) {
		queryCalls.Add(1)
		return true, nil
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	a2, wd2 := initTrayAdapter(ctx2, cancel2, config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, nil, appCfg, "", nil, d2)
	a2.autostartBusy.Store(true)
	startTrayBackground(ctx2, a2, wd2, nil)
	cancel2()
	wd2.Stop()
	a2.closeAndWait()
	if queryCalls.Load() != 0 {
		t.Fatalf("expected startup queryAutostart skipped while autostartBusy, got %d calls", queryCalls.Load())
	}

	// Runtime #20: Elevate logs error and ignores ErrUACCancelled without notifying.
	d3, _, _ := newTestDeps(t)
	d3.relaunchWithArgs = func([]string) error { return elevate.ErrUACCancelled }
	logPath := logFilePath(t.TempDir())
	lg, err := openRotatingLog(logPath, maxLogBytes)
	if err != nil {
		t.Fatal(err)
	}
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	svc3 := newWatchdogService(config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, appCfg, d3, nil, nil, nil)
	a3 := &trayAdapter{ctx: ctx3, cancel: cancel3, cfg: config{Tray: true}, svc: svc3, log: lg, d: d3}
	a3.Elevate()
	a3.closeAndWait()
	lg.Close()
	data, _ := os.ReadFile(logPath)
	if strings.Contains(string(data), "notify:") {
		t.Fatalf("Elevate must not notify on ErrUACCancelled, log=%q", string(data))
	}

	// Manual CheckUpdate rate-limit message + checkUpdateBusy guard.
	d4, _, _ := newTestDeps(t)
	gate := make(chan struct{})
	var mu sync.Mutex
	var checkErr error = &updater.RateLimitError{StatusCode: 429, RetryAfter: 20 * time.Minute}
	var calls atomic.Int32
	d4.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
		n := calls.Add(1)
		if n == 1 {
			<-gate
		}
		mu.Lock()
		e := checkErr
		mu.Unlock()
		return watchdog.UpdateInfo{}, e
	}
	logPath4 := logFilePath(t.TempDir())
	lg4, _ := openRotatingLog(logPath4, maxLogBytes)
	ctx4, cancel4 := context.WithCancel(context.Background())
	defer cancel4()
	svc4 := newWatchdogService(config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, appCfg, d4, nil, nil, nil)
	a4 := &trayAdapter{ctx: ctx4, cancel: cancel4, cfg: config{DryRun: true}, svc: svc4, log: lg4, d: d4}
	a4.CheckUpdate()
	a4.CheckUpdate()
	close(gate)
	a4.closeAndWait()
	if calls.Load() != 1 {
		t.Fatalf("expected checkUpdateBusy to drop overlapping click, got %d calls", calls.Load())
	}
	wantMsg := i18n.T("cli.tray.notify_update_rate_limit")
	var recordedErr bool
	for _, ev := range a4.svc.Snapshot().Events {
		if ev.Level == "err" && strings.Contains(ev.Message, wantMsg) {
			recordedErr = true
			break
		}
	}
	if !recordedErr {
		t.Fatalf("expected CheckUpdate error recorded in Activity events (want %q), got %+v", wantMsg, a4.svc.Snapshot().Events)
	}
	lg4.Close()
	data4, _ := os.ReadFile(logPath4)
	if !strings.Contains(string(data4), wantMsg) {
		t.Fatalf("expected rate-limit notification in log, got %q", string(data4))
	}
	if got := formatUpdateCheckError(updater.ErrReleaseAssetPending); got != i18n.T("cli.tray.notify_update_pending") {
		t.Fatalf("formatUpdateCheckError(pending) = %q, want %q", got, i18n.T("cli.tray.notify_update_pending"))
	}

	// Runtime #13: notify skipped on cancelled ctx; ScanNow & PickIP avoid duplicate notifications.
	d5, _, _ := newTestDeps(t)
	logPath5 := logFilePath(t.TempDir())
	lg5, err := openRotatingLog(logPath5, maxLogBytes)
	if err != nil {
		t.Fatal(err)
	}
	ctx5, cancel5 := context.WithCancel(context.Background())
	cancel5()
	svc5 := newWatchdogService(config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, appCfg, d5, nil, nil, nil)
	a5 := &trayAdapter{ctx: ctx5, cancel: cancel5, cfg: config{DryRun: true}, svc: svc5, log: lg5, d: d5}
	a5.notify("title", "must-not-appear")
	lg5.Close()
	data5, _ := os.ReadFile(logPath5)
	if strings.Contains(string(data5), "must-not-appear") {
		t.Fatalf("notify must skip when ctx cancelled, log=%q", string(data5))
	}

	// defaultRunElevatedUpdate uses 3m timeout and --elevated-update flag.
	d6, _, _ := newTestDeps(t)
	var gotArgs []string
	var gotTimeout time.Duration
	d6.runElevatedWaitCtx = func(_ context.Context, args []string, timeout time.Duration) (int, error) {
		gotArgs = slices.Clone(args)
		gotTimeout = timeout
		return 0, elevate.ErrUACCancelled
	}
	fn := defaultRunElevatedUpdate(d6)
	_, err = fn(context.Background(), elevate.ElevatedUpdateRequest{
		TargetExe:   `C:\Program Files\Spotify-ipfinder\Spotify-ipfinder.exe`,
		ExpectedTag: "v2.4.0",
		CurrentVer:  "v2.3.1",
		Lang:        "en",
	})
	if !errors.Is(err, elevate.ErrUACCancelled) || gotTimeout != 3*time.Minute || !slices.Contains(gotArgs, "--elevated-update") {
		t.Fatalf("defaultRunElevatedUpdate unexpected: err=%v timeout=%v args=%v", err, gotTimeout, gotArgs)
	}
}

func TestStrictPickStatusNoopAndMinPassPostConfig(t *testing.T) {
	t.Run("pick rejects IP below MinPass", func(t *testing.T) {
		d, _, stderr := newTestDeps(t)
		d.checkSingleIP = func(_ context.Context, ip string, checks []domains.DomainCheck) (probe.IPResult, error) {
			return probe.IPResult{IP: ip, PassedDomains: []string{"open.spotify.com"}, PassedCount: 3, TotalDomains: len(checks)}, nil
		}
		if code := run(context.Background(), []string{"--pick", "1.1.1.1", "--min-pass", "9", "--no-color"}, d); code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
		if !strings.Contains(stderr.String(), "ниже порога") {
			t.Fatalf("stderr=%q", stderr.String())
		}
	})

	t.Run("status returns 1 on loadIPs error", func(t *testing.T) {
		d, _, stderr := newTestDeps(t)
		d.loadIPs = func(string) ([]string, error) { return nil, errors.New("ips denied") }
		if code := run(context.Background(), []string{"--status", "--no-color"}, d); code != 1 || !strings.Contains(stderr.String(), "ips denied") {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
	})

	t.Run("apply unchanged and remove noop skip DNS and restart", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.spotifyRunning = func() bool { return true }
		d.restartSpotify = func(context.Context) error { t.Fatal("must not restart on noop apply"); return nil }
		d.flushDNS = func(context.Context) error { t.Fatal("must not flush DNS on noop apply"); return nil }
		d.updateHostsOpts = func(string, string, string, []string, []string, int, bool) (bool, error) { return false, nil }
		if code := run(context.Background(), []string{"--apply", "--auto", "--restart-spotify", "--no-color"}, d); code != 0 {
			t.Fatalf("apply noop code=%d", code)
		}
		if !strings.Contains(stdout.String(), "DNS не сбрасывался") {
			t.Fatalf("stdout=%q", stdout.String())
		}

		d2, out2, _ := newTestDeps(t)
		d2.spotifyRunning = func() bool { return true }
		d2.restartSpotify = func(context.Context) error { t.Fatal("must not restart on noop remove"); return nil }
		d2.flushDNS = func(context.Context) error { t.Fatal("must not flush DNS on noop remove"); return nil }
		d2.removeManagedResult = func(string, string, []string) (bool, error) { return false, nil }
		if code := run(context.Background(), []string{"--remove", "--restart-spotify", "--no-color"}, d2); code != 0 {
			t.Fatalf("remove noop code=%d", code)
		}
		if !strings.Contains(out2.String(), "не найдены") {
			t.Fatalf("stdout=%q", out2.String())
		}
	})

	t.Run("post-config MinPass allows extra_cdn=true with 20 and rejects 99", func(t *testing.T) {
		cfg, explicit, err := parseFlagsRaw([]string{"--apply", "--min-pass", "20"}, &bytes.Buffer{})
		if err != nil {
			t.Fatalf("parseFlagsRaw failed unexpectedly: %v", err)
		}
		merged := applyAppConfigDefaults(cfg, explicit, appcfg.Config{Concurrency: 32, TimeoutSec: 4, MinPassedDomains: 9, ExtraCDN: true, KeepBackups: 20})
		if err := validateMinPass(merged); err != nil {
			t.Fatalf("expected valid min-pass 20 with config extra_cdn=true: %v", err)
		}
		clamped := applyAppConfigDefaults(config{Apply: true}, map[string]bool{}, appcfg.Config{Concurrency: 32, TimeoutSec: 4, MinPassedDomains: 99, KeepBackups: 20})
		if clamped.MinPass != 18 {
			t.Fatalf("expected non-explicit min_passed_domains=99 clamped to 18, got %d", clamped.MinPass)
		}
		badExplicit := applyAppConfigDefaults(config{Apply: true, MinPass: 99}, map[string]bool{"min-pass": true}, appcfg.Config{Concurrency: 32, TimeoutSec: 4, MinPassedDomains: 9, KeepBackups: 20})
		if err := validateMinPass(badExplicit); err == nil {
			t.Fatal("expected explicit --min-pass=99 to fail validateMinPass")
		}
	})

	t.Run("runRestore fails loudly on non-regular backup", func(t *testing.T) {
		d, _, stderr := newTestDeps(t)
		backupDir := filepath.Join(d.baseDir, "hosts.orig.backup")
		if err := os.Mkdir(backupDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if code := run(context.Background(), []string{"--restore", "--no-color"}, d); code != 1 || !strings.Contains(stderr.String(), "нерегулярным") {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
	})

	t.Run("surfaceHelperWarning emits only on DNS warnings", func(t *testing.T) {
		var got []string
		onWarn := func(msg string) { got = append(got, msg) }
		surfaceHelperWarning(elevate.ElevatedResult{OK: true, Message: "hosts обновлён", Changed: true}, onWarn)
		if len(got) != 0 {
			t.Fatalf("unexpected warn: %v", got)
		}
		surfaceHelperWarning(elevate.ElevatedResult{OK: true, Message: "hosts обновлён (предупреждение DNS: stopped)", Changed: true}, onWarn)
		if len(got) != 1 {
			t.Fatalf("expected 1 DNS warn, got %v", got)
		}
	})
}

func TestTrayHelpersAndElevatedDefaults(t *testing.T) {
	ed := defaultElevatedDeps()
	if ed.expectedHostsPath == "" || ed.ensureProtectedDir == nil || ed.removeManagedResult == nil || len(ed.autostartRoots) == 0 {
		t.Fatalf("defaultElevatedDeps incomplete: %+v", ed)
	}
	if !isReadOnlyMode(config{DryRun: true}) || isReadOnlyMode(config{Apply: true}) {
		t.Fatal("isReadOnlyMode mismatch")
	}

	dir := t.TempDir()
	logPath := logFilePath(dir)
	var logErrBuf bytes.Buffer
	lg, closeLog := openTrayLogger(config{}, logPath, errors.New("bad cfg"), &logErrBuf)
	if lg == nil {
		t.Fatal("expected logger")
	}
	closeLog()
	// Closed logger must stay closed and not recreate/reopen handle.
	lg.Printf("after close")

	d, _, _ := newTestDeps(t)
	d.baseDir = dir
	d.openTarget = func(string) error { return errors.New("open fail") }
	d.restartSpotify = func(context.Context) error { return errors.New("sp fail") }
	d.removeManagedResult = func(string, string, []string) (bool, error) { return false, errors.New("rm fail") }
	d.restoreHosts = func(string, string) error { return errors.New("rst fail") }
	d.autostartQuery = func(context.Context) (bool, error) { return true, nil }
	d.configLoadErr = errors.New("cfg err")
	_ = os.WriteFile(filepath.Join(dir, "hosts.orig.backup"), []byte("orig"), 0o600)

	appCfg := appcfg.Default().Normalize()
	appCfg.AutoUpdateCheck = false
	ctxBg, cancelBg := context.WithCancel(context.Background())
	adapter, wd := initTrayAdapter(ctxBg, cancelBg, config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, nil, appCfg, logPath, nil, d)
	startTrayBackground(ctxBg, adapter, wd, nil)
	adapter.OpenDataDir()
	adapter.OpenLog()
	adapter.RestartSpotify()
	adapter.RemoveHosts()
	adapter.RestoreHosts()
	adapter.setController(nil)
	cancelBg()
	wd.Stop()
	adapter.closeAndWait()
	if !adapter.autostart.Load() {
		t.Fatal("expected startTrayBackground to query autostart")
	}

	// Verify RunElevatedWaitCtx path in resolveElevatedRunner and applyAutostartMode
	d2, _, _ := newTestDeps(t)
	d2.isAdmin = func() bool { return false }
	gotCtx := false
	d2.runElevatedWaitCtx = func(ctx context.Context, args []string, _ time.Duration) (int, error) {
		gotCtx = ctx != nil && slices.Contains(args, "--elevated-autostart")
		return 0, elevate.ErrUACCancelled
	}
	if err := applyAutostartMode(context.Background(), "install", d2); !errors.Is(err, elevate.ErrUACCancelled) || !gotCtx {
		t.Fatalf("expected ctx runner invoked, gotCtx=%v err=%v", gotCtx, err)
	}
	// Verify elevated helper error branches (empty protectedBackupDir & invalid backup dir)
	badEd := elevatedDeps{
		readJSON:          elevate.ReadJSONBounded,
		writeJSON:         elevate.WriteJSONAtomic,
		expectedHostsPath: filepath.Join(dir, "hosts"),
		stderr:            &bytes.Buffer{},
	}
	if _, err := prepareProtectedBackupDir(badEd); err == nil {
		t.Fatal("expected empty protectedBackupDir error")
	}
	badEd.protectedBackupDir = filepath.Join(dir, "bk")
	badEd.ensureProtectedDir = func(string) error { return errors.New("acl fail") }
	if _, err := prepareProtectedBackupDir(badEd); err == nil {
		t.Fatal("expected ensureProtectedDir error")
	}
}

func TestConfigDefaultsDoNotBrickCLIModes(t *testing.T) {
	appCfg := appcfg.Default().Normalize()
	appCfg.PruneDead = true
	appCfg.ExtraCDN = true
	appCfg.MinPassedDomains = 99

	for _, args := range [][]string{
		{"--tray"},
		{"--watch"},
		{"--doctor"},
		{"--status"},
		{"--check"},
		{"--restore"},
		{"--remove"},
		{"--pick", "1.1.1.1"},
		{"--autostart", "install"},
		{"--version"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			cfg, explicit, err := parseFlagsRaw(args, &bytes.Buffer{})
			if err != nil {
				t.Fatalf("parseFlagsRaw(%v): %v", args, err)
			}
			merged := applyAppConfigDefaults(cfg, explicit, appCfg)
			if err := validateConfig(merged); err != nil {
				t.Fatalf("config defaults bricked %v: %v (merged=%+v)", args, err, merged)
			}
		})
	}

	// buildForwardArgs must drop incompatible flags for non-apply modes.
	fullCfg := config{
		ExtraCDN:    true,
		Prune:       true,
		Concurrency: defaultConcurrency,
		Timeout:     defaultTimeout,
		MinPass:     defaultMinPass,
		DataDir:     `C:\data`,
	}
	if got := buildForwardArgs(fullCfg, nil, "--restore"); slices.Contains(got, "--prune") || slices.Contains(got, "--extra-cdn") {
		t.Fatalf("restore forward args must omit --prune/--extra-cdn: %v", got)
	}
	if got := buildForwardArgs(fullCfg, nil, "--remove"); slices.Contains(got, "--prune") || slices.Contains(got, "--extra-cdn") {
		t.Fatalf("remove forward args must omit --prune/--extra-cdn: %v", got)
	}
	if got := buildForwardArgs(fullCfg, nil, "--pick 1.1.1.1"); slices.Contains(got, "--prune") {
		t.Fatalf("pick forward args must omit --prune: %v", got)
	}
	if got := buildForwardArgs(fullCfg, nil, "--tray"); slices.Contains(got, "--prune") {
		t.Fatalf("tray forward args must omit --prune: %v", got)
	}
}

func TestElevatedCustomHostsPathRejected(t *testing.T) {
	d, _, stderr := newTestDeps(t)
	d.isAdmin = func() bool { return true }
	d.allowCustomHostsPath = false
	cfg := config{Restore: true, HostsPath: filepath.Join(t.TempDir(), "evil-hosts"), Concurrency: defaultConcurrency, Timeout: defaultTimeout, MinPass: defaultMinPass}
	code, _ := runWithAppConfig(context.Background(), cfg, nil, appcfg.Default().Normalize(), d)
	if code != 2 || !strings.Contains(stderr.String(), "hosts-path") {
		t.Fatalf("expected elevated custom --hosts-path rejection (code 2), got code=%d stderr=%q", code, stderr.String())
	}
}

func TestPreResolveLangAndShouldCleanupOldBinary(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangRU)
	if got := detectInitialLang([]string{"--lang", "en", "--help"}, t.TempDir()); got != i18n.LangEN {
		t.Fatalf("detectInitialLang(--lang en) = %q; want en", got)
	}
	if got := detectInitialLang([]string{"--lang=en"}, t.TempDir()); got != i18n.LangEN {
		t.Fatalf("detectInitialLang(--lang=en) = %q; want en", got)
	}
	dir := t.TempDir()
	cfg := appcfg.Default().Normalize()
	cfg.Language = "en"
	if err := appcfg.Save(filepath.Join(dir, configFileName), cfg); err != nil {
		t.Fatal(err)
	}
	if got := detectInitialLang(nil, dir); got != i18n.LangEN {
		t.Fatalf("detectInitialLang(saved en) = %q; want en", got)
	}

	for _, tc := range []struct {
		name string
		cfg  config
		want bool
	}{
		{"check", config{Check: true}, false},
		{"status", config{Status: true}, false},
		{"doctor", config{Doctor: true}, false},
		{"version", config{Version: true}, false},
		{"dry-run", config{DryRun: true}, false},
		{"tray", config{Tray: true}, false},
		{"apply", config{Apply: true}, true},
	} {
		if got := shouldCleanupOldBinary(tc.cfg); got != tc.want {
			t.Errorf("shouldCleanupOldBinary(%s) = %v; want %v", tc.name, got, tc.want)
		}
	}
}
