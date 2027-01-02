package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

func TestNewFlagsAndConflicts(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{"tray flag", []string{"--tray"}, false},
		{"watch flag", []string{"--watch"}, false},
		{"doctor flag", []string{"--doctor"}, false},
		{"pick public IP", []string{"--pick", "1.1.1.1"}, false},
		{"pick private IP rejected", []string{"--pick", "10.0.0.1"}, true},
		{"remove flag", []string{"--remove"}, false},
		{"dry-run with apply", []string{"--apply", "--dry-run"}, false},
		{"data-dir and hosts-path", []string{"--status", "--data-dir", "tmp", "--hosts-path", "hosts"}, false},
		{"autostart install", []string{"--autostart", "install"}, false},
		{"autostart uninstall", []string{"--autostart", "uninstall"}, false},
		{"autostart invalid", []string{"--autostart", "maybe"}, true},
		{"conflict tray and watch", []string{"--tray", "--watch"}, true},
		{"conflict doctor and apply", []string{"--doctor", "--apply"}, true},
		{"conflict pick and auto", []string{"--pick", "1.1.1.1", "--auto"}, true},
		{"conflict remove and prune", []string{"--remove", "--prune"}, true},
		{"conflict status and doctor", []string{"--status", "--doctor"}, true},
		{"conflict version and check", []string{"--version", "--check"}, true},
		{"conflict doctor and extra-cdn", []string{"--doctor", "--extra-cdn"}, true},
		{"conflict doctor and restart-spotify", []string{"--doctor", "--restart-spotify"}, true},
		{"conflict remove and extra-cdn", []string{"--remove", "--extra-cdn"}, true},
		{"conflict multiple elevated flags", []string{"--elevated-apply", "a.json", "--elevated-remove", "b.json"}, true},
		{"concurrency above cap rejected", []string{"--concurrency", "129"}, true},
		{"elevated apply hidden flag", []string{"--elevated-apply", "req.json", "--elevated-result", "res.json"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			_, err := parseFlags(tc.args, &stderr)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %v", tc.args)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %v: %v", tc.args, err)
			}
		})
	}
	if !shouldHideConsole([]string{"--tray"}) || !shouldHideConsole([]string{"--elevated-apply", "x"}) || shouldHideConsole([]string{"--doctor"}) {
		t.Fatal("shouldHideConsole mismatch")
	}
	cfg := applyAppConfigDefaults(config{Apply: true, Concurrency: 16}, map[string]bool{"concurrency": true}, appcfg.Config{Concurrency: 64, TimeoutSec: 7, MinPassedDomains: 12, ExtraCDN: true, PruneDead: true, KeepBackups: 15})
	if cfg.Concurrency != 16 || cfg.Timeout != 7*time.Second || cfg.MinPass != 12 || !cfg.ExtraCDN || !cfg.Prune || cfg.KeepBackups != 15 {
		t.Fatalf("applyAppConfigDefaults mismatch: %+v", cfg)
	}
}

