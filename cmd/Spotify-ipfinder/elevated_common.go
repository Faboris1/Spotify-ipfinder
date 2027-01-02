package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/autostart"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	defaultKeepBackups  = 20
	maxKeepBackups      = 100
	elevatedOpTimeout   = 30 * time.Second
	staleIPCMaxAge      = 5 * time.Minute
	staleStagingMaxAge  = 15 * time.Minute
	stagingDirPrefix    = "upd-"
	elevatedStagingName = "staging"
)

type elevatedDeps struct {
	readJSON              func(path string, maxBytes int64, dst any) error
	writeJSON             func(path string, v any) error
	updateHostsOpts       func(hostsPath, backupDir, ip string, passed, managed []string, keep int, force bool) (bool, error)
	updateHostsDomainIPs  func(hostsPath, backupDir, defaultIP string, passedDomains []string, domainOverrides map[string]string, managedHosts []string, keep int, force bool) (bool, error)
	removeManagedResult   func(hostsPath, backupDir string, managed []string) (bool, error)
	restoreHosts          func(hostsPath, backupPath string) error
	flushDNS              func(ctx context.Context) error
	installTask           func(ctx context.Context, exePath string) error
	uninstallTask         func(ctx context.Context) error
	fetchAsset            func(ctx context.Context, currentVer string) (updater.ReleaseAsset, bool, error)
	downloadVerify        func(ctx context.Context, asset updater.ReleaseAsset, destDir string, onProgress func(int64, int64)) (string, error)
	applyBinary           func(targetExe, stagedExe, expectedSHA256 string) error
	cleanupOldBinary      func(exePath string)
	allowedSecondaryExe   string
	executablePath        func() (string, error)
	expectedHostsPath     string
	protectedBackupDir    string
	ensureProtectedDir    func(dir string) error
	protectedIPCDir       string
	requireProtectedIPC   bool
	ensureProtectedIPCDir func(dir string) error
	ensureAdminOnlyDir    func(dir string) error
	isElevated            func() bool
	autostartRoots        []string
	stderr                io.Writer
}

func defaultElevatedDeps() elevatedDeps {
	return elevatedDeps{
		readJSON:             elevate.ReadJSONBounded,
		writeJSON:            elevate.WriteJSONAtomic,
		updateHostsOpts:      hosts.UpdateWithOptions,
		updateHostsDomainIPs: hosts.UpdateWithDomainIPs,
		removeManagedResult:  hosts.RemoveManagedWithResult,
		restoreHosts:         hosts.Restore,
		flushDNS:             hosts.FlushDNS,
		installTask:          autostart.InstallElevated,
		uninstallTask:        autostart.UninstallElevated,
		fetchAsset: func(ctx context.Context, currentVer string) (updater.ReleaseAsset, bool, error) {
			return updater.FetchLatestAsset(ctx, nil, updater.LatestReleaseAPIURL, currentVer)
		},
		downloadVerify: func(ctx context.Context, asset updater.ReleaseAsset, destDir string, onProgress func(int64, int64)) (string, error) {
			return updater.DownloadAndVerify(ctx, nil, asset, destDir, onProgress)
		},
		applyBinary:           updater.ApplyBinary,
		cleanupOldBinary:      updater.CleanupOldBinary,
		allowedSecondaryExe:   autostart.ProtectedExePath(),
		executablePath:        resolveExecutablePath,
		expectedHostsPath:     hosts.DefaultHostsPath,
		protectedBackupDir:    hosts.ProtectedBackupDir(),
		ensureProtectedDir:    hosts.EnsureProtectedDir,
		protectedIPCDir:       hosts.ProtectedIPCDir(),
		requireProtectedIPC:   runtime.GOOS == "windows",
		ensureProtectedIPCDir: func(dir string) error { return winutil.EnsureAdminOwnedDir(dir, true) },
		ensureAdminOnlyDir:    func(dir string) error { return winutil.EnsureAdminOwnedDir(dir, false) },
		isElevated:            winutil.IsElevated,
		autostartRoots:        defaultAutostartRoots(),
		stderr:                os.Stderr,
	}
}

func applyRequestLang(raw string) {
	if lang, ok := i18n.Parse(raw); ok {
		i18n.Set(lang)
	}
}

func resolveExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return "", errors.New(i18n.Tf("elev.err.exe_path", err))
	}
	if resolved, evalErr := filepath.EvalSymlinks(exe); evalErr == nil && resolved != "" {
		exe = resolved
	}
	return exe, nil
}

func pathsEqual(a, b string) bool {
	return winutil.PathsEqual(a, b)
}

func validateLocalAbsPath(path string) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" || winutil.IsUNCPath(trimmed) || !filepath.IsAbs(trimmed) {
		return fmt.Errorf("invalid helper request path %q: must be absolute and non-UNC", path)
	}
	return nil
}

func validatePublicIPv4(raw string) error {
	addr, ok := iputil.ParseIPv4(raw)
	if !ok || !iputil.IsPublicIPv4(addr) {
		return errors.New(i18n.Tf("cli.err.pick_invalid", raw))
	}
	return nil
}

