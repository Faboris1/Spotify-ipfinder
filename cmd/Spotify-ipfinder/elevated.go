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
	defaultKeepBackups      = 20
	maxKeepBackups          = 100
	elevatedOpTimeout       = 30 * time.Second
	elevatedUpdateOpTimeout = 150 * time.Second
	staleIPCMaxAge          = 5 * time.Minute
	elevatedAutostartExt    = "autostart"
	autostartResultBaseName = "autostart-result.json"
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

func defaultAutostartRoots() []string {
	roots := []string{os.TempDir()}
	if base := resolveBaseDir(); base != "" && base != "." {
		roots = append(roots, base)
	}
	return roots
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

func matchesAllowedRoot(parent string, roots []string) bool {
	parentResolved, parentErr := filepath.EvalSymlinks(parent)
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		if pathsEqual(parent, root) {
			return true
		}
		if parentErr == nil {
			if rootResolved, err := filepath.EvalSymlinks(root); err == nil && pathsEqual(parentResolved, rootResolved) {
				return true
			}
		}
	}
	return false
}

func validateAutostartResultPath(resPath string, roots []string) error {
	if strings.TrimSpace(resPath) == "" || winutil.IsUNCPath(resPath) || !filepath.IsAbs(resPath) {
		return errors.New(i18n.Tf("elev.err.autostart_res_path", resPath))
	}
	if filepath.Base(resPath) != autostartResultBaseName {
		return errors.New(i18n.Tf("elev.err.autostart_res_path", resPath))
	}
	resDir := filepath.Clean(filepath.Dir(resPath))
	if !strings.HasPrefix(filepath.Base(resDir), "autostart-") {
		return errors.New(i18n.Tf("elev.err.autostart_res_path", resPath))
	}
	if len(roots) > 0 && !matchesAllowedRoot(filepath.Dir(resDir), roots) {
		return errors.New(i18n.Tf("elev.err.autostart_res_path", resPath))
	}
	reqPath := filepath.Join(resDir, elevatedAutostartExt+"-request.json")
	if err := elevate.ValidateHelperResultPath(reqPath, resPath, elevatedAutostartExt); err != nil {
		return fmt.Errorf("%s: %w", i18n.Tf("elev.err.autostart_res_path", resPath), err)
	}
	return nil
}

