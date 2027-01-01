package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/sources"
)

func TestDefault(t *testing.T) {
	t.Parallel()
	c := Default()
	if c.Language != "" {
		t.Errorf("Language default = %q; want empty", c.Language)
	}
	if c.EffectiveLang() != i18n.LangRU {
		t.Errorf("EffectiveLang() default = %q; want ru", c.EffectiveLang())
	}
	if c.Version != 1 || c.MinPassedDomains != 9 || c.Concurrency != 32 || c.TimeoutSec != 4 || c.KeepBackups != 20 {
		t.Errorf("unexpected scalar defaults: %+v", c)
	}
	if !c.FlushDNSOnChange || !c.NotificationsEnabled || !c.AutoUpdateCheck || c.ExtraCDN || c.PruneDead {
		t.Errorf("unexpected bool defaults: %+v", c)
	}
	if !reflect.DeepEqual(c.ListURLs, sources.DefaultURLs()) {
		t.Errorf("ListURLs = %v; want sources.DefaultURLs()", c.ListURLs)
	}
	want := WatchdogConfig{
		Enabled: true, IntervalSec: 60, FailThreshold: 3, RetryOnFailSec: 15, OfflineRetrySec: 30,
		CooldownSec: 900, FailedScanCooldownSec: 600, AutoApplyHosts: true,
	}
	if c.Watchdog != want {
		t.Errorf("Watchdog = %+v; want %+v", c.Watchdog, want)
	}
	if !reflect.DeepEqual(c, c.Normalize()) {
		t.Error("Default() is not a fixed point of Normalize()")
	}
	c.ListURLs[0] = "mutated"
	if Default().ListURLs[0] == "mutated" {
		t.Error("Default().ListURLs shares backing array")
	}
}

func TestNormalizeClamps(t *testing.T) {
	t.Parallel()
	low := Config{Version: -3, MinPassedDomains: -1, Concurrency: 0, TimeoutSec: -5, KeepBackups: 0}
	got := low.Normalize()
	if got.Version != 1 || got.MinPassedDomains != 1 || got.Concurrency != 1 || got.TimeoutSec != 1 || got.KeepBackups != 1 {
		t.Errorf("low clamp = %+v", got)
	}
	w := got.Watchdog
	if w.IntervalSec != 5 || w.FailThreshold != 1 || w.RetryOnFailSec != 5 || w.OfflineRetrySec != 10 || w.CooldownSec != 0 || w.FailedScanCooldownSec != 0 {
		t.Errorf("low watchdog clamp = %+v", w)
	}
	if !reflect.DeepEqual(got.ListURLs, sources.DefaultURLs()) {
		t.Errorf("empty ListURLs = %v; want defaults", got.ListURLs)
	}

	high := Config{Version: 7, MinPassedDomains: 12, Concurrency: 1000, TimeoutSec: 999, KeepBackups: 5000,
		ListURLs: []string{
			"https://example.com/hosts",
			"http://insecure.example.com/hosts",
			"https://user:pass@example.com/hosts",
			"https:///no-host",
			"://bad-url",
		},
		Watchdog: WatchdogConfig{IntervalSec: 120, FailThreshold: 5, RetryOnFailSec: 20, OfflineRetrySec: 40, CooldownSec: -1, FailedScanCooldownSec: -9}}
	got = high.Normalize()
	if got.Version != 7 || got.MinPassedDomains != 12 || got.Concurrency != 128 || got.TimeoutSec != 30 || got.KeepBackups != 100 {
		t.Errorf("high clamp = %+v", got)
	}
	if got.Watchdog.IntervalSec != 120 || got.Watchdog.CooldownSec != 0 || got.Watchdog.FailedScanCooldownSec != 0 {
		t.Errorf("high watchdog = %+v", got.Watchdog)
	}
	if len(got.ListURLs) != 1 || got.ListURLs[0] != "https://example.com/hosts" {
		t.Errorf("filtered ListURLs = %v; want [https://example.com/hosts]", got.ListURLs)
	}
	got.ListURLs[0] = "mutated"
	if high.ListURLs[0] != "https://example.com/hosts" {
		t.Error("Normalize shares ListURLs backing array with the receiver")
	}

	overflow := Config{
		Watchdog: WatchdogConfig{
			IntervalSec:           999999,
			RetryOnFailSec:        999999,
			OfflineRetrySec:       999999,
			CooldownSec:           999999,
			FailedScanCooldownSec: 999999,
		},
	}
	ow := overflow.Normalize().Watchdog
	if ow.IntervalSec != maxIntervalSec || ow.RetryOnFailSec != maxIntervalSec || ow.OfflineRetrySec != maxIntervalSec || ow.CooldownSec != maxIntervalSec || ow.FailedScanCooldownSec != maxIntervalSec {
		t.Errorf("interval cap failed: %+v", ow)
	}

	many := make([]string, 40)
	for i := range many {
		many[i] = fmt.Sprintf("https://example.com/list-%d", i)
	}
	if gotMany := (Config{ListURLs: many}).Normalize().ListURLs; len(gotMany) != maxListURLs {
		t.Errorf("ListURLs cap = %d; want %d", len(gotMany), maxListURLs)
	}
	dups := Config{ListURLs: []string{"https://example.com/a", " https://example.com/a ", "https://example.com/b"}}.Normalize().ListURLs
	if want := []string{"https://example.com/a", "https://example.com/b"}; !reflect.DeepEqual(dups, want) {
		t.Errorf("ListURLs dedup = %v; want %v", dups, want)
	}

	onlyBad := Config{ListURLs: []string{"http://example.com/a", "https://u@example.com/b"}}
	if !reflect.DeepEqual(onlyBad.Normalize().ListURLs, sources.DefaultURLs()) {
		t.Errorf("all-invalid ListURLs did not fall back to defaults")
	}

	highMin := Config{MinPassedDomains: 99, ExtraCDN: false}.Normalize()
	if highMin.MinPassedDomains != 18 {
		t.Errorf("MinPassedDomains(extra=false) = %d; want 18", highMin.MinPassedDomains)
	}
	highMinExtra := Config{MinPassedDomains: 99, ExtraCDN: true}.Normalize()
	if highMinExtra.MinPassedDomains != 22 {
		t.Errorf("MinPassedDomains(extra=true) = %d; want 22", highMinExtra.MinPassedDomains)
	}
}

