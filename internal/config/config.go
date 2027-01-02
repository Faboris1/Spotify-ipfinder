// Package config defines the persisted application settings and the data directory layout.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/fsutil"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
	"github.com/Faboris1/Spotify-ipfinder/internal/sources"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	maxConfigBytes = 1 << 20
	maxIntervalSec = 86400
	maxListURLs    = 32
	currentVersion = 1
)

var utf8BOMBytes = []byte(winutil.UTF8BOM)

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
// ListURLs is filtered to valid HTTPS URLs without userinfo or non-public IP literals,
// capped at 32 entries; an empty result falls back to the default source list.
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
	c.MinPassedDomains = clamp(c.MinPassedDomains, 1, domains.DefaultDomainCount(c.ExtraCDN))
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
	return filtered
}

func isValidListURL(rawURL string) bool {
	if !utf8.ValidString(rawURL) || winutil.HasControlChars(rawURL) {
		return false
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if !strings.EqualFold(u.Scheme, "https") || u.Host == "" || host == "" || u.User != nil {
		return false
	}
	return !isDisallowedIPHost(host)
}

func isDisallowedIPHost(host string) bool {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	if addr.Is4In6() {
		return !iputil.IsPublicIPv4(addr.Unmap())
	}
	if addr.Is4() {
		return !iputil.IsPublicIPv4(addr)
	}
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified()
}

func clamp(v, lo, hi int) int {
	return min(max(v, lo), hi)
}

// ResolveDataDir picks the directory for config, state and results. An explicit
// path always wins. The protected install directory (<ProgramFiles>\Spotify-ipfinder)
// is never treated as a portable data directory and always routes to fallbackDataDir.
// When allowWrites is true, a writable non-protected executable directory is used;
// otherwise it falls back to %LOCALAPPDATA%\Spotify-ipfinder (or user config dir).
// When allowWrites is false and the executable directory has neither config.json nor
// ips.txt, an existing fallback dir is used. It never falls back to the system temp dir.
func ResolveDataDir(explicit string, allowWrites bool) string {
	return resolveDataDir(explicit, allowWrites, executableDir)
}

func resolveDataDir(explicit string, allowWrites bool, exeDir func() (string, error)) string {
	return resolveDataDirWithProtected(explicit, allowWrites, exeDir, protectedInstallDir())
}

func resolveDataDirWithProtected(explicit string, allowWrites bool, exeDir func() (string, error), protectedDir string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return filepath.Clean(trimmed)
	}
	dir, err := exeDir()
	if err == nil && isProtectedInstallDir(dir, protectedDir) {
		return resolveFallbackOrLastResort()
	}
	if allowWrites {
		if err == nil && isDirWritable(dir) {
			return dir
		}
		if fb := fallbackDataDir(); fb != "" {
			return fb
		}
		if err == nil && strings.TrimSpace(dir) != "" {
			return dir
		}
		return resolveFallbackOrLastResort()
	}
	if err == nil && hasDataFiles(dir) {
		return dir
	}
	if fb := existingFallbackDataDir(); fb != "" {
		return fb
	}
	if err == nil && strings.TrimSpace(dir) != "" {
		return dir
	}
	return resolveFallbackOrLastResort()
}

func protectedInstallDir() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	pf, err := winutil.KnownFolderProgramFiles()
	if err != nil || strings.TrimSpace(pf) == "" {
		return ""
	}
	return filepath.Join(pf, winutil.AppDirName)
}

func isProtectedInstallDir(dir, protectedDir string) bool {
	if strings.TrimSpace(dir) == "" || strings.TrimSpace(protectedDir) == "" {
		return false
	}
	return winutil.PathsEqual(dir, protectedDir)
}

func hasDataFiles(dir string) bool {
	if dir == "" {
		return false
	}
	for _, name := range []string{"config.json", "ips.txt"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func existingFallbackDataDir() string {
	if fb := fallbackDataDir(); fb != "" {
		info, err := os.Lstat(fb)
		if err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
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
	if runtime.GOOS == "windows" {
		if base := cleanFallbackBase(os.Getenv("LOCALAPPDATA")); base != "" {
			return filepath.Join(base, winutil.AppDirName)
		}
	}
	if base, err := os.UserConfigDir(); err == nil {
		if clean := cleanFallbackBase(base); clean != "" {
			return filepath.Join(clean, winutil.AppDirName)
		}
	}
	return ""
}

func cleanFallbackBase(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || winutil.IsUNCPath(trimmed) || winutil.HasControlChars(trimmed) {
		return ""
	}
	if !filepath.IsAbs(trimmed) {
		return ""
	}
	return filepath.Clean(trimmed)
}

func resolveFallbackOrLastResort() string {
	if fb := fallbackDataDir(); fb != "" {
		return fb
	}
	if home, err := os.UserHomeDir(); err == nil {
		if clean := cleanFallbackBase(home); clean != "" {
			return filepath.Join(clean, winutil.AppDirName)
		}
	}
	if wd, err := os.Getwd(); err == nil {
		if clean := cleanFallbackBase(wd); clean != "" {
			return filepath.Join(clean, winutil.AppDirName)
		}
	}
	return winutil.AppDirName
}

// isDirWritable verifies writability by creating and removing a real temp file.
func isDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".write-test-*.tmp")
	if err != nil {
		return false
	}
	name := f.Name()
	closeErr := f.Close()
	removeErr := removeWithRetry(name)
	return closeErr == nil && removeErr == nil
}

func removeWithRetry(path string) error {
	var err error
	for i := range 3 {
		if err = os.Remove(path); err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if i < 2 {
			time.Sleep(time.Duration(10*(i+1)) * time.Millisecond)
		}
	}
	return err
}

// Load reads the config at path, layering it over Default() and normalizing the result.
// A missing file yields Default(); it is written to disk only when createIfMissing is true.
// Symlinks, non-regular files and files over 1 MB are refused.
func Load(path string, createIfMissing bool) (Config, error) {
	f, _, err := fsutil.OpenRegularFileLimited(path, maxConfigBytes)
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
		return Default().Normalize(), fmt.Errorf("open config %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	return readConfig(path, f)
}

func readConfig(path string, f *os.File) (Config, error) {
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return Default().Normalize(), fmt.Errorf("read config %s: %w", path, err)
	}
	if len(data) > maxConfigBytes {
		return Default().Normalize(), fmt.Errorf("config %s exceeds maximum allowed size (%d bytes)", path, maxConfigBytes)
	}
	data = bytes.TrimPrefix(data, utf8BOMBytes)
	cfg := Default()
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Default().Normalize(), fmt.Errorf("parse config %s: %w", path, err)
	}
	return cfg.Normalize(), nil
}

// Save atomically writes the normalized cfg to path as indented JSON. Existing symlinks
// and non-regular files at path are refused.
func Save(path string, cfg Config) error {
	data, err := json.MarshalIndent(cfg.Normalize(), "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	data = append(data, '\n')
	return writeConfigFile(path, data)
}

func writeConfigFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if err := fsutil.CheckReplaceTarget(path); err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create directory %s: %w", dir, err)
		}
	}
	return fsutil.AtomicWriteFile(path, data, fsutil.AtomicWriteOptions{
		Perm:       0o644,
		TempPrefix: ".config-",
	})
}