func validateRegularIfExists(path string, label string) error {
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return errors.New(i18n.Tf("elev.err.not_regular", label, path))
	}
	if rp, err := winutil.IsReparsePoint(path); err != nil {
		return err
	} else if rp {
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
	if err := winutil.CheckNoSymlinkAncestors(resPath); err != nil {
		if ed.stderr != nil {
			fmt.Fprintln(ed.stderr, i18n.Tf("elev.err.write_result", err))
		}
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

func handleElevatedApply(reqPath string) int {
	return handleElevatedApplyWith(context.Background(), reqPath, defaultElevatedDeps())
}

func handleElevatedApplyWith(ctx context.Context, reqPath string, ed elevatedDeps) int {
	var req elevate.ElevatedApplyRequest
	if err := ed.readJSON(reqPath, elevate.DefaultMaxJSONBytes, &req); err != nil {
		return failElevated(ed, "", errors.New(i18n.Tf("elev.err.read_req", "apply", err)))
	}
	applyRequestLang(req.Lang)
	outPath, preparedBackupDir, err := resolveElevatedResultPath(reqPath, req.ResultPath, req.IPCResultName, "apply", ed)
	if err != nil {
		return failElevated(ed, "", err)
	}
	if err := validateApplyRequest(req, ed); err != nil {
		return failElevated(ed, outPath, err)
	}
	backupDir, err := ensureBackupDirOnce(ed, preparedBackupDir)
	if err != nil {
		return failElevated(ed, outPath, err)
	}
	opCtx, cancel := context.WithTimeout(ctx, elevatedOpTimeout)
	defer cancel()
	changed, err := applyElevatedHosts(ed, backupDir, req)
	if err != nil {
		return failElevated(ed, outPath, err)
	}
	msg := i18n.Tf("elev.msg.hosts_unchanged", req.IP)
	if changed {
		msg = appendDNSWarning(opCtx, ed, req.FlushDNS, i18n.Tf("elev.msg.hosts_updated", req.IP, len(req.Domains)))
	}
	writeElevatedResult(ed, outPath, elevate.ElevatedResult{OK: true, Message: msg, Changed: changed})
	return 0
}

func applyElevatedHosts(ed elevatedDeps, backupDir string, req elevate.ElevatedApplyRequest) (bool, error) {
	keep := normalizeKeepBackups(req.KeepBackups)
	if len(req.DomainOverrides) > 0 {
		if ed.updateHostsDomainIPs == nil {
			return false, errors.New(i18n.T("elev.err.overrides_unset"))
		}
		return ed.updateHostsDomainIPs(ed.expectedHostsPath, backupDir, req.IP, req.Domains, req.DomainOverrides, req.ManagedHosts, keep, false)
	}
	return ed.updateHostsOpts(ed.expectedHostsPath, backupDir, req.IP, req.Domains, req.ManagedHosts, keep, false)
}

func validateDomainOverrides(overrides map[string]string) error {
	for host, ip := range overrides {
		if !domains.IsSpotifyHostname(host) {
			return errors.New(i18n.Tf("elev.err.invalid_domain", host, "domain_overrides"))
		}
		if err := validatePublicIPv4(ip); err != nil {
			return fmt.Errorf("domain_overrides[%s]: %w", host, err)
		}
	}
	return nil
}

func validateApplyRequest(req elevate.ElevatedApplyRequest, ed elevatedDeps) error {
	if err := validatePinnedHostsPath(req.HostsPath, ed.expectedHostsPath); err != nil {
		return err
	}
	if err := validatePublicIPv4(req.IP); err != nil {
		return err
	}
	if err := validateSpotifyDomains(req.Domains, true, "domains"); err != nil {
		return err
	}
	if err := validateDomainOverrides(req.DomainOverrides); err != nil {
		return err
	}
	return validateSpotifyDomains(req.ManagedHosts, true, "managed_hosts")
}

func handleElevatedRemove(reqPath string) int {
	return handleElevatedRemoveWith(context.Background(), reqPath, defaultElevatedDeps())
}

func handleElevatedRemoveWith(ctx context.Context, reqPath string, ed elevatedDeps) int {
	var req elevate.ElevatedActionRequest
	if err := ed.readJSON(reqPath, elevate.DefaultMaxJSONBytes, &req); err != nil {
		return failElevated(ed, "", errors.New(i18n.Tf("elev.err.read_req", "remove", err)))
	}
	applyRequestLang(req.Lang)
	outPath, preparedBackupDir, err := resolveElevatedResultPath(reqPath, req.ResultPath, req.IPCResultName, "remove", ed)
	if err != nil {
		return failElevated(ed, "", err)
	}
	if err := validatePinnedHostsPath(req.HostsPath, ed.expectedHostsPath); err != nil {
		return failElevated(ed, outPath, err)
	}
	if err := validateSpotifyDomains(req.ManagedHosts, true, "managed_hosts"); err != nil {
		return failElevated(ed, outPath, err)
	}
	backupDir, err := ensureBackupDirOnce(ed, preparedBackupDir)
	if err != nil {
		return failElevated(ed, outPath, err)
	}
	opCtx, cancel := context.WithTimeout(ctx, elevatedOpTimeout)
	defer cancel()
	changed, err := ed.removeManagedResult(ed.expectedHostsPath, backupDir, req.ManagedHosts)
	if err != nil {
		return failElevated(ed, outPath, err)
	}
	msg := i18n.T("cli.remove.none_detail")
	if changed {
		msg = appendDNSWarning(opCtx, ed, req.FlushDNS, i18n.T("cli.remove.done_detail"))
	}
	writeElevatedResult(ed, outPath, elevate.ElevatedResult{OK: true, Message: msg, Changed: changed})
	return 0
}

func handleElevatedRestore(reqPath string) int {
	return handleElevatedRestoreWith(context.Background(), reqPath, defaultElevatedDeps())
}

func handleElevatedRestoreWith(ctx context.Context, reqPath string, ed elevatedDeps) int {
	var req elevate.ElevatedActionRequest
	if err := ed.readJSON(reqPath, elevate.DefaultMaxJSONBytes, &req); err != nil {
		return failElevated(ed, "", errors.New(i18n.Tf("elev.err.read_req", "restore", err)))
	}
	applyRequestLang(req.Lang)
	outPath, preparedBackupDir, err := resolveElevatedResultPath(reqPath, req.ResultPath, req.IPCResultName, "restore", ed)
	if err != nil {
		return failElevated(ed, "", err)
	}
	if err := validatePinnedHostsPath(req.HostsPath, ed.expectedHostsPath); err != nil {
		return failElevated(ed, outPath, err)
	}
	if err := validateSpotifyDomains(req.ManagedHosts, false, "managed_hosts"); err != nil {
		return failElevated(ed, outPath, err)
	}
	backupDir, err := ensureBackupDirOnce(ed, preparedBackupDir)
	if err != nil {
		return failElevated(ed, outPath, err)
	}
	opCtx, cancel := context.WithTimeout(ctx, elevatedOpTimeout)
	defer cancel()
	msg, changed, err := applyRestoreAction(ed, backupDir, req.ManagedHosts)
	if err != nil {
		return failElevated(ed, outPath, err)
	}
	if changed {
		msg = appendDNSWarning(opCtx, ed, req.FlushDNS, msg)
	}
	writeElevatedResult(ed, outPath, elevate.ElevatedResult{OK: true, Message: msg, Changed: changed})
	return 0
}

func applyRestoreAction(ed elevatedDeps, backupDir string, managed []string) (string, bool, error) {
	origBackup := filepath.Join(backupDir, hosts.OrigBackupName)
	err := validateRegularIfExists(origBackup, i18n.T("cli.label.backup"))
	if err == nil {
		if rErr := ed.restoreHosts(ed.expectedHostsPath, origBackup); rErr != nil {
			return "", false, rErr
		}
		return i18n.Tf("cli.restore.from_backup_line", hosts.OrigBackupName), true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	if len(managed) == 0 {
		managed = domains.AllManagedHosts(true)
	}
	changed, rErr := ed.removeManagedResult(ed.expectedHostsPath, backupDir, managed)
	if rErr != nil {
		return "", false, rErr
	}
	if !changed {
		return i18n.T("cli.remove.none_detail"), false, nil
	}
	return i18n.T("elev.msg.restore_block"), true, nil
}

func handleElevatedAutostart(mode, resPath string) int {
	return handleElevatedAutostartWith(context.Background(), mode, resPath, defaultElevatedDeps())
}

func handleElevatedAutostartWith(ctx context.Context, mode, resPath string, ed elevatedDeps) int {
	elevated := ed.isElevated == nil || ed.isElevated()
	useProtectedIPC := elevated && (strings.TrimSpace(ed.protectedIPCDir) != "" || ed.requireProtectedIPC)
	var roots []string
	if !useProtectedIPC {
		roots = ed.autostartRoots
		if len(roots) == 0 {
			roots = defaultAutostartRoots()
		}
	}
	if err := validateAutostartResultPath(resPath, roots); err != nil {
		return failElevated(ed, "", err)
	}
	reqPath := filepath.Join(filepath.Dir(resPath), elevatedAutostartExt+"-request.json")
	var req elevate.ElevatedAutostartRequest
	if ed.readJSON != nil {
		if err := ed.readJSON(reqPath, elevate.DefaultMaxJSONBytes, &req); err != nil {
			return failElevated(ed, "", errors.New(i18n.Tf("elev.err.read_req", elevatedAutostartExt, err)))
		}
	}
	applyRequestLang(req.Lang)
	outPath, _, err := resolveElevatedResultPath(reqPath, resPath, req.IPCResultName, elevatedAutostartExt, ed)
	if err != nil {
		return failElevated(ed, "", err)
	}
	opCtx, cancel := context.WithTimeout(ctx, elevatedOpTimeout)
	defer cancel()
	return runElevatedAutostartAction(opCtx, mode, outPath, ed)
}

func runElevatedAutostartAction(opCtx context.Context, mode, outPath string, ed elevatedDeps) int {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "install":
		exe, err := ed.executablePath()
		if err != nil {
			return failElevated(ed, outPath, err)
		}
		if err := ed.installTask(opCtx, exe); err != nil {
			return failElevated(ed, outPath, err)
		}
		writeElevatedResult(ed, outPath, elevate.ElevatedResult{OK: true, Message: i18n.T("elev.msg.autostart_installed"), Changed: true})
		return 0
	case "uninstall":
		if err := ed.uninstallTask(opCtx); err != nil {
			return failElevated(ed, outPath, err)
		}
		writeElevatedResult(ed, outPath, elevate.ElevatedResult{OK: true, Message: i18n.T("elev.msg.autostart_removed"), Changed: true})
		return 0
	default:
		return failElevated(ed, outPath, errors.New(i18n.Tf("elev.err.autostart_mode", mode)))
	}
}

func validateRegularExeFile(path, label string) error {
	if strings.TrimSpace(path) == "" || winutil.HasControlChars(path) {
		return errors.New(i18n.Tf("elev.err.invalid_exe_path", label, path))
	}
	if winutil.IsUNCPath(path) || !filepath.IsAbs(path) {
		return errors.New(i18n.Tf("elev.err.invalid_exe_path", label, path))
	}
	if !strings.EqualFold(filepath.Ext(path), ".exe") {
		return errors.New(i18n.Tf("elev.err.invalid_exe_path", label, path))
	}
	return validateRegularIfExists(path, label)
}

func resolveUpdateTargetPins(ed elevatedDeps) (string, string, error) {
	if ed.executablePath == nil {
		return "", "", errors.New(i18n.T("elev.err.update_handler_unset"))
	}
	selfExe, err := ed.executablePath()
	if err != nil || strings.TrimSpace(selfExe) == "" {
		return "", "", errors.New(i18n.Tf("elev.err.exe_path", err))
	}
	resolvedSelf, err := filepath.EvalSymlinks(selfExe)
	if err != nil {
		return "", "", errors.New(i18n.Tf("elev.err.exe_path", err))
	}
	var resolvedAllowed string
	if strings.TrimSpace(ed.allowedSecondaryExe) != "" {
		if r, evalErr := filepath.EvalSymlinks(ed.allowedSecondaryExe); evalErr == nil {
			resolvedAllowed = r
		}
	}
	return resolvedSelf, resolvedAllowed, nil
}

func validatePinnedExe(path, label string, allowed ...string) error {
	if err := validateRegularExeFile(path, label); err != nil {
		return err
	}
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return errors.New(i18n.Tf("elev.err.invalid_exe_path", label, path))
	}
	for _, candidate := range allowed {
		if candidate != "" && pathsEqual(resolved, candidate) {
			return nil
		}
	}
	return errors.New(i18n.Tf("elev.err.exe_override", label, path))
}

func validateUpdateRequest(req elevate.ElevatedUpdateRequest, ed elevatedDeps) error {
	if winutil.HasControlChars(req.ExpectedTag) || winutil.HasControlChars(req.CurrentVer) {
		return errors.New(i18n.Tf("elev.err.invalid_exe_path", "expected_tag", req.ExpectedTag))
	}
	resolvedSelf, resolvedAllowed, err := resolveUpdateTargetPins(ed)
	if err != nil {
		return err
	}
	if err := validatePinnedExe(req.TargetExe, "target_exe", resolvedSelf, resolvedAllowed); err != nil {
		return err
	}
	if req.SecondaryExe != "" {
		if resolvedAllowed == "" {
			return errors.New(i18n.Tf("elev.err.exe_override", "secondary_exe", req.SecondaryExe))
		}
		if err := validatePinnedExe(req.SecondaryExe, "secondary_exe", resolvedAllowed); err != nil {
			return err
		}
	}
	if ed.fetchAsset == nil || ed.downloadVerify == nil || ed.applyBinary == nil {
		return errors.New(i18n.T("elev.err.update_handler_unset"))
	}
	return nil
}

func prepareAdminStagingDir(ed elevatedDeps, preparedBackupDir string) (string, error) {
	backupDir, err := ensureBackupDirOnce(ed, preparedBackupDir)
	if err != nil {
		return "", err
	}
	stagingParent := filepath.Join(backupDir, "staging")
	if ed.ensureAdminOnlyDir != nil {
		if err := ed.ensureAdminOnlyDir(stagingParent); err != nil {
			return "", errors.New(i18n.Tf("elev.err.update_staging", err))
		}
	} else if err := os.MkdirAll(stagingParent, 0o700); err != nil {
		return "", errors.New(i18n.Tf("elev.err.update_staging", err))
	}
	stageDir, err := os.MkdirTemp(stagingParent, "upd-*")
	if err != nil {
		return "", errors.New(i18n.Tf("elev.err.update_staging", err))
	}
	return stageDir, nil
}

func handleElevatedUpdate(reqPath string) int {
	return handleElevatedUpdateWith(context.Background(), reqPath, defaultElevatedDeps())
}

func handleElevatedUpdateWith(ctx context.Context, reqPath string, ed elevatedDeps) int {
	var req elevate.ElevatedUpdateRequest
	if err := ed.readJSON(reqPath, elevate.DefaultMaxJSONBytes, &req); err != nil {
		return failElevated(ed, "", errors.New(i18n.Tf("elev.err.read_req", "update", err)))
	}
	applyRequestLang(req.Lang)
	outPath, preparedBackupDir, err := resolveElevatedResultPath(reqPath, req.ResultPath, req.IPCResultName, "update", ed)
	if err != nil {
		return failElevated(ed, "", err)
	}
	if err := validateUpdateRequest(req, ed); err != nil {
		return failElevated(ed, outPath, err)
	}
	opCtx, cancel := context.WithTimeout(ctx, elevatedUpdateOpTimeout)
	defer cancel()
	changed, msg, err := executeElevatedSelfUpdate(opCtx, req, ed, preparedBackupDir)
	if err != nil {
		return failElevated(ed, outPath, err)
	}
	writeElevatedResult(ed, outPath, elevate.ElevatedResult{OK: true, Message: msg, Changed: changed})
	return 0
}

func executeElevatedSelfUpdate(ctx context.Context, req elevate.ElevatedUpdateRequest, ed elevatedDeps, preparedBackupDir string) (bool, string, error) {
	asset, avail, err := ed.fetchAsset(ctx, "v"+appVersion)
	if err != nil {
		return false, "", errors.New(i18n.Tf("elev.err.update_fetch", err))
	}
	if !avail {
		return false, i18n.T("elev.msg.update_uptodate"), nil
	}
	if exp := strings.TrimSpace(req.ExpectedTag); exp != "" && !strings.EqualFold(strings.TrimSpace(asset.Tag), exp) {
		return false, "", errors.New(i18n.Tf("elev.err.update_tag_mismatch", asset.Tag, exp))
	}
	stageDir, err := prepareAdminStagingDir(ed, preparedBackupDir)
	if err != nil {
		return false, "", err
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	stagedExe, err := ed.downloadVerify(ctx, asset, stageDir, nil)
	if err != nil {
		return false, "", errors.New(i18n.Tf("elev.err.update_download", err))
	}
	if req.SecondaryExe != "" && !pathsEqual(req.SecondaryExe, req.TargetExe) {
		if err := ed.applyBinary(req.SecondaryExe, stagedExe, asset.SHA256); err != nil {
			return false, "", err
		}
		if ed.cleanupOldBinary != nil {
			ed.cleanupOldBinary(req.SecondaryExe)
		}
	}
	if err := ed.applyBinary(req.TargetExe, stagedExe, asset.SHA256); err != nil {
		return false, "", err
	}
	return true, i18n.T("elev.msg.update_installed"), nil
}