func TestDryRunWritesNothingAndDoctorWatch(t *testing.T) {
	t.Run("apply dry-run writes no files or hosts", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.isAdmin = func() bool { t.Fatal("--dry-run must not check admin"); return false }
		d.saveIPs = func(string, []string, []string, bool) error { t.Fatal("saveIPs called"); return nil }
		d.writeResults = func(string, time.Time, []storage.ResultEntry, int, int) error {
			t.Fatal("writeResults called")
			return nil
		}
		d.saveResultsJSON = func(string, storage.ResultsSnapshot) error { t.Fatal("saveResultsJSON called"); return nil }
		d.updateHostsOpts = func(string, string, string, []string, []string, int, bool) (bool, error) {
			t.Fatal("updateHostsOpts called")
			return false, nil
		}
		if code := run(context.Background(), []string{"--apply", "--dry-run", "--no-color"}, d); code != 0 {
			t.Fatalf("code=%d, want 0", code)
		}
		if !strings.Contains(stdout.String(), "--dry-run") {
			t.Fatalf("stdout=%q", stdout.String())
		}
		entries, _ := os.ReadDir(d.baseDir)
		if len(entries) != 0 {
			t.Fatalf("expected 0 files created in baseDir, got %v", entries)
		}
	})

	t.Run("doctor renders report", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		if code := run(context.Background(), []string{"--doctor", "--no-color"}, d); code != 0 {
			t.Fatalf("code=%d, want 0", code)
		}
		assertNoANSI(t, "doctor", stdout.String())
		if !strings.Contains(stdout.String(), "Spotify-ipfinder") || !strings.Contains(stdout.String(), "IPv6") {
			t.Fatalf("stdout=%q", stdout.String())
		}
	})

	t.Run("watch invokes UI with no-color and triggers actions", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		var gotSnap watchdog.Snapshot
		d.runWatchUI = func(_ context.Context, _ io.Reader, _ io.Writer, th ui.Theme, snapFn func() watchdog.Snapshot, onAction func(string)) error {
			if th.Color || th.Animate {
				t.Fatalf("expected no-color theme, got %+v", th)
			}
			onAction("pause")
			onAction("light")
			onAction("scan")
			onAction("spotify")
			gotSnap = snapFn()
			return nil
		}
		if code := run(context.Background(), []string{"--watch", "--dry-run", "--no-color"}, d); code != 0 {
			t.Fatalf("code=%d, want 0", code)
		}
		if !gotSnap.ManualPaused {
			t.Fatalf("expected ManualPaused after pause action, got %+v", gotSnap)
		}
	})
}

func TestPickRemoveAndAutostart(t *testing.T) {
	t.Run("pick dry-run and apply", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.checkSingleIP = func(_ context.Context, ip string, checks []domains.DomainCheck) (probe.IPResult, error) {
			return probe.IPResult{IP: ip, PassedDomains: []string{"open.spotify.com", "misc.scdn.co"}, PassedCount: 12, TotalDomains: len(checks), Latency: 33 * time.Millisecond}, nil
		}
		if code := run(context.Background(), []string{"--pick", "1.1.1.1", "--dry-run", "--no-color"}, d); code != 0 || !strings.Contains(stdout.String(), "--dry-run") {
			t.Fatalf("dry-run code=%d stdout=%q", code, stdout.String())
		}
		updated, flushed := false, false
		d.updateHostsOpts = func(_, _, ip string, _, _ []string, _ int, force bool) (bool, error) {
			updated = ip == "1.1.1.1" && !force
			return true, nil
		}
		d.flushDNS = func(context.Context) error { flushed = true; return nil }
		if code := run(context.Background(), []string{"--pick", "1.1.1.1", "--no-color"}, d); code != 0 || !updated || !flushed {
			t.Fatalf("apply code=%d updated=%v flushed=%v", code, updated, flushed)
		}
	})

	t.Run("remove dry-run and apply", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		if code := run(context.Background(), []string{"--remove", "--dry-run", "--no-color"}, d); code != 0 || !strings.Contains(stdout.String(), "--dry-run") {
			t.Fatalf("remove dry-run code=%d stdout=%q", code, stdout.String())
		}
		removed, flushed := false, false
		d.removeManaged = func(string, string, []string) error { removed = true; return nil }
		d.flushDNS = func(context.Context) error { flushed = true; return nil }
		if code := run(context.Background(), []string{"--remove", "--no-color"}, d); code != 0 || !removed || !flushed {
			t.Fatalf("remove code=%d removed=%v flushed=%v", code, removed, flushed)
		}
	})

	t.Run("autostart admin and elevated cancel", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		installed, uninstalled := false, false
		d.autostartInstall = func(context.Context, string) error { installed = true; return nil }
		d.autostartUninstall = func(context.Context) error { uninstalled = true; return nil }
		if code := run(context.Background(), []string{"--autostart", "install", "--no-color"}, d); code != 0 || !installed {
			t.Fatalf("install code=%d installed=%v", code, installed)
		}
		if code := run(context.Background(), []string{"--autostart", "uninstall", "--no-color"}, d); code != 0 || !uninstalled {
			t.Fatalf("uninstall code=%d uninstalled=%v", code, uninstalled)
		}
		d.isAdmin = func() bool { return false }
		d.runElevatedWait = func([]string, time.Duration) (int, error) { return 0, elevate.ErrUACCancelled }
		if code := run(context.Background(), []string{"--autostart", "install", "--no-color"}, d); code != 1 || !strings.Contains(stdout.String(), "UAC") {
			t.Fatalf("uac cancel code=%d stdout=%q", code, stdout.String())
		}
		d.runElevatedWait = func([]string, time.Duration) (int, error) { return 1, errors.New("uac err") }
		if code := run(context.Background(), []string{"--autostart", "install", "--no-color"}, d); code != 1 {
			t.Fatalf("uac err code=%d, want 1", code)
		}
	})
}

