package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

func TestTrayUpdatePollingBackoffRateLimitAndTimerReset(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	t.Run("shouldWakeForStaleUpdate respects non-RL backoff instead of firing on every flyout open", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		d.now = func() time.Time { return now }
		d.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
			return watchdog.UpdateInfo{}, errors.New("temporary network glitch")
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
		a.updatePollCfg = defaultUpdatePollConfig()
		a.updatePollCfg.disableJitter = true

		a.CheckUpdate()
		a.wg.Wait()

		snap := a.svc.Snapshot()
		if a.shouldWakeForStaleUpdate(snap, now.Add(5*time.Second), 5*time.Minute) {
			t.Fatal("shouldWakeForStaleUpdate must NOT wake at +5s during 30s backoff")
		}
		if a.shouldWakeForStaleUpdate(snap, now.Add(29*time.Second), 5*time.Minute) {
			t.Fatal("shouldWakeForStaleUpdate must NOT wake at +29s during 30s backoff")
		}
		if !a.shouldWakeForStaleUpdate(snap, now.Add(30*time.Second), 5*time.Minute) {
			t.Fatal("shouldWakeForStaleUpdate must wake once 30s backoff expires")
		}
	})

	t.Run("runAutoUpdateLoop honors rateLimitedUntil on ToggleAutoUpdate wake", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		now := time.Date(2026, 12, 31, 11, 0, 0, 0, time.UTC)
		var nowMu sync.Mutex
		d.now = func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return now
		}
		var calls atomic.Int32
		d.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
			calls.Add(1)
			return watchdog.UpdateInfo{}, &updater.RateLimitError{StatusCode: 429, RetryAfter: 20 * time.Minute}
		}
		appCfg := appcfg.Default().Normalize()
		appCfg.AutoUpdateCheck = false
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		a, wd := initTrayAdapter(ctx, cancel, config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, nil, appCfg, "", nil, d)
		a.updatePollCfg = updatePollConfig{
			initialDelay:     5 * time.Millisecond,
			pollInterval:     time.Hour,
			staleAfter:       5 * time.Minute,
			powerResumeDelay: 5 * time.Millisecond,
			backoff:          []time.Duration{30 * time.Second},
			rateLimitMin:     15 * time.Minute,
			rateLimitMax:     60 * time.Minute,
			disableJitter:    true,
		}

		// Manual CheckUpdate records a 20m rate limit window.
		a.CheckUpdate()
		a.wg.Wait()
		if calls.Load() != 1 {
			t.Fatalf("calls after manual check = %d; want 1", calls.Load())
		}

		loopStep := make(chan struct{}, 4)
		a.updateLoopHook = func() {
			select {
			case loopStep <- struct{}{}:
			default:
			}
		}
		a.spawn(a.runAutoUpdateLoop)
		a.ToggleAutoUpdate()
		select {
		case <-loopStep:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for auto-update loop to defer after ToggleAutoUpdate")
		}
		if calls.Load() != 1 {
			t.Fatalf("ToggleAutoUpdate during rate limit fired extra check: calls=%d", calls.Load())
		}

		cancel()
		wd.Stop()
		a.closeAndWait()
	})

	t.Run("manual CheckUpdate resets auto-poll schedule instead of firing right after", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
		var nowMu sync.Mutex
		d.now = func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return now
		}
		var calls atomic.Int32
		checkDone := make(chan struct{}, 1)
		d.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
			calls.Add(1)
			select {
			case checkDone <- struct{}{}:
			default:
			}
			return watchdog.UpdateInfo{Available: false}, nil
		}
		appCfg := appcfg.Default().Normalize()
		appCfg.AutoUpdateCheck = true
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		a, wd := initTrayAdapter(ctx, cancel, config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, nil, appCfg, "", nil, d)
		a.updatePollCfg = updatePollConfig{
			initialDelay:     2 * time.Second,
			pollInterval:     time.Hour,
			staleAfter:       5 * time.Minute,
			powerResumeDelay: 5 * time.Millisecond,
			backoff:          []time.Duration{30 * time.Second},
			rateLimitMin:     15 * time.Minute,
			rateLimitMax:     60 * time.Minute,
			disableJitter:    true,
		}
		loopStep := make(chan struct{}, 4)
		a.updateLoopHook = func() {
			select {
			case loopStep <- struct{}{}:
			default:
			}
		}
		a.spawn(a.runAutoUpdateLoop)

		// Perform manual check before initialDelay expires; loop must reschedule for 1h.
		a.CheckUpdate()
		select {
		case <-checkDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for manual CheckUpdate")
		}
		a.wakeUpdateLoop()
		select {
		case <-loopStep:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for auto-update loop reschedule")
		}
		if calls.Load() != 1 {
			t.Fatalf("auto-poll fired immediately after manual CheckUpdate: calls=%d; want 1", calls.Load())
		}

		cancel()
		wd.Stop()
		a.closeAndWait()
	})

	t.Run("prevents concurrent auto-poll and manual CheckUpdate", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		done := make(chan struct{}, 1)
		var inFlight, maxInFlight, calls atomic.Int32
		d.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
			calls.Add(1)
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
			inFlight.Add(-1)
			select {
			case done <- struct{}{}:
			default:
			}
			return watchdog.UpdateInfo{Available: false}, nil
		}
		appCfg := appcfg.Default().Normalize()
		appCfg.AutoUpdateCheck = true
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		a, wd := initTrayAdapter(ctx, cancel, config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, nil, appCfg, "", nil, d)
		a.updatePollCfg = updatePollConfig{
			initialDelay:     5 * time.Millisecond,
			pollInterval:     time.Hour,
			staleAfter:       5 * time.Minute,
			powerResumeDelay: 5 * time.Millisecond,
			backoff:          []time.Duration{30 * time.Second},
			rateLimitMin:     15 * time.Minute,
			rateLimitMax:     60 * time.Minute,
			disableJitter:    true,
		}
		loopStep := make(chan struct{}, 4)
		a.updateLoopHook = func() {
			select {
			case loopStep <- struct{}{}:
			default:
			}
		}
		a.spawn(a.runAutoUpdateLoop)
		<-entered
		// Manual CheckUpdate while auto-poll is in-flight must not launch a parallel check.
		a.CheckUpdate()
		close(release)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for auto-poll check to finish")
		}
		select {
		case <-loopStep:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for auto-poll loop step completion")
		}

		cancel()
		wd.Stop()
		a.closeAndWait()
		if maxInFlight.Load() > 1 || calls.Load() != 1 {
			t.Fatalf("overlapping checks detected: maxInFlight=%d calls=%d", maxInFlight.Load(), calls.Load())
		}
	})
}