func TestLoadStripsUTF8BOM(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "bom-config.json")
	raw := "\xef\xbb\xbf" + `{"concurrency": 16, "language": "en"}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path, false)
	if err != nil {
		t.Fatalf("Load with BOM failed: %v", err)
	}
	if got.Concurrency != 16 || got.Language != "en" {
		t.Fatalf("unexpected BOM config: %+v", got)
	}
}

func TestResolveDataDirExplicit(t *testing.T) {
	t.Parallel()
	in := filepath.Join("some", "dir", "..", "data")
	if got, want := ResolveDataDir(in, true), filepath.Clean(in); got != want {
		t.Errorf("ResolveDataDir(explicit) = %q; want %q", got, want)
	}
}

func TestResolveDataDirExecutable(t *testing.T) {
	t.Parallel()
	got := ResolveDataDir("", false)
	if got == "" || !filepath.IsAbs(got) {
		t.Errorf("ResolveDataDir(\"\", false) = %q; want absolute exe dir", got)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	if !strings.EqualFold(filepath.Base(filepath.Dir(exe)), filepath.Base(got)) {
		t.Logf("exe dir %q resolved to %q (symlinked temp dirs)", filepath.Dir(exe), got)
	}
}

func TestResolveDataDirInjected(t *testing.T) {
	writable := t.TempDir()
	missing := filepath.Join(writable, "does", "not", "exist")
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)

	tests := []struct {
		name  string
		exe   func() (string, error)
		allow bool
		want  string
	}{
		{"writable exe dir", func() (string, error) { return writable, nil }, true, writable},
		{"read-only mode keeps exe dir", func() (string, error) { return missing, nil }, false, missing},
		{"unwritable falls back", func() (string, error) { return missing, nil }, true, filepath.Join(local, appDirName)},
		{"exe lookup error falls back", func() (string, error) { return "", errors.New("boom") }, false, filepath.Join(local, appDirName)},
	}
	for _, tt := range tests {
		if got := resolveDataDir("", tt.allow, tt.exe); got != tt.want {
			t.Errorf("%s: got %q; want %q", tt.name, got, tt.want)
		}
	}
}

func TestFallbackDataDir(t *testing.T) {
	cfgBase := t.TempDir()
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("APPDATA", cfgBase)
	t.Setenv("XDG_CONFIG_HOME", cfgBase)
	if got := fallbackDataDir(); got != filepath.Join(cfgBase, appDirName) {
		t.Errorf("user config fallback = %q; want under %q", got, cfgBase)
	}

	t.Setenv("APPDATA", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	if got := fallbackDataDir(); got != "" {
		t.Errorf("empty env fallback = %q; want empty string (never os.TempDir())", got)
	}

	// Read-only mode prefers existing fallback dir when exe dir has no data files.
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	fb := filepath.Join(local, appDirName)
	if err := os.MkdirAll(fb, 0o755); err != nil {
		t.Fatal(err)
	}
	emptyExe := t.TempDir()
	if got := resolveDataDir("", false, func() (string, error) { return emptyExe, nil }); got != fb {
		t.Errorf("read-only empty exe dir = %q; want existing fallback %q", got, fb)
	}
	if err := os.WriteFile(filepath.Join(emptyExe, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveDataDir("", false, func() (string, error) { return emptyExe, nil }); got != emptyExe {
		t.Errorf("read-only exe dir with config.json = %q; want %q", got, emptyExe)
	}

	// allowWrites with no env fallback stays on exe dir rather than os.TempDir().
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("APPDATA", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	missingExe := filepath.Join(t.TempDir(), "missing")
	if got := resolveDataDir("", true, func() (string, error) { return missingExe, nil }); got != missingExe {
		t.Errorf("allowWrites without fallback = %q; want %q (never os.TempDir())", got, missingExe)
	}
}

func TestIsDirWritable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if !isDirWritable(dir) {
		t.Error("temp dir reported as not writable")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("probe left %d files behind", len(entries))
	}
	if isDirWritable(filepath.Join(dir, "missing")) {
		t.Error("missing dir reported as writable")
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if isDirWritable(file) {
		t.Error("regular file reported as writable dir")
	}
}

func TestLoadMissing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sub", "config.json")
	got, err := Load(path, false)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(got, Default()) {
		t.Errorf("Load missing = %+v; want Default()", got)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Load(createIfMissing=false) created the file: %v", err)
	}

	got, err = Load(path, true)
	if err != nil {
		t.Fatalf("Load create: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("Load(createIfMissing=true) did not write the file: %v", err)
	}
	again, err := Load(path, false)
	if err != nil || !reflect.DeepEqual(again, got) {
		t.Errorf("reload = %+v, %v; want %+v", again, err, got)
	}
}

func TestLoadCreateFailure(t *testing.T) {
	t.Parallel()
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(filepath.Join(blocker, "config.json"), true)
	if err == nil {
		t.Error("error = nil; want failure creating config below a file")
	}
	if !reflect.DeepEqual(cfg, Default()) {
		t.Errorf("cfg = %+v; want Default() alongside the error", cfg)
	}
}

func TestLoadPartialAndNormalized(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.json")
	body := `{"concurrency": 5000, "timeout_sec": 0, "extra_cdn": true, "list_urls": [], "watchdog": {"interval_sec": 1, "enabled": false}, "unknown": 1}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path, false)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	def := Default()
	switch {
	case got.Concurrency != 128, got.TimeoutSec != 1, !got.ExtraCDN:
		t.Errorf("overrides/clamps wrong: %+v", got)
	case got.MinPassedDomains != def.MinPassedDomains, got.KeepBackups != def.KeepBackups:
		t.Errorf("missing keys did not keep defaults: %+v", got)
	case !reflect.DeepEqual(got.ListURLs, def.ListURLs):
		t.Errorf("empty list_urls = %v; want defaults", got.ListURLs)
	case got.Watchdog.Enabled, got.Watchdog.IntervalSec != 5:
		t.Errorf("watchdog override/clamp wrong: %+v", got.Watchdog)
	case got.Watchdog.FailThreshold != def.Watchdog.FailThreshold, !got.Watchdog.AutoApplyHosts:
		t.Errorf("watchdog defaults lost: %+v", got.Watchdog)
	}
}

func TestLoadErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{oops"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bad, true); err == nil {
		t.Error("invalid JSON: error = nil")
	}

	big := filepath.Join(dir, "big.json")
	if err := os.WriteFile(big, []byte(strings.Repeat(" ", maxConfigBytes+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(big, true); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("oversized: error = %v; want size error", err)
	}

	if _, err := Load(dir, true); err == nil {
		t.Error("directory: error = nil; want refusal")
	}
	if _, err := Load(filepath.Join(dir, "a\x00b"), false); err == nil {
		t.Error("invalid path: error = nil")
	}
}

func TestLoadSymlinkRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(dir, "real.json")
	if err := Save(target, Default()); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := Load(link, false); err == nil {
		t.Error("Load followed symlink; want error")
	}
	if err := Save(link, Default()); err == nil {
		t.Error("Save replaced symlink; want error")
	}
}

func TestSaveRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.json")
	cfg := Default()
	cfg.ExtraCDN = true
	cfg.Concurrency = 7
	cfg.ListURLs = []string{"https://example.com/a", "https://example.com/b"}
	cfg.Watchdog.AutoRestartSpotify = true

	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save overwrite: %v", err)
	}
	got, err := Load(path, false)
	if err != nil || !reflect.DeepEqual(got, cfg) {
		t.Errorf("round trip = %+v, %v; want %+v", got, err, cfg)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "nested", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "\r") {
		t.Error("config contains CR bytes")
	}
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatalf("saved config is not valid JSON: %v", err)
	}
	for _, key := range []string{"version", "min_passed_domains", "list_urls", "watchdog"} {
		if _, ok := generic[key]; !ok {
			t.Errorf("saved config missing key %q", key)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "nested"))
	if len(entries) != 1 {
		t.Errorf("%d entries after Save; want 1 (no temp leftovers)", len(entries))
	}
}