func TestTrayAdapterRotatingLogAndWatchdogService(t *testing.T) {
	dir := t.TempDir()
	logPath := logFilePath(dir)
	lg, err := openRotatingLog(logPath, 60)
	if err != nil {
		t.Fatal(err)
	}
	lg.Printf("first line that forces rotation soon")
	lg.Printf("second line triggers rotation to .1")
	lg.Close()
	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Fatalf("expected rotated log .1: %v", err)
	}

	snap := watchdog.Snapshot{
		State: watchdog.StateOK, StatusText: "ok", ActiveIP: "1.1.1.1",
		DomainCount: 15, HasCovers: true, WatchdogEnabled: true,
		PendingApply: &watchdog.PendingApply{IP: "8.8.8.8"},
		LastResults: []storage.ResultEntry{{
			IP: "1.1.1.1", PassedCount: 15, TotalDomains: 18,
			Latency: 45 * time.Millisecond, Working: true, PassedDomains: []string{"misc.scdn.co"},
		}},
	}
	got := mapWatchdogToTray(snap, true)
	if got.State != "ok" || !got.HasPending || got.PendingIP != "8.8.8.8" || !got.AutostartInstalled || len(got.Choices) != 1 || !got.Choices[0].HasCovers || !got.Choices[0].Active || got.Choices[0].PingMs != 45 {
		t.Fatalf("mapWatchdogToTray mismatch: %+v", got)
	}

	d, _, _ := newTestDeps(t)
	d.baseDir = dir
	d.hostsPath = filepath.Join(dir, "hosts")
	var helperArgs []string
	d.runElevatedWait = func(args []string, _ time.Duration) (int, error) { helperArgs = args; return 0, nil }
	svc := newWatchdogService(config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, appcfg.Default().Normalize(), d, nil, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	adapter := &trayAdapter{ctx: ctx, cancel: cancel, dataDir: dir, logPath: logPath, log: lg, svc: svc, d: d}
	adapter.ToggleWatchdog()
	adapter.TogglePause()
	adapter.ToggleAutoRestart()
	adapter.ToggleNotifications()
	_ = adapter.Snapshot()
	adapter.ScanNow()
	adapter.LightCheck()
	adapter.ApplyPending()
	adapter.PickIP("1.1.1.1")
	adapter.RestartSpotify()
	adapter.RemoveHosts()
	adapter.RestoreHosts()
	adapter.CheckUpdate()
	adapter.wg.Wait()
	adapter.Quit()
	_ = helperArgs

	// Exercise ToggleAutostart, Elevate, CheckUpdate branches, and notify
	d.autostartInstall = func(context.Context, string) error { return nil }
	d.autostartUninstall = func(context.Context) error { return nil }
	autostartState := false
	d.autostartInstall = func(context.Context, string) error { autostartState = true; return nil }
	d.autostartUninstall = func(context.Context) error { autostartState = false; return nil }
	d.autostartQuery = func(context.Context) (bool, error) { return autostartState, nil }
	d.relaunchWithArgs = func(args []string) error {
		if !slices.Contains(args, "--from-elevation-restart") {
			t.Fatalf("missing --from-elevation-restart in %v", args)
		}
		return nil
	}
	d.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
		return watchdog.UpdateInfo{LatestTag: "v9.9.9", Available: true}, nil
	}
	svc2 := newWatchdogService(config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, appcfg.Default().Normalize(), d, nil, nil, nil)
	ctx2, cancel2 := context.WithCancel(context.Background())
	a2 := &trayAdapter{ctx: ctx2, cancel: cancel2, cfg: config{DataDir: dir, HostsPath: d.hostsPath, ExtraCDN: true}, dataDir: dir, logPath: logPath, log: lg, svc: svc2, d: d}
	a2.notify("test", "hello")
	a2.ToggleAutostart()
	a2.wg.Wait()
	if !a2.autostart.Load() {
		t.Fatal("expected autostart toggled on")
	}
	a2.ToggleAutostart()
	a2.wg.Wait()
	if a2.autostart.Load() {
		t.Fatal("expected autostart toggled off")
	}
	a2.CheckUpdate()
	a2.Elevate()
	a2.wg.Wait()

	// Exercise pick error/unchanged/below-minpass and remove error branches
	dp, _, errp := newTestDeps(t)
	dp.checkSingleIP = func(context.Context, string, []domains.DomainCheck) (probe.IPResult, error) {
		return probe.IPResult{}, errors.New("probe boom")
	}
	if code := run(context.Background(), []string{"--pick", "1.1.1.1", "--no-color"}, dp); code != 1 || !strings.Contains(errp.String(), "probe boom") {
		t.Fatalf("pick err code=%d stderr=%q", code, errp.String())
	}
	dp.checkSingleIP = func(_ context.Context, ip string, checks []domains.DomainCheck) (probe.IPResult, error) {
		return probe.IPResult{IP: ip, PassedCount: 0, TotalDomains: len(checks)}, nil
	}
	if code := run(context.Background(), []string{"--pick", "1.1.1.1", "--no-color"}, dp); code != 1 {
		t.Fatalf("pick 0 passed code=%d, want 1", code)
	}
	dp.checkSingleIP = func(_ context.Context, ip string, checks []domains.DomainCheck) (probe.IPResult, error) {
		return probe.IPResult{IP: ip, PassedDomains: []string{"open.spotify.com"}, PassedCount: 12, TotalDomains: len(checks)}, nil
	}
	dp.updateHostsOpts = func(string, string, string, []string, []string, int, bool) (bool, error) { return false, nil }
	if code := run(context.Background(), []string{"--pick", "1.1.1.1", "--no-color"}, dp); code != 0 {
		t.Fatalf("pick unchanged code=%d, want 0", code)
	}
	dp.updateHostsOpts = func(string, string, string, []string, []string, int, bool) (bool, error) {
		return false, errors.New("hosts err")
	}
	if code := run(context.Background(), []string{"--pick", "1.1.1.1", "--no-color"}, dp); code != 1 {
		t.Fatalf("pick update err code=%d, want 1", code)
	}
	dp.removeManaged = func(string, string, []string) error { return errors.New("rm err") }
	if code := run(context.Background(), []string{"--remove", "--no-color"}, dp); code != 1 {
		t.Fatalf("remove err code=%d, want 1", code)
	}
	dp.runWatchUI = func(context.Context, io.Reader, io.Writer, ui.Theme, func() watchdog.Snapshot, func(string)) error {
		return errors.New("ui fail")
	}
	if code := run(context.Background(), []string{"--watch", "--dry-run", "--no-color"}, dp); code != 1 {
		t.Fatalf("watch err code=%d, want 1", code)
	}
	if code := run(context.Background(), []string{"--restore", "--dry-run", "--no-color"}, dp); code != 0 {
		t.Fatalf("restore dry-run code=%d, want 0", code)
	}

	// Verify active hosts IP is seeded into candidates
	d2, _, _ := newTestDeps(t)
	d2.readStatus = func(string, string) (hosts.Status, error) { return hosts.Status{Active: true, IP: "1.0.0.1"}, nil }
	d2.loadIPs = func(string) ([]string, error) { return []string{"1.1.1.1"}, nil }
	_, _, cands, err := collectCandidates(context.Background(), filepath.Join(d2.baseDir, ipsFileName), d2)
	if err != nil || !slices.Contains(cands, "1.0.0.1") {
		t.Fatalf("expected active hosts IP seeded in %v (err=%v)", cands, err)
	}
	// Verify results.json written on apply
	d3, _, _ := newTestDeps(t)
	jsonSaved := false
	d3.saveResultsJSON = func(p string, s storage.ResultsSnapshot) error {
		jsonSaved = strings.HasSuffix(p, resultsJSONFileName) && len(s.Results) == 2
		return nil
	}
	if code := run(context.Background(), []string{"--apply", "--auto", "--no-color"}, d3); code != 0 || !jsonSaved {
		t.Fatalf("code=%d jsonSaved=%v", code, jsonSaved)
	}
}

