// Package config defines the persisted application settings and the data directory layout.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/sources"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	maxConfigBytes = 1 << 20
	maxIntervalSec = 86400
	maxListURLs    = 32
	appDirName     = "Spotify-ipfinder"
	currentVersion = 1
	utf8BOM        = "\xef\xbb\xbf"
)

// WatchdogConfig controls the background connectivity watchdog.
type WatchdogConfig struct {
	Enabled               bool `json:"enabled"`
	IntervalSec           int  `json:"interval_sec"`
	FailThreshold         int  `json:"fail_threshold"`
	RetryOnFailSec        int  `json:"retry_on_fail_sec"`
	OfflineRetrySec       int  `json:"offline_retry_sec"`
	CooldownSec           int  `json:"cooldown_sec"`
	FailedScanCooldownSec int  `json:"failed_scan_cooldown_sec"`
	AutoApplyHosts        bool `json:"auto_apply_hosts"`
	AutoPromptUAC         bool `json:"auto_prompt_uac"`
	AutoRestartSpotify    bool `json:"auto_restart_spotify"`
}

// Config holds all user-tunable settings.
type Config struct {
	Version              int            `json:"version"`
	Language             string         `json:"language,omitempty"`
	MinPassedDomains     int            `json:"min_passed_domains"`
	Concurrency          int            `json:"concurrency"`
	TimeoutSec           int            `json:"timeout_sec"`
	ExtraCDN             bool           `json:"extra_cdn"`
	PruneDead            bool           `json:"prune_dead"`
	KeepBackups          int            `json:"keep_backups"`
	FlushDNSOnChange     bool           `json:"flush_dns_on_change"`
	NotificationsEnabled bool           `json:"notifications_enabled"`
	AutoUpdateCheck      bool           `json:"auto_update_check"`
	ListURLs             []string       `json:"list_urls"`
	Watchdog             WatchdogConfig `json:"watchdog"`
}

// Default returns the built-in configuration.
func Default() Config {
	return Config{
		Version:              currentVersion,
		MinPassedDomains:     9,
		Concurrency:          32,
		TimeoutSec:           4,
		KeepBackups:          20,
		FlushDNSOnChange:     true,
		NotificationsEnabled: true,
		AutoUpdateCheck:      true,
		ListURLs:             sources.DefaultURLs(),
		Watchdog: WatchdogConfig{
			Enabled:               true,
			IntervalSec:           60,
			FailThreshold:         3,
			RetryOnFailSec:        15,
			OfflineRetrySec:       30,
			CooldownSec:           900,
			FailedScanCooldownSec: 600,
			AutoApplyHosts:        true,
		},
	}
}

// Normalize returns a copy of c with out-of-range values clamped to safe bounds.
// Watchdog intervals are capped at 24h to prevent duration overflows.
// ListURLs is filtered to valid HTTPS URLs without userinfo, capped at 32 entries;
// an empty result falls back to the default source list.
func (c Config) Normalize() Config {
	c.Version = max(c.Version, currentVersion)
	if strings.TrimSpace(c.Language) != "" {
		if lang, ok := i18n.Parse(c.Language); ok {
			c.Language = string(lang)
		} else {
			c.Language = ""
		}
	} else {
		c.Language = ""
	}
	c.MinPassedDomains = clamp(c.MinPassedDomains, 1, len(domains.DefaultDomains(c.ExtraCDN)))
	c.Concurrency = clamp(c.Concurrency, 1, 128)
	c.TimeoutSec = clamp(c.TimeoutSec, 1, 30)
	c.KeepBackups = clamp(c.KeepBackups, 1, 100)
	c.ListURLs = normalizeListURLs(c.ListURLs)
	w := &c.Watchdog
	w.IntervalSec = clamp(w.IntervalSec, 5, maxIntervalSec)
	w.FailThreshold = clamp(w.FailThreshold, 1, 100)
	w.RetryOnFailSec = clamp(w.RetryOnFailSec, 5, maxIntervalSec)
	w.OfflineRetrySec = clamp(w.OfflineRetrySec, 10, maxIntervalSec)
	w.CooldownSec = clamp(w.CooldownSec, 0, maxIntervalSec)
	w.FailedScanCooldownSec = clamp(w.FailedScanCooldownSec, 0, maxIntervalSec)
	return c
}

// EffectiveLang returns the active UI language derived from c.Language.
func (c Config) EffectiveLang() i18n.Lang {
	return i18n.Normalize(c.Language)
}

func normalizeListURLs(raw []string) []string {
	filtered := make([]string, 0, min(len(raw), maxListURLs))
	seen := make(map[string]struct{}, min(len(raw), maxListURLs))
	for _, entry := range raw {
		trimmed := strings.TrimSpace(entry)
		if !isValidListURL(trimmed) {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		filtered = append(filtered, trimmed)
		if len(filtered) >= maxListURLs {
			break
		}
	}
	if len(filtered) == 0 {
		return sources.DefaultURLs()
	}
	return slices.Clone(filtered)
}

func isValidListURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") && u.Host != "" && u.Hostname() != "" && u.User == nil
}

func clamp(v, lo, hi int) int {
	return min(max(v, lo), hi)
}

// ResolveDataDir picks the directory for config, state and results. An explicit
// path always wins. When allowWrites is true, a writable executable directory is
// used; otherwise it falls back to %LOCALAPPDATA%\Spotify-ipfinder (or user config dir).
// When allowWrites is false and the executable directory has neither config.json nor
// ips.txt, an existing %LOCALAPPDATA%\Spotify-ipfinder (or user config dir) is used.
// It never falls back to the shared system temp directory.
func ResolveDataDir(explicit string, allowWrites bool) string {
	return resolveDataDir(explicit, allowWrites, executableDir)
}

