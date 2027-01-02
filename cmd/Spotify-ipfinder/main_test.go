package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/doctor"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
)

func defaultDeps(cfg config) deps {
	return defaultDepsWithConfig(cfg, appcfg.Default().Normalize(), resolveBaseDir(), nil)
}

func parseFlags(args []string, stderr io.Writer) (config, error) {
	cfg, _, err := parseFlagsWithExplicit(args, stderr)
	return cfg, err
}

func parseFlagsWithExplicit(args []string, stderr io.Writer) (config, map[string]bool, error) {
	cfg, explicit, err := parseFlagsRaw(args, stderr)
	if err != nil {
		return config{}, nil, err
	}
	if err := validateMinPass(cfg); err != nil {
		return config{}, nil, err
	}
	return cfg, explicit, nil
}

func runWithConfig(ctx context.Context, cfg config, d deps) (int, bool) {
	return runWithAppConfig(ctx, cfg, nil, appcfg.Default().Normalize(), d)
}

func run(ctx context.Context, args []string, d deps) int {
	cfg, explicit, err := parseFlagsWithExplicit(args, d.stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprint(d.stderr, i18n.Tf("cli.err.params", err))
		return 2
	}
	code, _ := runWithAppConfig(ctx, cfg, explicit, appcfg.Default().Normalize(), d)
	return code
}

type cancelOnRead struct {
	started chan struct{}
	once    sync.Once
	block   <-chan struct{}
}

func (r *cancelOnRead) Read([]byte) (int, error) {
	r.once.Do(func() { close(r.started) })
	<-r.block
	return 0, io.EOF
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func newTestDeps(t *testing.T) (deps, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	i18n.Set(i18n.LangRU)
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	var stdout, stderr bytes.Buffer
	baseDir := t.TempDir()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex

	d := deps{
		baseDir:              baseDir,
		hostsPath:            filepath.Join(baseDir, "hosts"),
		theme:                ui.Theme{Color: false, Animate: false},
		explicitLang:         true,
		isStandalone:         func() bool { return false },
		isInputTTY:           func() bool { return false },
		isAdmin:              func() bool { return true },
		allowCustomHostsPath: true,
		relaunchAdmin:        func() error { return nil },
		relaunchWithArgs:     func([]string) error { return nil },
		readStatus: func(hostsPath, _ string) (hosts.Status, error) {
			return hosts.Status{HostsPath: hostsPath}, nil
		},
		spotifyRunning: func() bool { return false },
		restartSpotify: func(context.Context) error { return nil },
		loadIPs:        func(string) ([]string, error) { return []string{"1.1.1.1"}, nil },
		fetchOnlineIPs: func(context.Context, []string, *http.Client, int) ([]string, []string) {
			return []string{"8.8.8.8", "1.1.1.1"}, nil
		},
		fetchSmartCandidates: func(context.Context, *http.Client) ([]string, []string) { return nil, nil },
		fetchRegionalDomains: func(context.Context, *http.Client) []domains.DomainCheck { return nil },
		prober:               fakeScanProber{},
		checkStage1: func(_ context.Context, ips []string, onProgress func(done, total, alive int)) ([]string, error) {
			if onProgress != nil {
				onProgress(len(ips), len(ips), len(ips))
			}
			return ips, nil
		},
		fullCheck: func(_ context.Context, alive []string, checks []domains.DomainCheck, onProgress func(done, total int)) ([]probe.IPResult, error) {
			if onProgress != nil {
				onProgress(len(alive), len(alive))
			}
			return []probe.IPResult{
				{
					IP:            "1.1.1.1",
					PassedDomains: []string{"open.spotify.com", "api.spotify.com", "misc.scdn.co"},
					PassedCount:   15,
					TotalDomains:  len(checks),
					Latency:       42 * time.Millisecond,
				},
				{
					IP:            "8.8.8.8",
					PassedDomains: []string{"open.spotify.com"},
					PassedCount:   10,
					TotalDomains:  len(checks),
					LatencyFailed: true,
				},
			}, nil
		},
		runStep:       ui.RunStep,
		runMenu:       ui.RunMenu,
		runSelectIP:   ui.RunSelectIP,
		runConfirm:    ui.RunConfirm,
		saveIPs:       func(string, []string, []string, bool) error { return nil },
		writeResults:  func(string, time.Time, []storage.ResultEntry, int, int) error { return nil },
		updateHosts:   func(string, string, string, []string, []string) error { return nil },
		removeManaged: func(string, string, []string) error { return nil },
		restoreHosts:  func(string, string) error { return nil },
		flushDNS:      func(context.Context) error { return nil },
		doctorDeps: doctor.Deps{
			FindConflicts: func(string, []string) ([]hosts.Conflict, error) { return nil, nil },
			LightCheck: func(context.Context, string, []domains.DomainCheck) (bool, time.Duration) {
				return true, 42 * time.Millisecond
			},
			CheckIPv6:          func(context.Context, bool) doctor.IPv6Status { return doctor.IPv6Status{} },
			AutostartInstalled: func(context.Context) bool { return false },
			FindSpotify:        func() (string, bool) { return "", false },
			IsDirWritable:      func(string) bool { return true },
			CheckUpdate: func(context.Context, string) (doctor.ReleaseInfo, bool, error) {
				return doctor.ReleaseInfo{TagName: "v2.1.0"}, false, nil
			},
		},
		launchTrayDetached: func(string, []string) error { return nil },
		fileExists:         func(string) bool { return false },
		now: func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			now = now.Add(25 * time.Millisecond)
			return now
		},
		stdin:      strings.NewReader(""),
		stdout:     &stdout,
		stderr:     &stderr,
		sourceURLs: []string{"https://example.com/hosts"},
	}
	return d, &stdout, &stderr
}