func validateSpotifyDomains(list []string, requireNonEmpty bool, label string) error {
	if requireNonEmpty && len(list) == 0 {
		return errors.New(i18n.Tf("elev.err.empty_list", label))
	}
	for _, h := range list {
		if !domains.IsSpotifyHostname(h) {
			return errors.New(i18n.Tf("elev.err.invalid_domain", h, label))
		}
	}
	return nil
}

func validateHostsPath(p string) error {
	clean := strings.TrimSpace(p)
	if clean == "" {
		return errors.New(i18n.T("elev.err.hosts_empty"))
	}
	if !strings.EqualFold(filepath.Base(clean), "hosts") {
		return errors.New(i18n.Tf("elev.err.hosts_name", clean))
	}
	if err := winutil.CheckNoSymlinkAncestors(clean); err != nil {
		return errors.New(i18n.Tf("elev.err.hosts_not_regular", clean))
	}
	if info, err := os.Lstat(clean); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New(i18n.Tf("elev.err.hosts_not_regular", clean))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New(i18n.Tf("elev.err.hosts_stat", clean, err))
	}
	return nil
}

func validatePinnedHostsPath(reqPath, expectedPath string) error {
	if strings.TrimSpace(expectedPath) == "" {
		return errors.New(i18n.T("elev.err.hosts_pin_unset"))
	}
	if err := validateHostsPath(reqPath); err != nil {
		return err
	}
	if winutil.IsUNCPath(reqPath) && !winutil.IsUNCPath(expectedPath) {
		return errors.New(i18n.Tf("elev.err.hosts_unc", reqPath))
	}
	if !pathsEqual(reqPath, expectedPath) {
		return errors.New(i18n.Tf("elev.err.hosts_override", reqPath))
	}
	return nil
}

func validateRegularIfExists(path string, label string) error {
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return errors.New(i18n.Tf("elev.err.not_regular", label, path))
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New(i18n.Tf("elev.err.not_regular", label, path))
	}
	return nil
}

func prepareProtectedBackupDir(ed elevatedDeps) (string, error) {
	backupDir := strings.TrimSpace(ed.protectedBackupDir)
	if backupDir == "" {
		return "", errors.New(i18n.T("elev.err.backup_dir_unset"))
	}
	if ed.ensureProtectedDir != nil {
		if err := ed.ensureProtectedDir(backupDir); err != nil {
			return "", errors.New(i18n.Tf("elev.err.backup_dir_prep", err))
		}
	}
	return backupDir, nil
}

func ensureBackupDirOnce(ed elevatedDeps, prepared string) (string, error) {
	if prepared != "" {
		return prepared, nil
	}
	return prepareProtectedBackupDir(ed)
}

func resolveElevatedResultPath(reqPath, fallbackResPath, ipcName, prefix string, ed elevatedDeps) (string, string, error) {
	if err := elevate.ValidateHelperResultPath(reqPath, fallbackResPath, prefix); err != nil {
		return "", "", err
	}
	elevated := ed.isElevated == nil || ed.isElevated()
	ipcDir := strings.TrimSpace(ed.protectedIPCDir)
	if ipcDir == "" {
		if ed.requireProtectedIPC && elevated {
			return "", "", errors.New(i18n.T("elev.err.backup_dir_unset"))
		}
		return fallbackResPath, "", nil
	}
	if !elevated {
		return fallbackResPath, "", nil
	}
	if err := elevate.ValidateIPCResultName(ipcName, prefix); err != nil {
		return "", "", err
	}
	backupDir, err := prepareProtectedBackupDir(ed)
	if err != nil {
		return "", "", err
	}
	if ed.ensureProtectedIPCDir != nil {
		if err := ed.ensureProtectedIPCDir(ipcDir); err != nil {
			return "", "", err
		}
	}
	elevate.CleanupStaleIPCResults(ipcDir, staleIPCMaxAge)
	return filepath.Join(ipcDir, ipcName), backupDir, nil
}

func normalizeKeepBackups(n int) int {
	if n <= 0 {
		return defaultKeepBackups
	}
	if n > maxKeepBackups {
		return maxKeepBackups
	}
	return n
}

func writeElevatedResult(ed elevatedDeps, resPath string, res elevate.ElevatedResult) {
	if strings.TrimSpace(resPath) == "" {
		return
	}
	if err := ed.writeJSON(resPath, res); err != nil && ed.stderr != nil {
		fmt.Fprintln(ed.stderr, i18n.Tf("elev.err.write_result", err))
	}
}

func failElevated(ed elevatedDeps, resPath string, err error) int {
	if ed.stderr != nil {
		fmt.Fprintln(ed.stderr, i18n.Tf("elev.err.helper", err))
	}
	writeElevatedResult(ed, resPath, elevate.ElevatedResult{OK: false, Message: err.Error()})
	return 1
}

func appendDNSWarning(ctx context.Context, ed elevatedDeps, flush bool, msg string) string {
	if !flush {
		return msg
	}
	if dnsErr := ed.flushDNS(ctx); dnsErr != nil {
		return msg + i18n.Tf("elev.msg.dns_warn", dnsErr)
	}
	return msg
}