func resolveDataDir(explicit string, allowWrites bool, exeDir func() (string, error)) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return filepath.Clean(trimmed)
	}
	dir, err := exeDir()
	if allowWrites {
		if err == nil && isDirWritable(dir) {
			return dir
		}
		if fb := fallbackDataDir(); fb != "" {
			return fb
		}
		return dir
	}
	if err == nil && hasDataFiles(dir) {
		return dir
	}
	if fb := existingFallbackDataDir(); fb != "" {
		return fb
	}
	if err == nil {
		return dir
	}
	return fallbackDataDir()
}

func hasDataFiles(dir string) bool {
	if dir == "" {
		return false
	}
	for _, name := range []string{"config.json", "ips.txt"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func existingFallbackDataDir() string {
	if fb := fallbackDataDir(); fb != "" {
		if info, err := os.Stat(fb); err == nil && info.IsDir() {
			return fb
		}
	}
	return ""
}

func executableDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return filepath.Dir(exe), nil
}

func fallbackDataDir() string {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return filepath.Join(base, appDirName)
	}
	if base, err := os.UserConfigDir(); err == nil && base != "" {
		return filepath.Join(base, appDirName)
	}
	return ""
}

// isDirWritable verifies writability by creating and removing a real temp file.
func isDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".write-test-*.tmp")
	if err != nil {
		return false
	}
	name := f.Name()
	closeErr := f.Close()
	removeErr := os.Remove(name)
	return closeErr == nil && removeErr == nil
}

// Load reads the config at path, layering it over Default() and normalizing the result.
// A missing file yields Default(); it is written to disk only when createIfMissing is true.
// Symlinks, non-regular files and files over 1 MB are refused.
func Load(path string, createIfMissing bool) (Config, error) {
	f, err := openRegularFile(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg := Default().Normalize()
		if createIfMissing {
			if err := Save(path, cfg); err != nil {
				return cfg, err
			}
		}
		return cfg, nil
	}
	if err != nil {
		return Default().Normalize(), err
	}
	defer func() { _ = f.Close() }()
	return readConfig(path, f)
}

func openRegularFile(path string) (*os.File, error) {
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return nil, fmt.Errorf("refusing symlink or reparse-point ancestor for config %s: %w", path, err)
	}
	if reparse, err := winutil.IsReparsePoint(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("inspect config %s: %w", path, err)
	} else if reparse {
		return nil, fmt.Errorf("refusing reparse point config %s: %w", path, winutil.ErrReparsePoint)
	}
	linfo, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("stat config %s: %w", path, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular or symlink config %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open config %s: %w", path, err)
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("stat open config %s: %w", path, err)
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, fmt.Errorf("config %s changed or is not regular during open", path)
	}
	if finfo.Size() > maxConfigBytes {
		_ = f.Close()
		return nil, fmt.Errorf("config %s exceeds maximum allowed size (%d bytes)", path, maxConfigBytes)
	}
	return f, nil
}

func readConfig(path string, f *os.File) (Config, error) {
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return Default().Normalize(), fmt.Errorf("read config %s: %w", path, err)
	}
	if len(data) > maxConfigBytes {
		return Default().Normalize(), fmt.Errorf("config %s exceeds maximum allowed size (%d bytes)", path, maxConfigBytes)
	}

	data = bytes.TrimPrefix(data, []byte(utf8BOM))
	cfg := Default()
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Default().Normalize(), fmt.Errorf("parse config %s: %w", path, err)
	}
	return cfg.Normalize(), nil
}

func checkReplaceTarget(dst string) error {
	if err := winutil.CheckNoSymlinkAncestors(dst); err != nil {
		return fmt.Errorf("refusing symlink or reparse-point ancestor for config %s: %w", dst, err)
	}
	if reparse, err := winutil.IsReparsePoint(dst); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect config %s: %w", dst, err)
		}
	} else if reparse {
		return fmt.Errorf("refusing to replace reparse point config %s: %w", dst, winutil.ErrReparsePoint)
	}
	info, err := os.Lstat(dst)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat config %s: %w", dst, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to replace non-regular or symlink config %s", dst)
	}
	return nil
}

// Save atomically writes the normalized cfg to path as indented JSON. Existing symlinks
// and non-regular files at path are refused.
func Save(path string, cfg Config) error {
	if err := checkReplaceTarget(path); err != nil {
		return err
	}

	data, err := json.MarshalIndent(cfg.Normalize(), "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	data = append(data, '\n')
	return atomicWrite(path, data)
}

// renameFile is swapped in tests to simulate rename failures.
var renameFile = os.Rename

func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	fail := func(op string, err error) error {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("%s temp file %s: %w", op, tmpPath, err)
	}

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fail("write", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fail("sync", err)
	}
	if err := tmp.Close(); err != nil {
		return fail("close", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, 0o644); err != nil {
			return fail("chmod", err)
		}
	}
	if err := renameWithRetry(tmpPath, path); err != nil {
		return fail("rename", err)
	}
	return nil
}

func renameWithRetry(src, dst string) error {
	const attempts = 4
	var err error
	for i := range attempts {
		if err = checkReplaceTarget(dst); err != nil {
			return err
		}
		if err = renameFile(src, dst); err == nil {
			return nil
		}
		if i < attempts-1 {
			time.Sleep(time.Duration(25*(i+1)) * time.Millisecond)
		}
	}
	return err
}
