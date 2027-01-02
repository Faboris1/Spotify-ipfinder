package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
)

func parsePublicIPv4Addr(raw string) (string, bool) {
	addr, ok := iputil.ParseIPv4(raw)
	if !ok || !iputil.IsPublicIPv4(addr) {
		return "", false
	}
	return addr.String(), true
}

func resolveCLIBackupDir(d deps) (string, error) {
	if d.isAdmin == nil || !d.isAdmin() || d.allowCustomHostsPath {
		return d.baseDir, nil
	}
	protectedDir := d.protectedBackupDir
	if protectedDir == "" {
		protectedDir = hosts.ProtectedBackupDir()
	}
	if protectedDir == "" {
		if runtime.GOOS == "windows" {
			return "", errors.New(i18n.T("elev.err.backup_dir_unset"))
		}
		return d.baseDir, nil
	}
	ensureFn := d.ensureProtectedDir
	if ensureFn == nil {
		ensureFn = hosts.EnsureProtectedDir
	}
	if err := ensureFn(protectedDir); err != nil {
		return "", fmt.Errorf(i18n.T("elev.err.backup_dir_prep"), err)
	}
	return protectedDir, nil
}

func removeManagedWithBackupDir(d deps, backupDir string, managed []string) (bool, error) {
	if d.removeManagedResult != nil {
		return d.removeManagedResult(d.hostsPath, backupDir, managed)
	}
	if err := d.removeManaged(d.hostsPath, backupDir, managed); err != nil {
		return false, err
	}
	return true, nil
}

func removeManagedViaDeps(d deps, managed []string) (bool, error) {
	backupDir, err := resolveCLIBackupDir(d)
	if err != nil {
		return false, err
	}
	return removeManagedWithBackupDir(d, backupDir, managed)
}

func checkOrigBackupExists(origBackup string, d deps) (bool, error) {
	err := validateRegularIfExists(origBackup, i18n.T("cli.label.backup"))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		if d.fileExists != nil {
			return d.fileExists(origBackup), nil
		}
		return false, nil
	}
	return false, err
}

func runRestore(ctx context.Context, cfg config, appCfg appcfg.Config, start time.Time, d deps) int {
	if cfg.DryRun {
		ui.RenderStepInfo(d.stdout, d.theme, i18n.T("cli.step.dry_run"), i18n.T("cli.dryrun.restore"))
		return 0
	}
	backupDir, err := resolveCLIBackupDir(d)
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.backup_check", hosts.OrigBackupName, err))
		return 1
	}
	origBackup := filepath.Join(backupDir, hosts.OrigBackupName)
	hasBackup, err := checkOrigBackupExists(origBackup, d)
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.backup_check", hosts.OrigBackupName, err))
		return 1
	}
	hostDetail, changed, err := performRestore(backupDir, origBackup, hasBackup, d)
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, err.Error())
		return 1
	}
	lines := []string{hostDetail}
	if changed {
		lines = append(lines, maybeFlushDNSReport(ctx, appCfg.FlushDNSOnChange, d))
		if spLine := maybeRestartSpotify(ctx, cfg, d); spLine != "" {
			lines = append(lines, spLine)
		}
	} else {
		lines = append(lines, i18n.T("cli.scan.dns_not_flushed"))
	}
	fmt.Fprintln(d.stdout)
	ui.RenderSummary(d.stdout, d.theme, i18n.T("cli.restore.summary"), formatElapsed(d.now().Sub(start)), lines, false)
	return 0
}

func performRestore(backupDir, origBackup string, hasBackup bool, d deps) (string, bool, error) {
	if hasBackup {
		if err := d.restoreHosts(d.hostsPath, origBackup); err != nil {
			return "", false, fmt.Errorf(i18n.T("cli.err.restore_backup"), hosts.OrigBackupName, err)
		}
		ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.hosts"), i18n.Tf("cli.restore.from_backup", hosts.OrigBackupName), "")
		return i18n.Tf("cli.restore.from_backup_line", hosts.OrigBackupName), true, nil
	}
	changed, err := removeManagedWithBackupDir(d, backupDir, domains.AllManagedHosts(true))
	if err != nil {
		return "", false, fmt.Errorf(i18n.T("cli.err.restore_block"), err)
	}
	if !changed {
		ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.hosts"), i18n.T("cli.remove.none_detail"), "")
		return i18n.Tf("cli.restore.none_line", hosts.OrigBackupName), false, nil
	}
	ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.hosts"), i18n.Tf("cli.restore.block_detail", hosts.BeginMarker), "")
	return i18n.Tf("cli.restore.block_line", hosts.BeginMarker, hosts.OrigBackupName), true, nil
}

func maybeFlushDNSReport(ctx context.Context, flush bool, d deps) string {
	if !flush {
		return i18n.T("cli.scan.dns_not_flushed")
	}
	return flushDNSReport(ctx, d)
}

func flushDNSReport(ctx context.Context, d deps) string {
	if err := d.flushDNS(ctx); err != nil {
		ui.RenderStepWarn(d.stderr, d.theme, i18n.Tf("cli.scan.dns_flush_warn", err))
		return i18n.T("cli.scan.dns_flush_failed")
	}
	ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.dns"), i18n.T("cli.scan.dns_flushed"), "")
	return i18n.T("cli.scan.dns_flushed_line")
}

func elevateWith(action string, fn func() error, d deps) (bool, int) {
	if d.isAdmin() {
		return false, 0
	}
	ui.RenderPermissionNotice(d.stdout, d.theme, action)
	if err := fn(); err != nil {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.elevate_relaunch", err))
		return true, 1
	}
	return true, 0
}

func maybeElevate(cfg config, d deps) (bool, int) {
	if cfg.Check || cfg.Status || cfg.Doctor || cfg.DryRun || cfg.Tray || cfg.Watch || cfg.Autostart != "" || cfg.Pick != "" || cfg.Remove {
		return false, 0
	}
	action := i18n.T("cli.action.update_hosts")
	if cfg.Restore {
		action = i18n.T("cli.action.restore_hosts")
	}
	return elevateWith(action, d.relaunchAdmin, d)
}
