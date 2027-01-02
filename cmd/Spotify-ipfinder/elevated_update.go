package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const elevatedUpdateOpTimeout = 150 * time.Second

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
	if winutil.HasControlChars(req.ExpectedTag) {
		return errors.New(i18n.Tf("elev.err.invalid_exe_path", "expected_tag", req.ExpectedTag))
	}
	if winutil.HasControlChars(req.CurrentVer) {
		return errors.New(i18n.Tf("elev.err.invalid_exe_path", "current_ver", req.CurrentVer))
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

func cleanupStaleStagingDirs(stagingParent string, maxAge time.Duration) {
	if strings.TrimSpace(stagingParent) == "" || maxAge <= 0 {
		return
	}
	if err := winutil.CheckNoSymlinkAncestors(stagingParent); err != nil {
		return
	}
	entries, err := os.ReadDir(stagingParent)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !strings.HasPrefix(name, stagingDirPrefix) || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		full := filepath.Join(stagingParent, name)
		if rp, err := winutil.IsReparsePoint(full); err != nil || rp {
			continue
		}
		_ = os.RemoveAll(full)
	}
}

func prepareAdminStagingDir(ed elevatedDeps, preparedBackupDir string) (string, error) {
	backupDir, err := ensureBackupDirOnce(ed, preparedBackupDir)
	if err != nil {
		return "", err
	}
	stagingParent := filepath.Join(backupDir, elevatedStagingName)
	if ed.ensureAdminOnlyDir != nil {
		if err := ed.ensureAdminOnlyDir(stagingParent); err != nil {
			return "", errors.New(i18n.Tf("elev.err.update_staging", err))
		}
	} else {
		if err := winutil.CheckNoSymlinkAncestors(stagingParent); err != nil {
			return "", errors.New(i18n.Tf("elev.err.update_staging", err))
		}
		if err := os.MkdirAll(stagingParent, 0o700); err != nil {
			return "", errors.New(i18n.Tf("elev.err.update_staging", err))
		}
	}
	cleanupStaleStagingDirs(stagingParent, staleStagingMaxAge)
	stageDir, err := os.MkdirTemp(stagingParent, stagingDirPrefix+"*")
	if err != nil {
		return "", errors.New(i18n.Tf("elev.err.update_staging", err))
	}
	return stageDir, nil
}

func handleElevatedUpdate(reqPath string) int {
	return handleElevatedUpdateWith(context.Background(), reqPath, defaultElevatedDeps())
}

func handleElevatedUpdateWith(ctx context.Context, reqPath string, ed elevatedDeps) int {
	if err := validateLocalAbsPath(reqPath); err != nil {
		return failElevated(ed, "", errors.New(i18n.Tf("elev.err.read_req", "update", err)))
	}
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
	appliedSecondary := req.SecondaryExe != "" && !pathsEqual(req.SecondaryExe, req.TargetExe)
	if appliedSecondary {
		if err := ed.applyBinary(req.SecondaryExe, stagedExe, asset.SHA256); err != nil {
			return false, "", err
		}
	}
	if err := ed.applyBinary(req.TargetExe, stagedExe, asset.SHA256); err != nil {
		return false, "", err
	}
	// Clean up SecondaryExe.old only after TargetExe succeeds to preserve rollback safety.
	if appliedSecondary && ed.cleanupOldBinary != nil {
		ed.cleanupOldBinary(req.SecondaryExe)
	}
	return true, i18n.T("elev.msg.update_installed"), nil
}
