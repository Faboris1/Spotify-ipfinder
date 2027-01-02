package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

func handleElevatedApply(reqPath string) int {
	return handleElevatedApplyWith(context.Background(), reqPath, defaultElevatedDeps())
}

func handleElevatedApplyWith(ctx context.Context, reqPath string, ed elevatedDeps) int {
	if err := validateLocalAbsPath(reqPath); err != nil {
		return failElevated(ed, "", errors.New(i18n.Tf("elev.err.read_req", "apply", err)))
	}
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
	if err := validateLocalAbsPath(reqPath); err != nil {
		return failElevated(ed, "", errors.New(i18n.Tf("elev.err.read_req", "remove", err)))
	}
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
	if err := validateLocalAbsPath(reqPath); err != nil {
		return failElevated(ed, "", errors.New(i18n.Tf("elev.err.read_req", "restore", err)))
	}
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