func TestAttachElevatedHelpersDomainIPs(t *testing.T) {
	d, _, _ := newTestDeps(t)
	var gotReq elevate.ElevatedApplyRequest
	d.runElevatedWaitCtx = func(_ context.Context, args []string, _ time.Duration) (int, error) {
		idx := slices.Index(args, "--elevated-apply")
		resIdx := slices.Index(args, "--elevated-result")
		if idx < 0 || resIdx < 0 || idx+1 >= len(args) || resIdx+1 >= len(args) {
			t.Fatalf("unexpected helper args: %v", args)
		}
		if err := elevate.ReadJSONBounded(args[idx+1], elevate.DefaultMaxJSONBytes, &gotReq); err != nil {
			t.Fatalf("read apply request: %v", err)
		}
		if err := elevate.WriteJSONAtomic(args[resIdx+1], elevate.ElevatedResult{OK: true, Changed: true, Message: "warning: dns flush skipped"}); err != nil {
			t.Fatalf("write apply result: %v", err)
		}
		return 0, nil
	}
	var wd watchdog.Deps
	var warned string
	appCfg := appcfg.Default().Normalize()
	attachElevatedHelpers(&wd, d, appCfg, func(msg string) { warned = msg })
	if wd.ElevatedApplyDomainIPs == nil {
		t.Fatal("expected ElevatedApplyDomainIPs to be wired")
	}
	ov := map[string]string{"misc.scdn.co": "8.8.8.8"}
	changed, err := wd.ElevatedApplyDomainIPs(context.Background(), "1.1.1.1", []string{"open.spotify.com"}, ov, []string{"open.spotify.com", "misc.scdn.co"})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	ov["misc.scdn.co"] = "9.9.9.9"
	if gotReq.DomainOverrides["misc.scdn.co"] != "8.8.8.8" {
		t.Fatalf("expected cloned DomainOverrides in request, got %v", gotReq.DomainOverrides)
	}
	if gotReq.Lang == "" {
		t.Fatalf("expected Lang populated in ElevatedApplyRequest, got %+v", gotReq)
	}
	if !strings.Contains(warned, "dns flush") {
		t.Fatalf("expected warning surfaced, got %q", warned)
	}
	disableWatchdogWrites(&wd)
	if wd.ProtectedBackupDir != "" || wd.RequireProtectedBackupDir {
		t.Fatalf("expected disableWatchdogWrites to clear protected backup dir, got %q/%v", wd.ProtectedBackupDir, wd.RequireProtectedBackupDir)
	}
	if wd.ElevatedApplyDomainIPs == nil {
		t.Fatal("expected disableWatchdogWrites to install no-op ElevatedApplyDomainIPs")
	}
	if ch, e := wd.ElevatedApplyDomainIPs(context.Background(), "1.1.1.1", nil, nil, nil); ch || e != nil {
		t.Fatalf("no-op ElevatedApplyDomainIPs returned (%v, %v)", ch, e)
	}
}