func TestTrayUpdateStatusRaceAndTempDirCleanup(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	t.Run("clearCheckingStatus only clears checking state and never clobbers downloading", func(t *testing.T) {
		a := &trayAdapter{}
		a.setUpdateStatus("downloading", 45, "")
		a.clearCheckingStatus()
		st, prog, _ := a.updateStatus()
		if st != "downloading" || prog != 45 {
			t.Fatalf("clearCheckingStatus clobbered downloading state: state=%q prog=%d", st, prog)
		}

		a.setUpdateStatus("checking", 0, "")
		a.clearCheckingStatus()
		st, prog, errMsg := a.updateStatus()
		if st != "" || prog != 0 || errMsg != "" {
			t.Fatalf("clearCheckingStatus did not clear checking state: state=%q prog=%d err=%q", st, prog, errMsg)
		}
	})

	t.Run("InstallUpdate blocked while CheckUpdate is busy", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		d.checkUpdate = func(context.Context) (watchdog.UpdateInfo, error) {
			entered <- struct{}{}
			<-release
			return watchdog.UpdateInfo{Available: false}, nil
		}
		var installCalled atomic.Bool
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cfg := config{Tray: true, DryRun: false, Concurrency: 4, Timeout: time.Second, MinPass: 9}
		svc := newWatchdogService(cfg, appcfg.Default().Normalize(), d, nil, nil, nil)
		a := &trayAdapter{
			ctx: ctx, cancel: cancel, cfg: cfg, svc: svc, d: d,
			updateHooks: trayUpdateHooks{
				fetchAsset: func(context.Context, string) (updater.ReleaseAsset, bool, error) {
					installCalled.Store(true)
					return updater.ReleaseAsset{}, false, nil
				},
			},
		}

		a.CheckUpdate()
		<-entered
		a.InstallUpdate()
		close(release)
		a.closeAndWait()
		if installCalled.Load() {
			t.Fatal("InstallUpdate must not overlap an in-flight CheckUpdate")
		}
	})

	t.Run("downloadAndApplyDirect always cleans up tmpDir on download or apply timeout", func(t *testing.T) {
		asset := updater.ReleaseAsset{
			Tag:         "v2.4.0",
			DownloadURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/download/v2.4.0/Spotify-ipfinder.exe",
			SHA256:      strings.Repeat("aa", 32),
			Size:        100,
		}
		for _, tc := range []struct {
			name     string
			dlErr    error
			applyErr error
		}{
			{"download deadline exceeded", context.DeadlineExceeded, nil},
			{"apply deadline exceeded", nil, context.DeadlineExceeded},
			{"apply wait timeout", nil, elevate.ErrWaitTimeout},
		} {
			t.Run(tc.name, func(t *testing.T) {
				d, _, _ := newTestDeps(t)
				d.isAdmin = func() bool { return true }
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				cfg := config{Tray: true, DryRun: false, Concurrency: 4, Timeout: time.Second, MinPass: 9}
				svc := newWatchdogService(cfg, appcfg.Default().Normalize(), d, nil, nil, nil)
				var stagedDir string
				a := &trayAdapter{
					ctx: ctx, cancel: cancel, cfg: cfg, dataDir: t.TempDir(), svc: svc, d: d,
					updateHooks: trayUpdateHooks{
						fetchAsset: func(context.Context, string) (updater.ReleaseAsset, bool, error) {
							return asset, true, nil
						},
						downloadVerify: func(_ context.Context, _ updater.ReleaseAsset, dir string, _ func(int64, int64)) (string, error) {
							stagedDir = dir
							p := filepath.Join(dir, "u.exe.tmp")
							if err := os.WriteFile(p, []byte("MZ"), 0o600); err != nil {
								return "", err
							}
							if tc.dlErr != nil {
								return "", tc.dlErr
							}
							return p, nil
						},
						applyBinary: func(string, string, string) error {
							return tc.applyErr
						},
						needsElevation:   func(string) bool { return false },
						resolveExe:       func() (string, error) { return `C:\portable\Spotify-ipfinder.exe`, nil },
						secondaryExePath: func() string { return "" },
					},
				}

				a.InstallUpdate()
				a.closeAndWait()
				if stagedDir == "" {
					t.Fatal("expected stagedDir captured")
				}
				if _, err := os.Stat(stagedDir); !os.IsNotExist(err) {
					t.Fatalf("expected tmpDir %q cleaned up on failure, stat err=%v", stagedDir, err)
				}
			})
		}
	})
}
