package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
)

func TestLangFlagParsingAndForwarding(t *testing.T) {
	t.Run("accepts ru and en and rejects invalid", func(t *testing.T) {
		for _, tc := range []struct {
			args    []string
			wantErr bool
			want    string
		}{
			{[]string{"--lang", "ru"}, false, "ru"},
			{[]string{"--lang", "en"}, false, "en"},
			{[]string{"--lang", "EN"}, false, "EN"},
			{[]string{"--lang", "fr"}, true, ""},
		} {
			var stderr bytes.Buffer
			cfg, err := parseFlags(tc.args, &stderr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %v", tc.args)
				}
				continue
			}
			if err != nil {
				t.Fatalf("unexpected error for %v: %v", tc.args, err)
			}
			if cfg.Lang != tc.want {
				t.Fatalf("cfg.Lang = %q, want %q", cfg.Lang, tc.want)
			}
		}
	})

	t.Run("forwards lang in buildForwardArgs and forwardDataDirArgs", func(t *testing.T) {
		cfg := config{
			Concurrency: defaultConcurrency,
			Timeout:     defaultTimeout,
			MinPass:     defaultMinPass,
			Lang:        "en",
			DataDir:     `C:\data`,
		}
		explicit := map[string]bool{"lang": true}
		got := buildForwardArgs(cfg, explicit, "--apply")
		want := []string{"--apply", "--lang", "en", "--data-dir", `C:\data`}
		if !slices.Equal(got, want) {
			t.Fatalf("buildForwardArgs = %v, want %v", got, want)
		}
		gotTray := forwardDataDirArgs(cfg, explicit)
		wantTray := []string{"--lang", "en", "--data-dir", `C:\data`}
		if !slices.Equal(gotTray, wantTray) {
			t.Fatalf("forwardDataDirArgs = %v, want %v", gotTray, wantTray)
		}
		gotImplied := buildForwardArgs(config{Concurrency: defaultConcurrency, Timeout: defaultTimeout, MinPass: defaultMinPass, Lang: "ru"}, nil, "--restore")
		if !slices.Equal(gotImplied, []string{"--restore", "--lang", "ru"}) {
			t.Fatalf("implied lang forward = %v", gotImplied)
		}
	})
}

