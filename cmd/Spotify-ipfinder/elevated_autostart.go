package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	elevatedAutostartExt    = "autostart"
	autostartResultBaseName = "autostart-result.json"
)

func defaultAutostartRoots() []string {
	roots := []string{os.TempDir()}
	if base := resolveBaseDir(); base != "" && base != "." {
		roots = append(roots, base)
	}
	return roots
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
	return nil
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