func assertNoANSI(t *testing.T, label, s string) {
	t.Helper()
	if strings.ContainsRune(s, '\x1b') {
		t.Fatalf("%s must not emit ANSI escapes:\n%q", label, s)
	}
}

func TestParseFlags(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    config
		wantErr bool
	}{
		{
			name: "defaults",
			args: nil,
			want: config{Concurrency: defaultConcurrency, Timeout: defaultTimeout, MinPass: defaultMinPass},
		},
		{
			name: "all apply flags",
			args: []string{"--apply", "--auto", "--restart-spotify", "--extra-cdn", "--prune", "--no-color", "--concurrency", "16", "--timeout", "2s", "--min-pass", "22"},
			want: config{Apply: true, Auto: true, RestartSpotify: true, ExtraCDN: true, Prune: true, NoColor: true, Concurrency: 16, Timeout: 2 * time.Second, MinPass: 22},
		},
		{
			name: "equals value syntax and extra-cdn=false",
			args: []string{"--extra-cdn=false", "--no-color=true", "--concurrency=8", "--timeout=3s", "--min-pass=18"},
			want: config{ExtraCDN: false, NoColor: true, Concurrency: 8, Timeout: 3 * time.Second, MinPass: 18},
		},
		{name: "status alone", args: []string{"--status"}, want: config{Status: true, Concurrency: 32, Timeout: 4 * time.Second, MinPass: 9}},
		{name: "status skips min-pass max check", args: []string{"--status", "--min-pass", "99"}, want: config{Status: true, Concurrency: 32, Timeout: 4 * time.Second, MinPass: 99}},
		{name: "restore alone", args: []string{"--restore"}, want: config{Restore: true, Concurrency: 32, Timeout: 4 * time.Second, MinPass: 9}},
		{name: "version alone", args: []string{"--version"}, want: config{Version: true, Concurrency: 32, Timeout: 4 * time.Second, MinPass: 9}},
		{name: "conflict status and check", args: []string{"--status", "--check"}, wantErr: true},
		{name: "conflict status and apply", args: []string{"--status", "--apply"}, wantErr: true},
		{name: "conflict status and auto", args: []string{"--status", "--auto"}, wantErr: true},
		{name: "conflict status and restore", args: []string{"--status", "--restore"}, wantErr: true},
		{name: "conflict status and prune", args: []string{"--status", "--prune"}, wantErr: true},
		{name: "conflict apply and check", args: []string{"--apply", "--check"}, wantErr: true},
		{name: "conflict apply and restore", args: []string{"--apply", "--restore"}, wantErr: true},
		{name: "conflict restore and check", args: []string{"--restore", "--check"}, wantErr: true},
		{name: "conflict restore and auto", args: []string{"--restore", "--auto"}, wantErr: true},
		{name: "conflict restore and prune", args: []string{"--restore", "--prune"}, wantErr: true},
		{name: "conflict restore and extra-cdn", args: []string{"--restore", "--extra-cdn"}, wantErr: true},
		{name: "conflict check and auto", args: []string{"--check", "--auto"}, wantErr: true},
		{name: "conflict check and prune", args: []string{"--check", "--prune"}, wantErr: true},
		{name: "min-pass exceeds base domains", args: []string{"--min-pass", "19"}, wantErr: true},
		{name: "min-pass exceeds extra-cdn domains", args: []string{"--extra-cdn", "--min-pass", "23"}, wantErr: true},
		{name: "invalid concurrency zero", args: []string{"--concurrency", "0"}, wantErr: true},
		{name: "invalid timeout", args: []string{"--timeout", "0s"}, wantErr: true},
		{name: "invalid min-pass", args: []string{"--min-pass", "0"}, wantErr: true},
		{name: "unknown flag", args: []string{"--does-not-exist"}, wantErr: true},
		{name: "unexpected positional arg", args: []string{"check"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			got, err := parseFlags(tt.args, &stderr)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error for args %v, got nil", tt.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestBuildForwardArgs(t *testing.T) {
	defaults := config{Concurrency: defaultConcurrency, Timeout: defaultTimeout, MinPass: defaultMinPass}
	if got := buildForwardArgs(defaults, nil, "--apply"); !slices.Equal(got, []string{"--apply"}) {
		t.Fatalf("got %v, want [--apply]", got)
	}
	full := config{
		ExtraCDN:       true,
		Prune:          true,
		NoColor:        true,
		RestartSpotify: true,
		Concurrency:    16,
		Timeout:        2 * time.Second,
		MinPass:        12,
	}
	want := []string{"--apply", "--extra-cdn", "--prune", "--no-color", "--restart-spotify", "--concurrency", "16", "--timeout", "2s", "--min-pass", "12"}
	if got := buildForwardArgs(full, nil, "--apply"); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestStatusModeAndHeaderFormatting(t *testing.T) {
	t.Run("active with cover and no UAC", func(t *testing.T) {
		d, stdout, stderr := newTestDeps(t)
		d.theme = ui.Theme{Color: true, Animate: true}
		d.isAdmin = func() bool { t.Fatal("--status must not call isAdmin"); return false }
		d.readStatus = func(hostsPath, _ string) (hosts.Status, error) {
			return hosts.Status{
				Active:        true,
				IP:            "37.221.93.128",
				Domains:       make([]string, 17),
				HasLikedCover: true,
				HasOrigBackup: true,
				HostsPath:     hostsPath,
			}, nil
		}
		d.spotifyRunning = func() bool { return true }

		if code := run(context.Background(), []string{"--status", "--no-color"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		out := stdout.String()
		assertNoANSI(t, "status stdout", out)
		assertNoANSI(t, "status stderr", stderr.String())
		for _, want := range []string{"Активен: 37.221.93.128 · 17 доменов · Обложки ✅", "hosts.orig.backup", "1 IP в ips.txt", "Запущен"} {
			if !strings.Contains(out, want) {
				t.Errorf("status output missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("inactive and readStatus error returns exit 1 with warning", func(t *testing.T) {
		d, stdout, stderr := newTestDeps(t)
		d.readStatus = func(string, string) (hosts.Status, error) { return hosts.Status{}, errors.New("denied") }
		if code := run(context.Background(), []string{"--status", "--no-color"}, d); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "denied") {
			t.Fatalf("expected readStatus error in stderr: %q", stderr.String())
		}
		out := stdout.String()
		if !strings.Contains(out, "hosts: стандартный · Обложки не настроены") || !strings.Contains(out, "Стандартный") {
			t.Fatalf("unexpected inactive status output:\n%s", out)
		}
		if got := formatHeaderStatus(ui.StatusInfo{Active: true, IP: "1.2.3.4", DomainCount: 5}); !strings.Contains(got, "Обложки —") {
			t.Fatalf("unexpected header without cover: %q", got)
		}
	})
}

func TestHomeMenu(t *testing.T) {
	t.Run("empty enter applies as admin", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.stdin = strings.NewReader("\n2\n")
		var updatedIP string
		d.updateHosts = func(_, _, ip string, _, _ []string) error { updatedIP = ip; return nil }

		if code := run(context.Background(), []string{"--no-color"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if updatedIP != "8.8.8.8" {
			t.Fatalf("updatedIP = %q, want 8.8.8.8", updatedIP)
		}
		assertNoANSI(t, "home menu stdout", stdout.String())
		if !strings.Contains(stdout.String(), "Найти и применить лучший IP") {
			t.Fatalf("expected home menu in stdout:\n%s", stdout.String())
		}
	})

	t.Run("choice 1 non-admin elevates with --apply and forwarded flags", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.isAdmin = func() bool { return false }
		d.stdin = strings.NewReader("1\n")
		var gotArgs []string
		d.relaunchWithArgs = func(args []string) error { gotArgs = args; return nil }

		if code := run(context.Background(), []string{"--extra-cdn", "--prune", "--restart-spotify", "--no-color"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		wantArgs := []string{"--apply", "--extra-cdn", "--prune", "--no-color", "--restart-spotify"}
		if !slices.Equal(gotArgs, wantArgs) {
			t.Fatalf("gotArgs = %v, want %v", gotArgs, wantArgs)
		}
		if !strings.Contains(stdout.String(), "обновления hosts") {
			t.Fatalf("expected permission notice:\n%s", stdout.String())
		}
	})

	t.Run("choice 2 checks without UAC", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.isAdmin = func() bool { t.Fatal("choice 2 must not require admin"); return false }
		d.stdin = strings.NewReader("2\n\n0\n")

		if code := run(context.Background(), []string{"--no-color"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		out := stdout.String()
		for _, want := range []string{"Режим --check", "вернуться в меню", "До встречи!"} {
			if !strings.Contains(out, want) {
				t.Fatalf("expected %q in output:\n%s", want, out)
			}
		}
	})

	t.Run("choice 3 launches tray detached without pausing", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.stdin = strings.NewReader("3\n")
		var gotArgs []string
		d.launchTrayDetached = func(_ string, args []string) error { gotArgs = args; return nil }
		code, skipPause := runWithConfig(context.Background(), config{Concurrency: 32, Timeout: 4 * time.Second, MinPass: 9, NoColor: true, DataDir: d.baseDir}, d)
		if code != 0 || !skipPause || !slices.Equal(gotArgs, []string{"--tray", "--data-dir", d.baseDir}) {
			t.Fatalf("code=%d skipPause=%v gotArgs=%v", code, skipPause, gotArgs)
		}
		if !strings.Contains(stdout.String(), "Трей запущен рядом с часами") {
			t.Fatalf("stdout=%q", stdout.String())
		}
	})

	t.Run("choice 4 shows doctor returns to menu then invalid retry and 0 exits cleanly", func(t *testing.T) {
		d, stdout, stderr := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.stdin = strings.NewReader("4\n\nbad\n0\n")

		code, skipPause := runWithConfig(context.Background(), config{Concurrency: 32, Timeout: 4 * time.Second, MinPass: 9, NoColor: true}, d)
		if code != 0 || !skipPause {
			t.Fatalf("code=%d skipPause=%v; want 0, true", code, skipPause)
		}
		if !strings.Contains(stdout.String(), "Стандартный") || !strings.Contains(stdout.String(), "До встречи!") {
			t.Fatalf("unexpected stdout:\n%s", stdout.String())
		}
		if !strings.Contains(stderr.String(), "Неверный выбор") {
			t.Fatalf("expected invalid choice warning:\n%s", stderr.String())
		}
	})

	t.Run("choice 4 cancelled on doctor wait returns cleanly", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.stdin = strings.NewReader("4\n")

		code, skipPause := runWithConfig(context.Background(), config{Concurrency: 32, Timeout: 4 * time.Second, MinPass: 9, NoColor: true}, d)
		if code != 0 || !skipPause {
			t.Fatalf("code=%d skipPause=%v; want 0, true", code, skipPause)
		}
	})

	t.Run("choice 5 restores as admin and elevates as non-admin", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.isAdmin = func() bool { return false }
		d.stdin = strings.NewReader("5\n")
		var gotArgs []string
		d.relaunchWithArgs = func(args []string) error { gotArgs = args; return nil }
		if code := run(context.Background(), []string{"--restart-spotify"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if !slices.Equal(gotArgs, []string{"--restore", "--restart-spotify"}) || !strings.Contains(stdout.String(), "восстановления hosts") {
			t.Fatalf("gotArgs=%v stdout=%q", gotArgs, stdout.String())
		}

		d2, stdout2, _ := newTestDeps(t)
		d2.isInputTTY = func() bool { return true }
		d2.stdin = strings.NewReader("5\n")
		removed := false
		d2.removeManaged = func(string, string, []string) error { removed = true; return nil }
		if code := run(context.Background(), nil, d2); code != 0 || !removed || !strings.Contains(stdout2.String(), "Восстановление завершено") {
			t.Fatalf("code=%d removed=%v stdout=%q", code, removed, stdout2.String())
		}
	})

	t.Run("EOF, invalid EOF, read error, and Ctrl+C", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.stdin = strings.NewReader("")
		if code, skip := runWithConfig(context.Background(), config{Concurrency: 32, Timeout: 4 * time.Second, MinPass: 9}, d); code != 0 || !skip {
			t.Fatalf("empty EOF: code=%d skip=%v", code, skip)
		}

		d.stdin = strings.NewReader("oops")
		if code := run(context.Background(), nil, d); code != 1 {
			t.Fatalf("invalid EOF: code=%d, want 1", code)
		}

		d.stdin = errReader{err: errors.New("tty read err")}
		if code := run(context.Background(), nil, d); code != 1 {
			t.Fatalf("read error: code=%d, want 1", code)
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		d.stdin = strings.NewReader("1\n")
		if code := run(ctx, nil, d); code != 1 {
			t.Fatalf("cancelled ctx: code=%d, want 1", code)
		}
	})
}

func TestMaybeRestartSpotify(t *testing.T) {
	t.Run("not running returns empty", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.spotifyRunning = func() bool { return false }
		if got := maybeRestartSpotify(context.Background(), config{RestartSpotify: true}, d); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})

	t.Run("flag restarts immediately and handles error", func(t *testing.T) {
		d, stdout, stderr := newTestDeps(t)
		d.spotifyRunning = func() bool { return true }
		restarted := false
		d.restartSpotify = func(context.Context) error { restarted = true; return nil }
		if got := maybeRestartSpotify(context.Background(), config{RestartSpotify: true}, d); !restarted || got != "Spotify перезапущен" || !strings.Contains(stdout.String(), "перезапущен") {
			t.Fatalf("restarted=%v got=%q stdout=%q", restarted, got, stdout.String())
		}

		d.restartSpotify = func(context.Context) error { return errors.New("access denied") }
		if got := maybeRestartSpotify(context.Background(), config{RestartSpotify: true}, d); !strings.Contains(got, "вручную") || !strings.Contains(stderr.String(), "access denied") {
			t.Fatalf("got=%q stderr=%q", got, stderr.String())
		}
	})

	t.Run("interactive prompt answers", func(t *testing.T) {
		cases := []struct {
			input       string
			wantRestart bool
			wantSubstr  string
		}{
			{"\n", true, "перезапущен"},
			{"y\n", true, "перезапущен"},
			{"д\n", true, "перезапущен"},
			{"n\n", false, "Перезапустите Spotify"},
			{"", false, "Перезапустите Spotify"},
		}
		for _, tc := range cases {
			d, _, _ := newTestDeps(t)
			d.spotifyRunning = func() bool { return true }
			d.isInputTTY = func() bool { return true }
			d.stdin = strings.NewReader(tc.input)
			restarted := false
			d.restartSpotify = func(context.Context) error { restarted = true; return nil }
			got := maybeRestartSpotify(context.Background(), config{}, d)
			if restarted != tc.wantRestart || !strings.Contains(got, tc.wantSubstr) {
				t.Errorf("input=%q: restarted=%v (want %v), got=%q (want %q)", tc.input, restarted, tc.wantRestart, got, tc.wantSubstr)
			}
		}
	})

	t.Run("non-TTY and auto show reminder", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.spotifyRunning = func() bool { return true }
		d.restartSpotify = func(context.Context) error { t.Fatal("must not auto-restart"); return nil }
		if got := maybeRestartSpotify(context.Background(), config{}, d); !strings.Contains(got, "Перезапустите Spotify") {
			t.Fatalf("non-TTY got %q", got)
		}
		d.isInputTTY = func() bool { return true }
		if got := maybeRestartSpotify(context.Background(), config{Auto: true}, d); !strings.Contains(got, "Перезапустите Spotify") {
			t.Fatalf("auto got %q", got)
		}
	})
}

func TestMergeCandidates(t *testing.T) {
	got := mergeCandidates([]string{"1.1.1.1", " 2.2.2.2 ", "", "1.1.1.1"}, []string{"2.2.2.2", "3.3.3.3", "  "})
	if !slices.Equal(got, []string{"1.1.1.1", "2.2.2.2", "3.3.3.3"}) {
		t.Fatalf("got %v", got)
	}
	if got := mergeCandidates(nil, nil); len(got) != 0 {
		t.Fatalf("expected empty slice, got %v", got)
	}
}

func TestToResultEntriesFilterAndTableRows(t *testing.T) {
	results := []probe.IPResult{
		{IP: "1.1.1.1", PassedDomains: []string{"open.spotify.com", "misc.scdn.co"}, PassedCount: 16, TotalDomains: 18, Latency: 45 * time.Millisecond},
		{IP: "2.2.2.2", PassedDomains: []string{"open.spotify.com"}, PassedCount: 9, TotalDomains: 18, LatencyFailed: true},
		{IP: "3.3.3.3", PassedCount: 8, TotalDomains: 18, Latency: 10 * time.Millisecond},
	}
	entries := toResultEntries(results, 9)
	if !entries[0].Working || !entries[1].Working || entries[2].Working || !entries[1].LatencyFailed {
		t.Fatalf("unexpected entries: %+v", entries)
	}
	working := filterWorking(results, 9)
	if len(working) != 2 {
		t.Fatalf("expected 2 working IPs, got %d", len(working))
	}
	rows := toTableRows(working, 18, 9)
	if !rows[0].MiscOK || rows[1].MiscOK || rows[0].Index != 1 || rows[1].Index != 2 {
		t.Fatalf("unexpected rows: %+v", rows)
	}
	var buf bytes.Buffer
	ui.RenderWorkingTable(&buf, ui.Theme{}, rows, 18)
	out := buf.String()
	assertNoANSI(t, "plain table", out)
	for _, want := range []string{"Обложки", "🏆 Лучший", "● Работает", "1.1.1.1", "2.2.2.2", "ошибка"} {
		if !strings.Contains(out, want) {
			t.Errorf("table missing %q:\n%s", want, out)
		}
	}
}

func TestSelectIP(t *testing.T) {
	working := []probe.IPResult{
		{IP: "1.1.1.1", PassedCount: 15, TotalDomains: 18, Latency: 20 * time.Millisecond},
		{IP: "8.8.8.8", PassedCount: 12, TotalDomains: 18, LatencyFailed: true},
	}
	tests := []struct {
		name    string
		input   string
		wantIP  string
		wantErr bool
	}{
		{"default enter", "\n", "1.1.1.1", false},
		{"whitespace enter", "   \r\n", "1.1.1.1", false},
		{"immediate eof returns error", "", "", true},
		{"valid second", "2\n", "8.8.8.8", false},
		{"invalid then valid", "abc\n99\n2\n", "8.8.8.8", false},
		{"invalid eof", "abc", "", true},
		{"too many invalid", "x\ny\nz\n0\n-1\n", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			got, err := selectIP(context.Background(), strings.NewReader(tt.input), &out, ui.Theme{}, working)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil || got.IP != tt.wantIP {
				t.Fatalf("got=(%+v, %v), want IP %q", got, err, tt.wantIP)
			}
			if !strings.Contains(out.String(), "Выберите номер") {
				t.Fatalf("expected select prompt, got %q", out.String())
			}
		})
	}

	t.Run("empty, read error, and cancel", func(t *testing.T) {
		var out bytes.Buffer
		if _, err := selectIP(context.Background(), strings.NewReader("\n"), &out, ui.Theme{}, nil); err == nil {
			t.Fatal("expected error for empty working list")
		}
		if _, err := selectIP(context.Background(), errReader{err: errors.New("broken pipe")}, &out, ui.Theme{}, working); err == nil || !strings.Contains(err.Error(), "broken pipe") {
			t.Fatalf("expected broken pipe error, got: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		started := make(chan struct{})
		block := make(chan struct{})
		t.Cleanup(func() { close(block) })
		go func() {
			<-started
			cancel()
		}()
		if _, err := selectIP(ctx, &cancelOnRead{started: started, block: block}, &out, ui.Theme{}, working); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got: %v", err)
		}
	})
}

func TestRunVersionHelpAndElevation(t *testing.T) {
	d, stdout, stderr := newTestDeps(t)
	d.theme = ui.Theme{Color: true, Animate: true}
	d.isAdmin = func() bool { t.Fatal("--version must not check elevation"); return false }

	if code := run(context.Background(), []string{"--version"}, d); code != 0 {
		t.Fatalf("version exit code = %d, want 0", code)
	}
	assertNoANSI(t, "version", stdout.String())
	if appVersion != "2.3.10" {
		t.Fatalf("appVersion = %q, want 2.3.10", appVersion)
	}
	if !strings.Contains(stdout.String(), appName) || !strings.Contains(stdout.String(), "v2.3.10") {
		t.Fatalf("unexpected version output: %q", stdout.String())
	}

	stderr.Reset()
	if code := run(context.Background(), []string{"--help"}, d); code != 0 {
		t.Fatalf("help exit code = %d, want 0", code)
	}
	for _, flagName := range []string{"-apply", "-check", "-status", "-auto", "-restart-spotify", "-extra-cdn", "-prune", "-restore", "-concurrency", "-timeout", "-min-pass", "-no-color", "-lang", "-version"} {
		if !strings.Contains(stderr.String(), flagName) {
			t.Errorf("--help missing %s", flagName)
		}
	}
	if code := run(context.Background(), []string{"--min-pass", "0"}, d); code != 2 {
		t.Fatalf("invalid flag exit code = %d, want 2", code)
	}

	t.Run("elevation success and error", func(t *testing.T) {
		d2, out2, err2 := newTestDeps(t)
		relaunched := false
		d2.isAdmin = func() bool { return false }
		d2.relaunchAdmin = func() error { relaunched = true; return nil }
		if code := run(context.Background(), []string{"--auto"}, d2); code != 0 || !relaunched || !strings.Contains(out2.String(), "Требуются права администратора") {
			t.Fatalf("code=%d relaunched=%v out=%q", code, relaunched, out2.String())
		}
		d2.relaunchAdmin = func() error { return errors.New("cancelled") }
		if code := run(context.Background(), []string{"--restore"}, d2); code != 1 || !strings.Contains(err2.String(), "cancelled") {
			t.Fatalf("code=%d err=%q", code, err2.String())
		}
	})
}

func TestRunCheckAutoAndInteractive(t *testing.T) {
	t.Run("check mode no-color compact paths", func(t *testing.T) {
		d, stdout, stderr := newTestDeps(t)
		d.theme = ui.Theme{Color: true, Animate: true}
		d.isAdmin = func() bool { t.Fatal("--check must not call isAdmin"); return false }
		d.saveIPs = func(string, []string, []string, bool) error { t.Fatal("--check must not save ips.txt"); return nil }
		d.updateHosts = func(string, string, string, []string, []string) error {
			t.Fatal("--check must not update hosts")
			return nil
		}
		d.writeResults = func(string, time.Time, []storage.ResultEntry, int, int) error {
			t.Fatal("--check must not write results.txt")
			return nil
		}
		d.saveResultsJSON = func(string, storage.ResultsSnapshot) error {
			t.Fatal("--check must not write results.json")
			return nil
		}
		if code := run(context.Background(), []string{"--check", "--no-color"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		out := stdout.String()
		assertNoANSI(t, "check stdout", out)
		assertNoANSI(t, "check stderr", stderr.String())
		for _, want := range []string{"Источники", "Кандидаты", "Доступность", "Домены и обложки", "🏆 Лучший", "не изменены"} {
			if !strings.Contains(out, want) {
				t.Errorf("check output missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("auto prune extra-cdn and restart-spotify", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		var savedPrune, flushed, restarted bool
		d.spotifyRunning = func() bool { return true }
		d.restartSpotify = func(context.Context) error { restarted = true; return nil }
		d.saveIPs = func(_ string, _, _ []string, pruneDead bool) error { savedPrune = pruneDead; return nil }
		d.updateHosts = func(_, _, ip string, passed, managed []string) error {
			if ip != "1.1.1.1" || len(passed) == 0 || len(managed) != 22 {
				t.Fatalf("unexpected updateHosts: ip=%s managed=%d", ip, len(managed))
			}
			return nil
		}
		d.flushDNS = func(context.Context) error { flushed = true; return nil }
		if code := run(context.Background(), []string{"--apply", "--auto", "--prune", "--extra-cdn", "--restart-spotify"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		out := stdout.String()
		if !savedPrune || !flushed || !restarted || !strings.Contains(out, "Автовыбор") || !strings.Contains(out, "Spotify перезапущен") {
			t.Fatalf("savedPrune=%v flushed=%v restarted=%v out=%q", savedPrune, flushed, restarted, out)
		}
	})

	t.Run("piped no-flag defaults to apply without home menu", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.stdin = strings.NewReader("2\n")
		var updatedIP string
		d.updateHosts = func(_, _, ip string, _, _ []string) error { updatedIP = ip; return nil }
		if code := run(context.Background(), nil, d); code != 0 || updatedIP != "8.8.8.8" {
			t.Fatalf("code=%d updatedIP=%q", code, updatedIP)
		}
		if strings.Contains(stdout.String(), "Выберите действие") || !strings.Contains(stdout.String(), "Обложки (misc.scdn.co): —") {
			t.Fatalf("unexpected piped output:\n%s", stdout.String())
		}
	})

	t.Run("non-fatal warnings preserve exit 0", func(t *testing.T) {
		d, stdout, stderr := newTestDeps(t)
		d.loadIPs = func(string) ([]string, error) { return nil, errors.New("av lock") }
		d.saveIPs = func(string, []string, []string, bool) error { t.Fatal("must skip saveIPs"); return nil }
		d.writeResults = func(string, time.Time, []storage.ResultEntry, int, int) error { return errors.New("disk full") }
		d.flushDNS = func(context.Context) error { return errors.New("dns fail") }
		if code := run(context.Background(), []string{"--auto"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		for _, want := range []string{"av lock", "disk full", "dns fail"} {
			if !strings.Contains(stderr.String(), want) {
				t.Errorf("stderr missing %q: %q", want, stderr.String())
			}
		}
		if !strings.Contains(stdout.String(), "не удалось сбросить") {
			t.Errorf("expected DNS failure in summary: %q", stdout.String())
		}

		d2, _, err2 := newTestDeps(t)
		d2.saveIPs = func(string, []string, []string, bool) error { return errors.New("ips readonly") }
		if code := run(context.Background(), []string{"--auto"}, d2); code != 0 || !strings.Contains(err2.String(), "ips readonly") {
			t.Fatalf("code=%d stderr=%q", code, err2.String())
		}
	})
}

func TestEmptyStatesAndErrors(t *testing.T) {
	t.Run("zero candidates shows empty state hints", func(t *testing.T) {
		d, stdout, stderr := newTestDeps(t)
		d.loadIPs = func(string) ([]string, error) { return nil, nil }
		d.fetchOnlineIPs = func(context.Context, []string, *http.Client, int) ([]string, []string) {
			return nil, []string{"timeout"}
		}
		if code := run(context.Background(), []string{"--check"}, d); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		out := stdout.String()
		for _, want := range []string{"Не найдено ни одного IP-кандидата", "--doctor", "--restore", "ips.txt"} {
			if !strings.Contains(out, want) {
				t.Errorf("empty state missing %q:\n%s", want, out)
			}
		}
		if !strings.Contains(stderr.String(), "timeout") {
			t.Fatalf("expected warning in stderr: %q", stderr.String())
		}
	})

	t.Run("zero alive shows empty state hints", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.checkStage1 = func(context.Context, []string, func(done, total, alive int)) ([]string, error) {
			return nil, nil
		}
		if code := run(context.Background(), []string{"--check"}, d); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		for _, want := range []string{"open.spotify.com", "--extra-cdn", "--doctor"} {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("empty state missing %q:\n%s", want, stdout.String())
			}
		}
	})

	t.Run("zero working shows empty state for check and apply", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		if code := run(context.Background(), []string{"--check", "--min-pass", "18"}, d); code != 1 {
			t.Fatalf("check exit code = %d, want 1", code)
		}
		for _, want := range []string{"не найдены", "--min-pass", "--extra-cdn", "--doctor", "--restore"} {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("check empty state missing %q:\n%s", want, stdout.String())
			}
		}

		d2, stdout2, _ := newTestDeps(t)
		d2.saveIPs = func(string, []string, []string, bool) error { t.Fatal("must not call saveIPs"); return nil }
		if code := run(context.Background(), []string{"--apply", "--min-pass", "18"}, d2); code != 1 {
			t.Fatalf("apply exit code = %d, want 1", code)
		}
		if !strings.Contains(stdout2.String(), "не найдены") {
			t.Fatalf("expected empty state on apply:\n%s", stdout2.String())
		}
	})

	t.Run("stage1, stage2, updateHosts, and cancellation errors", func(t *testing.T) {
		d, _, stderr := newTestDeps(t)
		d.checkStage1 = func(context.Context, []string, func(done, total, alive int)) ([]string, error) {
			return nil, errors.New("canceled1")
		}
		if code := run(context.Background(), []string{"--check"}, d); code != 1 || !strings.Contains(stderr.String(), "canceled1") {
			t.Fatalf("stage1: code=%d stderr=%q", code, stderr.String())
		}

		d2, _, err2 := newTestDeps(t)
		d2.fullCheck = func(context.Context, []string, []domains.DomainCheck, func(done, total int)) ([]probe.IPResult, error) {
			return nil, errors.New("boom2")
		}
		if code := run(context.Background(), []string{"--check"}, d2); code != 1 || !strings.Contains(err2.String(), "boom2") {
			t.Fatalf("stage2: code=%d stderr=%q", code, err2.String())
		}

		d3, _, err3 := newTestDeps(t)
		d3.updateHosts = func(string, string, string, []string, []string) error { return errors.New("locked") }
		if code := run(context.Background(), []string{"--auto"}, d3); code != 1 || !strings.Contains(err3.String(), "locked") {
			t.Fatalf("updateHosts: code=%d stderr=%q", code, err3.String())
		}

		ctx, cancel := context.WithCancel(context.Background())
		d4, _, err4 := newTestDeps(t)
		d4.fetchOnlineIPs = func(context.Context, []string, *http.Client, int) ([]string, []string) {
			cancel()
			return []string{"8.8.8.8"}, []string{"partial warn"}
		}
		if code := run(ctx, []string{"--auto"}, d4); code != 1 || !strings.Contains(err4.String(), "partial warn") {
			t.Fatalf("cancel fetch: code=%d stderr=%q", code, err4.String())
		}

		ctx2, cancel2 := context.WithCancel(context.Background())
		d5, _, _ := newTestDeps(t)
		d5.saveIPs = func(string, []string, []string, bool) error { cancel2(); return nil }
		d5.updateHosts = func(string, string, string, []string, []string) error { t.Fatal("must not updateHosts"); return nil }
		if code := run(ctx2, []string{"--auto"}, d5); code != 1 {
			t.Fatalf("cancel save: code=%d, want 1", code)
		}
	})
}

func TestRunRestore(t *testing.T) {
	t.Run("restores from orig backup and restarts spotify", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.fileExists = func(path string) bool { return strings.HasSuffix(path, hosts.OrigBackupName) }
		d.spotifyRunning = func() bool { return true }
		restored, restarted := false, false
		d.restoreHosts = func(string, string) error { restored = true; return nil }
		d.restartSpotify = func(context.Context) error { restarted = true; return nil }
		if code := run(context.Background(), []string{"--restore", "--restart-spotify"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if !restored || !restarted || !strings.Contains(stdout.String(), "Spotify перезапущен") {
			t.Fatalf("restored=%v restarted=%v stdout=%q", restored, restarted, stdout.String())
		}
	})

	t.Run("removes managed block and handles dns warning", func(t *testing.T) {
		d, stdout, stderr := newTestDeps(t)
		d.flushDNS = func(context.Context) error { return errors.New("dns locked") }
		removed := false
		d.removeManaged = func(_, _ string, managed []string) error {
			removed = len(managed) == 22
			return nil
		}
		if code := run(context.Background(), []string{"--restore"}, d); code != 0 || !removed {
			t.Fatalf("code=%d removed=%v", code, removed)
		}
		if !strings.Contains(stdout.String(), "не найдена") || !strings.Contains(stderr.String(), "dns locked") {
			t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})

	t.Run("restore and removeManaged errors", func(t *testing.T) {
		d, _, stderr := newTestDeps(t)
		d.fileExists = func(string) bool { return true }
		d.restoreHosts = func(string, string) error { return errors.New("read failed") }
		if code := run(context.Background(), []string{"--restore"}, d); code != 1 || !strings.Contains(stderr.String(), "read failed") {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}

		d2, _, err2 := newTestDeps(t)
		d2.removeManaged = func(string, string, []string) error { return errors.New("strip failed") }
		if code := run(context.Background(), []string{"--restore"}, d2); code != 1 || !strings.Contains(err2.String(), "strip failed") {
			t.Fatalf("code=%d stderr=%q", code, err2.String())
		}
	})
}

func TestMaybePauseDefaultDepsAndResolveBaseDir(t *testing.T) {
	cases := []struct {
		standalone bool
		cfg        config
		want       bool
	}{
		{true, config{}, true},
		{true, config{Check: true}, true},
		{true, config{Auto: true}, false},
		{true, config{Version: true}, false},
		{false, config{}, false},
	}
	for _, tc := range cases {
		d, stdout, _ := newTestDeps(t)
		d.isStandalone = func() bool { return tc.standalone }
		d.stdin = strings.NewReader("\n")
		maybePauseOnExit(d, tc.cfg)
		if got := strings.Contains(stdout.String(), "Нажмите Enter"); got != tc.want {
			t.Errorf("standalone=%v cfg=%+v: got %v, want %v", tc.standalone, tc.cfg, got, tc.want)
		}
	}

	cfg := config{Concurrency: 4, Timeout: 2 * time.Second, MinPass: 9, NoColor: true}
	d := defaultDeps(cfg)
	if d.theme.Color || d.theme.Animate || d.readStatus == nil || d.relaunchWithArgs == nil || d.spotifyRunning == nil || d.restartSpotify == nil || d.isInputTTY == nil || d.runStep == nil || d.runMenu == nil || d.runSelectIP == nil || d.runConfirm == nil {
		t.Fatalf("defaultDeps missing fields: %+v", d)
	}
	if makeProber(cfg, nil, nil) == nil {
		t.Fatal("makeProber returned nil")
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if resolved, evalErr := filepath.EvalSymlinks(exe); evalErr == nil && resolved != "" {
		exe = resolved
	}
	if got, want := resolveBaseDir(), filepath.Dir(exe); got != want {
		t.Fatalf("resolveBaseDir() = %q; want %q", got, want)
	}
}

func TestFinalizeRunWithNotifyContext(t *testing.T) {
	t.Run("normal exit calls stop before pause and still pauses", func(t *testing.T) {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		t.Cleanup(stop)
		paused := false
		finalizeRun(ctx, stop, false, func() {
			paused = true
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("expected stop() to cancel ctx before pause, got %v", ctx.Err())
			}
		})
		if !paused {
			t.Fatal("expected pause() to run on normal completion")
		}
	})

	t.Run("skipPause skips pause", func(t *testing.T) {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		t.Cleanup(stop)
		finalizeRun(ctx, stop, true, func() {
			t.Fatal("pause() must not run when skipPause=true")
		})
	})

	t.Run("pre-cancelled context skips pause", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		stopped := false
		finalizeRun(ctx, func() { stopped = true }, false, func() {
			t.Fatal("pause() must not run when context was already canceled")
		})
		if !stopped {
			t.Fatal("expected stop() to run even when interrupted")
		}
	})
}