func TestAttachElevatedHelpersRemoveAndRestore(t *testing.T) {
	d, _, _ := newTestDeps(t)
	var lastFlag string
	d.runElevatedWaitCtx = func(_ context.Context, args []string, _ time.Duration) (int, error) {
		resIdx := slices.Index(args, "--elevated-result")
		if resIdx < 0 || resIdx+1 >= len(args) {
			t.Fatalf("unexpected helper args: %v", args)
		}
		lastFlag = args[0]
		if err := elevate.WriteJSONAtomic(args[resIdx+1], elevate.ElevatedResult{OK: true, Changed: true, Message: "warning: dns flush skipped"}); err != nil {
			t.Fatalf("write result: %v", err)
		}
		return 0, nil
	}
	var wd watchdog.Deps
	var warns []string
	attachElevatedHelpers(&wd, d, appcfg.Default().Normalize(), func(msg string) { warns = append(warns, msg) })
	if err := wd.ElevatedRemove(context.Background(), []string{"open.spotify.com"}); err != nil {
		t.Fatalf("ElevatedRemove: %v", err)
	}
	if lastFlag != "--elevated-remove" {
		t.Fatalf("expected --elevated-remove, got %q", lastFlag)
	}
	if err := wd.ElevatedRestore(context.Background()); err != nil {
		t.Fatalf("ElevatedRestore: %v", err)
	}
	if lastFlag != "--elevated-restore" || len(warns) != 2 {
		t.Fatalf("lastFlag=%q warns=%v", lastFlag, warns)
	}
}