func TestFirstRunLanguagePicker(t *testing.T) {
	baseCfg := config{Concurrency: defaultConcurrency, Timeout: defaultTimeout, MinPass: defaultMinPass, NoColor: true}

	t.Run("persists chosen language when allowed", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.explicitLang = false
		d.isInputTTY = func() bool { return true }
		d.stdin = strings.NewReader("0\n")
		pickerCalls := 0
		d.runLangPicker = func(_ context.Context, _ io.Reader, _ io.Writer, _ ui.Theme, name, ver string) (i18n.Lang, error) {
			pickerCalls++
			if name != appName || ver != "v"+appVersion {
				t.Fatalf("picker got name=%q ver=%q", name, ver)
			}
			return i18n.LangEN, nil
		}
		saved := false
		var savedPath string
		var savedCfg appcfg.Config
		d.saveConfig = func(p string, c appcfg.Config) error {
			saved = true
			savedPath = p
			savedCfg = c
			return nil
		}
		code, skip := runHomeMenu(context.Background(), baseCfg, map[string]bool{}, appcfg.Default().Normalize(), d)
		if code != 0 || !skip || pickerCalls != 1 || !saved {
			t.Fatalf("code=%d skip=%v pickerCalls=%d saved=%v", code, skip, pickerCalls, saved)
		}
		if savedPath != filepath.Join(d.baseDir, configFileName) || savedCfg.Language != "en" || i18n.Current() != i18n.LangEN {
			t.Fatalf("path=%q lang=%q current=%q", savedPath, savedCfg.Language, i18n.Current())
		}
		if !strings.Contains(stdout.String(), "Find and apply best IP") {
			t.Fatalf("expected English menu after picking EN:\n%s", stdout.String())
		}
	})

	t.Run("warns on saveConfig error and continues", func(t *testing.T) {
		d, stdout, stderr := newTestDeps(t)
		d.explicitLang = false
		d.isInputTTY = func() bool { return true }
		d.stdin = strings.NewReader("0\n")
		d.runLangPicker = func(context.Context, io.Reader, io.Writer, ui.Theme, string, string) (i18n.Lang, error) {
			return i18n.LangEN, nil
		}
		d.saveConfig = func(string, appcfg.Config) error { return errors.New("disk full") }
		code, skip := runHomeMenu(context.Background(), baseCfg, map[string]bool{}, appcfg.Default().Normalize(), d)
		if code != 0 || !skip {
			t.Fatalf("code=%d skip=%v", code, skip)
		}
		if !strings.Contains(stderr.String(), "disk full") || !strings.Contains(stdout.String(), "See you!") {
			t.Fatalf("stderr=%q stdout=%q", stderr.String(), stdout.String())
		}
	})

	t.Run("skips save on dry-run and configLoadErr", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			dryRun  bool
			loadErr error
		}{
			{"dry-run", true, nil},
			{"corrupt config", false, errors.New("bad json")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				d, _, _ := newTestDeps(t)
				d.explicitLang = false
				d.configLoadErr = tc.loadErr
				d.isInputTTY = func() bool { return true }
				d.stdin = strings.NewReader("0\n")
				d.runLangPicker = func(context.Context, io.Reader, io.Writer, ui.Theme, string, string) (i18n.Lang, error) {
					return i18n.LangEN, nil
				}
				d.saveConfig = func(string, appcfg.Config) error { t.Fatal("saveConfig must not be called"); return nil }
				cfg := baseCfg
				cfg.DryRun = tc.dryRun
				code, _ := runHomeMenu(context.Background(), cfg, map[string]bool{}, appcfg.Default().Normalize(), d)
				if code != 0 || i18n.Current() != i18n.LangEN {
					t.Fatalf("code=%d current=%q", code, i18n.Current())
				}
			})
		}
	})

	t.Run("skips picker when language preset, explicit flag, or non-interactive", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.explicitLang = false
		d.isInputTTY = func() bool { return true }
		d.stdin = strings.NewReader("0\n")
		d.runLangPicker = func(context.Context, io.Reader, io.Writer, ui.Theme, string, string) (i18n.Lang, error) {
			t.Fatal("picker must not run")
			return "", nil
		}
		preset := appcfg.Default().Normalize()
		preset.Language = "en"
		if code, _ := runHomeMenu(context.Background(), baseCfg, map[string]bool{}, preset, d); code != 0 {
			t.Fatalf("preset code=%d", code)
		}
		if code, _ := runHomeMenu(context.Background(), baseCfg, map[string]bool{"lang": true}, appcfg.Default().Normalize(), d); code != 0 {
			t.Fatalf("explicit flag code=%d", code)
		}
		if code := run(context.Background(), []string{"--check", "--no-color"}, d); code != 0 {
			t.Fatalf("non-interactive check code=%d", code)
		}
	})

	t.Run("handles cancel and error", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.explicitLang = false
		d.isInputTTY = func() bool { return true }
		d.runLangPicker = func(context.Context, io.Reader, io.Writer, ui.Theme, string, string) (i18n.Lang, error) {
			return "", ui.ErrCancelled
		}
		if code, skip := runHomeMenu(context.Background(), baseCfg, map[string]bool{}, appcfg.Default().Normalize(), d); code != 0 || !skip {
			t.Fatalf("cancel: code=%d skip=%v", code, skip)
		}

		d2, _, stderr := newTestDeps(t)
		d2.explicitLang = false
		d2.isInputTTY = func() bool { return true }
		d2.runLangPicker = func(context.Context, io.Reader, io.Writer, ui.Theme, string, string) (i18n.Lang, error) {
			return "", errors.New("picker boom")
		}
		if code, skip := runHomeMenu(context.Background(), baseCfg, map[string]bool{}, appcfg.Default().Normalize(), d2); code != 1 || skip || !strings.Contains(stderr.String(), "picker boom") {
			t.Fatalf("error: code=%d skip=%v stderr=%q", code, skip, stderr.String())
		}
	})
}

func TestMenuLanguageToggle(t *testing.T) {
	baseCfg := config{Concurrency: defaultConcurrency, Timeout: defaultTimeout, MinPass: defaultMinPass, NoColor: true}

	t.Run("plain menu choice 6 toggles, persists, and re-renders", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.stdin = strings.NewReader("6\n6\n0\n")
		var saved []string
		d.saveConfig = func(_ string, c appcfg.Config) error {
			saved = append(saved, c.Language)
			return nil
		}
		code, skip := runHomeMenu(context.Background(), baseCfg, map[string]bool{"lang": true}, appcfg.Default().Normalize(), d)
		if code != 0 || !skip {
			t.Fatalf("code=%d skip=%v", code, skip)
		}
		if !slices.Equal(saved, []string{"en", "ru"}) {
			t.Fatalf("saved langs = %v, want [en ru]", saved)
		}
		out := stdout.String()
		if !strings.Contains(out, "Найти и применить лучший IP") || !strings.Contains(out, "Find and apply best IP") {
			t.Fatalf("expected both RU and EN menu renders:\n%s", out)
		}
	})

	t.Run("TUI menu choice 6 toggles and skips save on dry-run", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.theme = ui.Theme{Color: true, Animate: true}
		d.saveConfig = func(string, appcfg.Config) error { t.Fatal("must not save in dry-run"); return nil }
		seq := []string{"6", "0"}
		calls := 0
		var secondItems []ui.MenuItem
		d.runMenu = func(_ context.Context, _ io.Reader, _ io.Writer, _ ui.Theme, _, _, _ string, items []ui.MenuItem) (string, error) {
			if calls == 1 {
				secondItems = items
			}
			ch := seq[calls]
			calls++
			return ch, nil
		}
		cfg := baseCfg
		cfg.DryRun = true
		code, skip := runHomeMenu(context.Background(), cfg, map[string]bool{"lang": true}, appcfg.Default().Normalize(), d)
		if code != 0 || !skip || calls != 2 || i18n.Current() != i18n.LangEN {
			t.Fatalf("code=%d skip=%v calls=%d lang=%q", code, skip, calls, i18n.Current())
		}
		if len(secondItems) != 7 || secondItems[0].Title != "Find and apply best IP" || secondItems[5].Hint != "Language: English → Русский" {
			t.Fatalf("unexpected EN items: %+v", secondItems)
		}
		if !strings.Contains(stdout.String(), "See you!") {
			t.Fatalf("stdout=%q", stdout.String())
		}
	})
}

