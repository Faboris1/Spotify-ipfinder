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
	"testing"
	"time"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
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

	t.Run("disableWatchdogWrites clears elevated helpers and restart", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		var wd watchdog.Deps
		attachElevatedHelpers(&wd, d, appcfg.Default().Normalize(), nil)
		disableWatchdogWrites(&wd)
		if wd.ElevatedApply != nil || wd.ElevatedRemove != nil || wd.ElevatedRestore != nil {
			t.Fatalf("expected elevated helpers nil after disableWatchdogWrites")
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
		if handled, code, _ := dispatchMenuChoice(context.Background(), cfg, map[string]bool{"dry-run": true}, "1", br, d); !handled || code != 0 {
			t.Fatalf("choice 1 dry-run: handled=%v code=%d", handled, code)
		}
		if handled, code, _ := dispatchMenuChoice(context.Background(), cfg, map[string]bool{"dry-run": true}, "5", br, d); !handled || code != 0 {
			t.Fatalf("choice 5 dry-run: handled=%v code=%d", handled, code)
		}
		if handled, code, skip := dispatchMenuChoice(context.Background(), cfg, map[string]bool{"dry-run": true}, "3", br, d); !handled || code != 0 || !skip {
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
	lg2.Close()
	after, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "hello") || !strings.Contains(string(after), "additional line") {
		t.Fatalf("rename failure must preserve existing log and append, got %q", string(after))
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
	d.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
		return watchdog.UpdateInfo{LatestTag: "v9.9.9", ReleaseURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v9.9.9", Available: true}, nil
	}
	svc := newWatchdogService(cfg, appCfg, d, nil, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &trayAdapter{ctx: ctx, cancel: cancel, cfg: cfg, appCfg: appCfg, svc: svc, d: d}
	_, _ = svc.CheckForUpdate(ctx)
	a.CheckUpdate()
	a.closeAndWait()
	if opened != "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v9.9.9" {
		t.Fatalf("expected CheckUpdate to open release URL, got %q", opened)
	}
	if a.spawn(func() { t.Fatal("spawn after closeAndWait must not run") }) {
		t.Fatal("spawn returned true after closeAndWait")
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
		bad := applyAppConfigDefaults(config{Apply: true}, map[string]bool{}, appcfg.Config{Concurrency: 32, TimeoutSec: 4, MinPassedDomains: 99, KeepBackups: 20})
		if err := validateMinPass(bad); err == nil {
			t.Fatal("expected min_passed_domains=99 to fail validateMinPass")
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
	lg, closeLog := openTrayLogger(config{}, logPath, errors.New("bad cfg"))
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
	adapter, wd := initTrayAdapter(context.Background(), config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, nil, appCfg, logPath, nil, d)
	startTrayBackground(adapter.ctx, adapter, wd, nil)
	adapter.OpenDataDir()
	adapter.OpenLog()
	adapter.RestartSpotify()
	adapter.RemoveHosts()
	adapter.RestoreHosts()
	adapter.setController(nil)
	adapter.cancel()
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