func TestValidateConfigAndDispatchElevatedAndWatchCancel(t *testing.T) {
	if handled, code := dispatchElevated(config{}); handled || code != 0 {
		t.Fatalf("dispatchElevated empty = (%v, %d)", handled, code)
	}
	if err := validateConfig(config{Concurrency: 4, Timeout: time.Second, MinPass: 9}); err != nil {
		t.Fatalf("validateConfig valid: %v", err)
	}
	if err := validateConfig(config{Concurrency: 0, Timeout: time.Second, MinPass: 9}); err == nil {
		t.Fatal("validateConfig expected error for concurrency=0")
	}
	if err := validateConfig(config{Concurrency: 4, Timeout: time.Second, MinPass: 99}); err == nil {
		t.Fatal("validateConfig expected error for min-pass=99")
	}

	for _, sentinel := range []error{context.Canceled, tea.ErrProgramKilled} {
		d, _, _ := newTestDeps(t)
		d.runWatchUI = func(context.Context, io.Reader, io.Writer, ui.Theme, func() watchdog.Snapshot, func(string)) error {
			return sentinel
		}
		if code := run(context.Background(), []string{"--watch", "--dry-run", "--no-color"}, d); code != 0 {
			t.Fatalf("runWatch(%v) code=%d, want 0", sentinel, code)
		}
	}
}

func TestOverlayWatchdogConfigPreservesPruneDead(t *testing.T) {
	appCfg := appcfg.Default().Normalize()
	appCfg.PruneDead = true
	got := overlayWatchdogConfig(config{Tray: true, Prune: false}, appCfg)
	if !got.PruneDead {
		t.Fatalf("overlayWatchdogConfig wiped appCfg.PruneDead when cfg.Prune=false: %+v", got)
	}
	appCfg.PruneDead = false
	got2 := overlayWatchdogConfig(config{Apply: true, Prune: true}, appCfg)
	if !got2.PruneDead {
		t.Fatalf("overlayWatchdogConfig did not apply cfg.Prune=true: %+v", got2)
	}
}