func TestTrayAdapterToggleLanguage(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	d, _, _ := newTestDeps(t)
	var forwarded []string
	d.relaunchWithArgs = func(args []string) error {
		forwarded = slices.Clone(args)
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := config{DryRun: true, Lang: "ru", Concurrency: defaultConcurrency, Timeout: defaultTimeout, MinPass: defaultMinPass}
	svc := newWatchdogService(cfg, appcfg.Default().Normalize(), d, nil, nil, nil)
	a := &trayAdapter{ctx: ctx, cancel: cancel, cfg: cfg, explicit: map[string]bool{"lang": true}, svc: svc, d: d}

	a.ToggleLanguage()
	a.wg.Wait()
	if i18n.Current() != i18n.LangEN {
		t.Fatalf("expected EN after toggle, got %q", i18n.Current())
	}
	a.Elevate()
	a.closeAndWait()
	if !slices.Equal(forwarded, []string{"--tray", "--from-elevation-restart", "--dry-run", "--lang", "en"}) {
		t.Fatalf("expected Elevate to forward --lang en, got %v", forwarded)
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	a.ctx, a.cancel, a.closing = ctx2, cancel2, false
	a.ToggleLanguage()
	a.wg.Wait()
	if i18n.Current() != i18n.LangRU {
		t.Fatalf("expected RU after second toggle, got %q", i18n.Current())
	}
	a.Elevate()
	a.closeAndWait()
	if !slices.Equal(forwarded, []string{"--tray", "--from-elevation-restart", "--dry-run", "--lang", "ru"}) {
		t.Fatalf("expected Elevate to forward --lang ru, got %v", forwarded)
	}

	// Nil explicit map must also be populated safely on ToggleLanguage.
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	a2 := &trayAdapter{ctx: ctx3, cancel: cancel3, cfg: config{DryRun: true, Concurrency: defaultConcurrency, Timeout: defaultTimeout, MinPass: defaultMinPass}, svc: svc, d: d}
	a2.ToggleLanguage()
	a2.wg.Wait()
	a2.Elevate()
	a2.closeAndWait()
	if !slices.Equal(forwarded, []string{"--tray", "--from-elevation-restart", "--dry-run", "--lang", "en"}) {
		t.Fatalf("expected Elevate with nil explicit to forward --lang en, got %v", forwarded)
	}
}

func TestEnglishCLIRendering(t *testing.T) {
	t.Run("status EN", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.readStatus = func(hostsPath, _ string) (hosts.Status, error) {
			return hosts.Status{HostsPath: hostsPath, Active: true, IP: "1.1.1.1", Domains: []string{"open.spotify.com"}, HasLikedCover: true}, nil
		}
		if code := run(context.Background(), []string{"--status", "--no-color", "--lang", "en"}, d); code != 0 {
			t.Fatalf("code=%d", code)
		}
		out := stdout.String()
		assertNoANSI(t, "status EN", out)
		if !strings.Contains(out, "Active: 1.1.1.1") || !strings.Contains(out, "Liked Songs Covers") {
			t.Fatalf("unexpected EN status:\n%s", out)
		}
	})

	t.Run("doctor EN", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		if code := run(context.Background(), []string{"--doctor", "--no-color", "--lang", "en"}, d); code != 0 {
			t.Fatalf("code=%d", code)
		}
		out := stdout.String()
		assertNoANSI(t, "doctor EN", out)
		if !strings.Contains(out, "Connectivity") || !strings.Contains(out, "No conflicts") || !strings.Contains(out, "Data directory") {
			t.Fatalf("unexpected EN doctor:\n%s", out)
		}
	})

	t.Run("check EN", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		if code := run(context.Background(), []string{"--check", "--no-color", "--lang", "en"}, d); code != 0 {
			t.Fatalf("code=%d", code)
		}
		out := stdout.String()
		assertNoANSI(t, "check EN", out)
		if !strings.Contains(out, "Check completed") || !strings.Contains(out, "Working IPs found") || !strings.Contains(out, "Check mode: files and hosts unchanged") {
			t.Fatalf("unexpected EN check:\n%s", out)
		}
	})
}