func TestSaveNormalizes(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, Config{Concurrency: 9999}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path, false)
	if err != nil || got.Concurrency != 128 || len(got.ListURLs) == 0 {
		t.Errorf("got %+v, %v; want normalized values persisted", got, err)
	}
}

func TestSaveErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := Save(dir, Default()); err == nil {
		t.Error("saving over a directory: error = nil")
	}
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Save(filepath.Join(blocker, "config.json"), Default()); err == nil {
		t.Error("parent is a file: error = nil")
	}
	if err := Save(filepath.Join(dir, "a\x00b"), Default()); err == nil {
		t.Error("invalid path: error = nil")
	}
}

func TestSaveRenameFailureCleansUp(t *testing.T) {
	orig := renameFile
	t.Cleanup(func() { renameFile = orig })
	calls := 0
	renameFile = func(_, _ string) error {
		calls++
		return errors.New("rename denied")
	}

	dir := t.TempDir()
	err := Save(filepath.Join(dir, "config.json"), Default())
	if err == nil || !strings.Contains(err.Error(), "rename denied") {
		t.Fatalf("error = %v; want wrapped rename error", err)
	}
	if calls != 4 {
		t.Errorf("rename attempts = %d; want 4", calls)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("%d files left after failed Save; want none", len(entries))
	}
}

func TestRenameWithRetrySucceedsAfterFailure(t *testing.T) {
	orig := renameFile
	t.Cleanup(func() { renameFile = orig })
	calls := 0
	renameFile = func(src, dst string) error {
		calls++
		if calls < 3 {
			return errors.New("busy")
		}
		return orig(src, dst)
	}

	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")
	if err := os.WriteFile(src, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := renameWithRetry(src, dst); err != nil {
		t.Fatalf("renameWithRetry: %v", err)
	}
	if calls != 3 {
		t.Errorf("calls = %d; want 3", calls)
	}
}

func TestNormalizeLanguageAndEffectiveLang(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw       string
		wantField string
		wantEff   i18n.Lang
	}{
		{"", "", i18n.LangRU},
		{"   ", "", i18n.LangRU},
		{"ru", "ru", i18n.LangRU},
		{"RU-RU", "ru", i18n.LangRU},
		{" russian ", "ru", i18n.LangRU},
		{"en", "en", i18n.LangEN},
		{" en_US ", "en", i18n.LangEN},
		{"EN-GB", "en", i18n.LangEN},
		{"English", "en", i18n.LangEN},
		{"de", "", i18n.LangRU},
		{"invalid", "", i18n.LangRU},
	}
	for _, tc := range cases {
		c := Config{Language: tc.raw}
		got := c.Normalize()
		if got.Language != tc.wantField {
			t.Errorf("Normalize(%q).Language = %q; want %q", tc.raw, got.Language, tc.wantField)
		}
		if eff := c.EffectiveLang(); eff != tc.wantEff {
			t.Errorf("Config{Language:%q}.EffectiveLang() = %q; want %q", tc.raw, eff, tc.wantEff)
		}
		if eff := got.EffectiveLang(); eff != tc.wantEff {
			t.Errorf("Normalize(%q).EffectiveLang() = %q; want %q", tc.raw, eff, tc.wantEff)
		}
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg := Default()
	cfg.Language = "EN-US"
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := Load(path, false)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Language != "en" || loaded.EffectiveLang() != i18n.LangEN {
		t.Errorf("loaded language = %q / %q; want en", loaded.Language, loaded.EffectiveLang())
	}

	emptyPath := filepath.Join(dir, "empty.json")
	if err := Save(emptyPath, Default()); err != nil {
		t.Fatalf("Save default: %v", err)
	}
	raw, err := os.ReadFile(emptyPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"language"`) {
		t.Errorf("empty language should be omitted from JSON: %s", string(raw))
	}
}