func TestElevatedCLIBackupDirPinned(t *testing.T) {
	evilDir := t.TempDir()
	protectedDir := t.TempDir()
	evilBackup := filepath.Join(evilDir, hosts.OrigBackupName)
	protBackup := filepath.Join(protectedDir, hosts.OrigBackupName)
	if err := os.WriteFile(evilBackup, []byte("6.6.6.6 evil.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(protBackup, []byte("# clean\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	d, _, _ := newTestDeps(t)
	d.isAdmin = func() bool { return true }
	d.allowCustomHostsPath = false
	d.baseDir = evilDir
	d.protectedBackupDir = protectedDir
	var ensured, restoredFrom string
	d.ensureProtectedDir = func(dir string) error { ensured = dir; return nil }
	d.restoreHosts = func(_, backupPath string) error { restoredFrom = backupPath; return nil }

	cfg := config{Restore: true, DataDir: evilDir, Concurrency: defaultConcurrency, Timeout: defaultTimeout, MinPass: defaultMinPass}
	if code, _ := runWithAppConfig(context.Background(), cfg, nil, appcfg.Default().Normalize(), d); code != 0 {
		t.Fatalf("elevated restore code=%d, want 0", code)
	}
	if ensured != protectedDir || restoredFrom != protBackup {
		t.Fatalf("H4 breach: ensured=%q restoredFrom=%q; want %q / %q", ensured, restoredFrom, protectedDir, protBackup)
	}

	// Ensure failing ensureProtectedDir fails closed (exit 1, never falls back to evilDir).
	d.ensureProtectedDir = func(string) error { return errors.New("untrusted owner") }
	restoredFrom = ""
	if code, _ := runWithAppConfig(context.Background(), cfg, nil, appcfg.Default().Normalize(), d); code != 1 || restoredFrom != "" {
		t.Fatalf("expected fail-closed on ensureProtectedDir error: code=%d restoredFrom=%q", code, restoredFrom)
	}

	// Verify resolveCLIBackupDir pins apply/pick/remove too.
	d.ensureProtectedDir = func(dir string) error { ensured = dir; return nil }
	var pickedDir string
	d.checkSingleIP = func(_ context.Context, ip string, checks []domains.DomainCheck) (probe.IPResult, error) {
		return probe.IPResult{IP: ip, PassedDomains: []string{"open.spotify.com"}, PassedCount: 12, TotalDomains: len(checks)}, nil
	}
	d.updateHostsOpts = func(_, backupDir, _ string, _ []string, _ []string, _ int, _ bool) (bool, error) {
		pickedDir = backupDir
		return true, nil
	}
	if code := runPick(context.Background(), config{Pick: "1.1.1.1", MinPass: 9}, nil, appcfg.Default().Normalize(), time.Now(), d); code != 0 || pickedDir != protectedDir {
		t.Fatalf("elevated pick: code=%d pickedDir=%q want %q", code, pickedDir, protectedDir)
	}
	var removedDir string
	d.removeManaged = func(_, backupDir string, _ []string) error { removedDir = backupDir; return nil }
	if _, err := removeManagedViaDeps(d, []string{"open.spotify.com"}); err != nil || removedDir != protectedDir {
		t.Fatalf("elevated remove: err=%v removedDir=%q want %q", err, removedDir, protectedDir)
	}
}

func TestNewWatchdogServiceWiresUpdateHostsDomainIPs(t *testing.T) {
	d, _, _ := newTestDeps(t)
	d.isAdmin = func() bool { return true }
	var called bool
	var gotOverrides map[string]string
	d.updateHostsDomainIPs = func(_, _, _ string, _ []string, ov map[string]string, _ []string, _ int, _ bool) (bool, error) {
		called = true
		gotOverrides = ov
		return true, nil
	}
	d.updateHostsOpts = func(string, string, string, []string, []string, int, bool) (bool, error) {
		t.Fatal("must not fall back to updateHostsOpts when updateHostsDomainIPs is wired")
		return false, nil
	}
	appCfg := appcfg.Default().Normalize()
	appCfg.FlushDNSOnChange = false
	cfg := config{DryRun: false, Concurrency: 4, Timeout: time.Second, MinPass: 1}
	wd := buildWatchdogDeps(cfg, appCfg, d, nil, nil, nil)
	if wd.UpdateHostsDomainIPs == nil {
		t.Fatal("expected buildWatchdogDeps to wire UpdateHostsDomainIPs")
	}
	if wd.RequireProtectedBackupDir != (runtime.GOOS == "windows") {
		t.Fatalf("buildWatchdogDeps().RequireProtectedBackupDir = %v; want %v", wd.RequireProtectedBackupDir, runtime.GOOS == "windows")
	}
	wd.Prober = fakeScanProber{}
	wd.FetchOnlineIPs = func(context.Context, []string, *http.Client, int) ([]string, []string) {
		return []string{"1.1.1.1", "8.8.8.8"}, nil
	}
	wd.FetchSmartCandidates = func(context.Context, *http.Client) ([]string, []string) { return nil, nil }
	wd.FetchRegionalDomains = func(context.Context, *http.Client) []domains.DomainCheck { return nil }
	wd.SaveIPs = func(string, []string, []string, bool) error { return nil }
	wd.WriteResults = func(string, time.Time, []storage.ResultEntry, int, int) error { return nil }
	wd.SaveResultsJSON = func(string, storage.ResultsSnapshot) error { return nil }
	wd.LoadIPs = func(string) ([]string, error) { return []string{"1.1.1.1", "8.8.8.8"}, nil }
	svc := watchdog.NewService(wd)
	svc.FullScanAndApply(context.Background(), "manual", false, false)
	if !called || gotOverrides["misc.scdn.co"] != "8.8.8.8" {
		t.Fatalf("called=%v ov=%v", called, gotOverrides)
	}

	called = false
	cfg.DryRun = true
	wdDry := buildWatchdogDeps(cfg, appCfg, d, nil, nil, nil)
	if wdDry.UpdateHostsDomainIPs == nil {
		t.Fatal("expected dry-run UpdateHostsDomainIPs to be a no-op stub, not nil")
	}
	changed, err := wdDry.UpdateHostsDomainIPs(d.hostsPath, d.baseDir, "1.1.1.1", []string{"open.spotify.com"}, map[string]string{"misc.scdn.co": "8.8.8.8"}, []string{"open.spotify.com"}, 5, false)
	if err != nil || changed || called {
		t.Fatalf("dry-run must suppress updateHostsDomainIPs: changed=%v err=%v called=%v", changed, err, called)
	}
}

type fakeScanProber struct{}

func (fakeScanProber) LightCheck(context.Context, string, []domains.DomainCheck) (bool, time.Duration) {
	return true, 10 * time.Millisecond
}
func (fakeScanProber) InternetAvailable(context.Context, []string) bool { return true }
func (fakeScanProber) CheckStage1(_ context.Context, ips []string) ([]string, error) {
	return ips, nil
}
func (fakeScanProber) FullCheck(context.Context, []string, []domains.DomainCheck) ([]probe.IPResult, error) {
	return []probe.IPResult{
		{IP: "1.1.1.1", PassedCount: 10, PassedDomains: []string{"open.spotify.com"}, Latency: 20 * time.Millisecond},
		{IP: "8.8.8.8", PassedCount: 9, PassedDomains: []string{"open.spotify.com", "misc.scdn.co"}, Latency: 40 * time.Millisecond},
	}, nil
}
func (fakeScanProber) CheckSingleIP(context.Context, string, []domains.DomainCheck) (probe.IPResult, error) {
	return probe.IPResult{}, nil
}
